package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/jose"
	"github.com/gaborage/go-bricks/logger"
)

// responseWriter writes one route's responses. RegisterHandler picks it once, when it wraps
// the route, and everything that answers for the route goes through it: the handler's result,
// a refusal on the way to the handler, and the global error handler after a panic. The rules
// every wire shape shares live here (result precedence, status, headers, bodyless statuses,
// the committed-response guard, the trace header); a responseEncoder adds only the body.
type responseWriter struct {
	cfg     *config.Config
	log     logger.Logger // nilable
	encoder responseEncoder
}

// responseEncoder builds the body of one wire shape and writes nothing. An IAPIError it
// returns means the body could not be built: the responseWriter answers that error in the
// minimal plaintext shape (writeMinimalError) instead.
type responseEncoder interface {
	encodeResult(c *echo.Context, res handlerResult, log logger.Logger) (wireBody, IAPIError)
	encodeError(c *echo.Context, apiErr IAPIError, cfg *config.Config) (wireBody, IAPIError)
}

// wireBody is an encoded body: a value to marshal as JSON, or a sealed JOSE compact, which
// wins when set.
type wireBody struct {
	json   any
	sealed string
}

// handlerResult is a handler's success, read once from whichever provider it implements.
type handlerResult struct {
	status    int
	headers   http.Header
	data      any
	meta      map[string]any
	enveloped bool // came from a ResultEnvelopeProvider
	source    any  // the handler's return value, named by type in a log line
}

// newRouteResponseWriter returns the writer for a route: JOSE when it has an outbound
// policy, raw under WithRawResponse, else the standard envelope.
func newRouteResponseWriter(cfg *config.Config, log logger.Logger, rawResponse bool, joseCfg *joseRouteConfig) *responseWriter {
	w := &responseWriter{cfg: cfg, log: log, encoder: envelopeEncoder{}}
	switch {
	case joseCfg.outbound() != nil:
		w.encoder = &joseEncoder{policy: joseCfg.outbound(), resolver: joseCfg.resolver(), obs: joseCfg.obs()}
	case rawResponse:
		w.encoder = rawEncoder{}
	}
	return w
}

// formatErrorResponse writes apiErr in the standard envelope, for the callers no typed
// route's writer covers.
func formatErrorResponse(c *echo.Context, apiErr IAPIError, cfg *config.Config) error {
	w := responseWriter{cfg: cfg, encoder: envelopeEncoder{}}
	return w.writeError(c, apiErr)
}

// readHandlerResult reads a handler's return value. ResultEnvelopeProvider is asked first,
// so a type satisfying both providers keeps its meta. A status of 0 means 200.
func readHandlerResult(response any) handlerResult {
	res := handlerResult{source: response}
	switch provider := response.(type) {
	case ResultEnvelopeProvider:
		res.status, res.headers, res.data, res.meta = provider.ResultEnvelope()
		res.enveloped = true
	case ResultMetaProvider:
		res.status, res.headers, res.data = provider.ResultMeta()
	default:
		res.data = response
	}
	if res.status == 0 {
		res.status = http.StatusOK
	}
	return res
}

// write answers with a handler's outcome: apiErr when it is set, else response.
func (w *responseWriter) write(c *echo.Context, response any, apiErr IAPIError) error {
	if apiErr != nil {
		return w.writeError(c, apiErr)
	}
	return w.writeResult(c, readHandlerResult(response))
}

func (w *responseWriter) writeResult(c *echo.Context, res handlerResult) error {
	if !isWireStatus(res.status) {
		return w.refuseStatus(c, res.status, "")
	}
	if isResponseCommitted(c) {
		return nil
	}
	if resp := c.Response(); resp != nil {
		for k, vals := range res.headers {
			for _, v := range vals {
				resp.Header().Add(k, v)
			}
		}
	}
	// 204 and 304 carry no body (RFC 7230 §3.3.3). Answered before the encoder runs, so no
	// reserved-key WARN fires and nothing is sealed for a body that will not ship.
	if res.status == http.StatusNoContent || res.status == http.StatusNotModified {
		ensureTraceParentHeader(c)
		return c.NoContent(res.status)
	}
	body, failure := w.encoder.encodeResult(c, res, w.log)
	if failure != nil {
		return writeMinimalError(c, failure)
	}
	return body.send(c, res.status)
}

func (w *responseWriter) writeError(c *echo.Context, apiErr IAPIError) error {
	status := apiErrorStatus(apiErr)
	if !isWireStatus(status) {
		return w.refuseStatus(c, status, apiErr.ErrorCode())
	}
	if isResponseCommitted(c) {
		return nil
	}
	body, failure := w.encoder.encodeError(c, apiErr, w.cfg)
	if failure != nil {
		return writeMinimalError(c, failure)
	}
	return body.send(c, status)
}

