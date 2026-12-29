package server

import (
	"context"
	"fmt"
	"net/http"

	"github.com/labstack/echo/v5"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/logger"
)

// responseWriter writes the responses of one enveloped or raw route. RegisterHandler picks it
// once, when it wraps the route, and everything that answers for the route goes through it: the
// handler's result, a refusal on the way to the handler, and the global error handler after a
// panic. A JOSE route seals in joseHandleResponse and shares only refuseStatus. The rules both
// wire shapes share live here (result precedence, status, headers, bodyless statuses,
// the committed-response guard, the trace header); a responseEncoder adds only the body.
type responseWriter struct {
	cfg     *config.Config
	log     logger.Logger // nilable
	encoder responseEncoder
}

// responseEncoder builds the body of one wire shape and writes nothing.
type responseEncoder interface {
	encodeResult(c *echo.Context, res handlerResult, log logger.Logger) any
	encodeError(c *echo.Context, apiErr IAPIError, cfg *config.Config) any
}

// handlerResult is a handler's success, read once from whichever provider it implements.
type handlerResult struct {
	status  int
	headers http.Header
	data    any
	meta    map[string]any
	source  any // the handler's return value, named by type in a log line
}

// newRouteResponseWriter returns the writer for a route: raw under WithRawResponse, else the
// standard envelope.
func newRouteResponseWriter(cfg *config.Config, log logger.Logger, rawResponse bool) *responseWriter {
	w := &responseWriter{cfg: cfg, log: log, encoder: envelopeEncoder{}}
	if rawResponse {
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
	// reserved-key WARN fires for a body that will not ship.
	ensureTraceParentHeader(c)
	if res.status == http.StatusNoContent || res.status == http.StatusNotModified {
		return c.NoContent(res.status)
	}
	return c.JSON(res.status, w.encoder.encodeResult(c, res, w.log))
}

func (w *responseWriter) writeError(c *echo.Context, apiErr IAPIError) error {
	status := apiErrorStatus(apiErr)
	if !isWireStatus(status) {
		return w.refuseStatus(c, status, apiErr.ErrorCode())
	}
	if isResponseCommitted(c) {
		return nil
	}
	ensureTraceParentHeader(c)
	return c.JSON(status, w.encoder.encodeError(c, apiErr, w.cfg))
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
	return &unusableStatusError{status: status, code: code}
}

// unusableStatusError is a handler's status that no response can carry. The global error
// handler answers it, as any unhandled error, with the route's own 500, and outside debug logs
// only the type's name.
type unusableStatusError struct {
	status int
	code   string // the handler's error code; empty for a success
}

func (e *unusableStatusError) Error() string {
	return fmt.Sprintf("handler returned status %d, which a response cannot carry", e.status)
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

func (envelopeEncoder) encodeResult(c *echo.Context, res handlerResult, log logger.Logger) any {
	return resultEnvelope(c, res, log)
}

func (envelopeEncoder) encodeError(c *echo.Context, apiErr IAPIError, cfg *config.Config) any {
	return errorEnvelope(c, apiErr, cfg)
}

// rawEncoder builds the bodies of a WithRawResponse route: the bare data, and a minimal
// {code, message} error with details in development only.
type rawEncoder struct{}

func (rawEncoder) encodeResult(c *echo.Context, res handlerResult, log logger.Logger) any {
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
	return res.data
}

func (rawEncoder) encodeError(_ *echo.Context, apiErr IAPIError, cfg *config.Config) any {
	return newErrorBody(apiErr, cfg)
}