// refuseStatus reports a handler's status that no response can carry, before a header is
// written. It names what the handler returned: the 500 the peer gets replaces it, and the
// error handler's own line carries only the error's type outside debug.
func (w *responseWriter) refuseStatus(c *echo.Context, status int, code string) error {
	if w.log != nil {
		lc := correlateLine(c)
		lc.stamp(w.log.Error().Int("handler_status", status).Str("code", code)).
			Msg("handler returned a status no response can carry")
	}
	return &unusableStatusError{status: status}
}

// unusableStatusError is a handler's status that no response can carry. The global error
// handler answers it, as any unhandled error, with the route's own 500, and outside debug logs
// only the type's name.
type unusableStatusError struct {
	status int
}

func (e *unusableStatusError) Error() string {
	return fmt.Sprintf("handler returned status %d, which a response cannot carry", e.status)
}

// send writes the body under status, with the trace header every framework response carries.
func (b wireBody) send(c *echo.Context, status int) error {
	ensureTraceParentHeader(c)
	if b.sealed == "" {
		return c.JSON(status, b.json)
	}
	// Set, because Blob keeps a Content-Type the handler's own headers already carry.
	c.Response().Header().Set(echo.HeaderContentType, jose.ContentType)
	return c.Blob(status, jose.ContentType, []byte(b.sealed))
}

// writeMinimalError emits a minimal {code,message} JSON envelope WITHOUT timestamp, traceId,
// trace header or any framework metadata. Used for pre-trust JOSE failures (peer is
// unauthenticated; leak nothing) and when a sealed body cannot be built: the peer is
// authenticated then, so leakage cost is low, and the alternative is no response at all,
// which forces a timeout-induced retry storm.
//
// The envelope is intentionally distinct from APIResponse — auditors can grep for
// `Content-Type: application/json` plus `"code"` without `"data"` or `"error"` keys
// to verify pre-trust failures never carry framework metadata.
func writeMinimalError(c *echo.Context, apiErr IAPIError) error {
	// SECURITY: never newErrorBody, whose details an unauthenticated peer must not see.
	payload := APIErrorResponse{Code: apiErr.ErrorCode(), Message: apiErr.Message()}
	c.Response().Header().Set(echo.HeaderContentType, "application/json")
	return c.JSON(apiErr.HTTPStatus(), payload)
}

// newErrorBody is the error object every shape sends, enveloped or bare, with the details
// devDetails admits.
func newErrorBody(apiErr IAPIError, cfg *config.Config) *APIErrorResponse {
	return &APIErrorResponse{
		Code:    apiErr.ErrorCode(),
		Message: apiErr.Message(),
		Details: devDetails(apiErr, cfg),
	}
}

// resultEnvelope is the standard {data, meta} envelope. It uses the typed frameworkEnvelope,
// which skips the meta map and its per-key any-boxing (ADR-026), and pays for the map only
// when the handler contributed meta of its own.
func resultEnvelope(c *echo.Context, res handlerResult, log logger.Logger) any {
	if len(res.meta) == 0 {
		return frameworkEnvelope{Data: res.data, Meta: newFrameworkMeta(c)}
	}
	return APIResponse{Data: res.data, Meta: mergeEnvelopeMeta(c, res.meta, log)}
}

// errorEnvelope is the standard {error, meta} envelope.
func errorEnvelope(c *echo.Context, apiErr IAPIError, cfg *config.Config) any {
	return frameworkEnvelope{Error: newErrorBody(apiErr, cfg), Meta: newFrameworkMeta(c)}
}

// envelopeEncoder sends the standard envelope as is.
type envelopeEncoder struct{}

func (envelopeEncoder) encodeResult(c *echo.Context, res handlerResult, log logger.Logger) (wireBody, IAPIError) {
	return wireBody{json: resultEnvelope(c, res, log)}, nil
}

func (envelopeEncoder) encodeError(c *echo.Context, apiErr IAPIError, cfg *config.Config) (wireBody, IAPIError) {
	return wireBody{json: errorEnvelope(c, apiErr, cfg)}, nil
}

// rawEncoder builds the bodies of a WithRawResponse route: the bare data, and a minimal
// {code, message} error with details in development only.
type rawEncoder struct{}

func (rawEncoder) encodeResult(c *echo.Context, res handlerResult, log logger.Logger) (wireBody, IAPIError) {
	if len(res.meta) > 0 && log != nil {
		// SAFETY: tolerate a nil c.Request() (SetRequest(nil), a hand-built echo.Context).
		ctx := context.Background()
		if req := c.Request(); req != nil {
			ctx = req.Context()
		}
		log.WithContext(ctx).Debug().
			Str("route", c.Path()).
			Str("type", fmt.Sprintf("%T", res.source)).
			Int("dropped_meta_keys", len(res.meta)).
			Msg("raw response mode dropped envelope meta from ResultEnvelopeProvider")
	}
	return wireBody{json: res.data}, nil
}

func (rawEncoder) encodeError(_ *echo.Context, apiErr IAPIError, cfg *config.Config) (wireBody, IAPIError) {
	return wireBody{json: newErrorBody(apiErr, cfg)}, nil
}
