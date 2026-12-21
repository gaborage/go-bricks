package httpclient

import (
	"context"
	nethttp "net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	gobrickstrace "github.com/gaborage/go-bricks/trace"
)

// Client defines the REST client interface for making HTTP requests
type Client interface {
	Get(ctx context.Context, req *Request) (*Response, error)
	Post(ctx context.Context, req *Request) (*Response, error)
	Put(ctx context.Context, req *Request) (*Response, error)
	Patch(ctx context.Context, req *Request) (*Response, error)
	Delete(ctx context.Context, req *Request) (*Response, error)
	Do(ctx context.Context, method string, req *Request) (*Response, error)
}

// Request represents an HTTP request with all necessary data
type Request struct {
	URL     string
	Headers map[string]string
	Body    []byte
	Auth    *BasicAuth
}

// Response represents an HTTP response with tracking information
type Response struct {
	StatusCode int
	Body       []byte
	Headers    nethttp.Header
	Stats      Stats
}

// Stats contains request execution statistics
type Stats struct {
	ElapsedTime time.Duration
	CallCount   int64
}

// BasicAuth contains basic authentication credentials
type BasicAuth struct {
	Username string
	Password string
}

// RequestInterceptor is called before sending the request
type RequestInterceptor func(ctx context.Context, req *nethttp.Request) error

// ResponseInterceptor is called after receiving the response
type ResponseInterceptor func(ctx context.Context, req *nethttp.Request, resp *nethttp.Response) error

// Config holds the REST client configuration
type Config struct {
	Timeout              time.Duration
	MaxRetries           int
	RetryDelay           time.Duration
	RequestInterceptors  []RequestInterceptor
	ResponseInterceptors []ResponseInterceptor
	BasicAuth            *BasicAuth
	DefaultHeaders       map[string]string
	// LogPayloads enables debug-level logging of headers and body payloads
	LogPayloads bool
	// MaxPayloadLogBytes caps the number of body bytes logged when LogPayloads is enabled
	MaxPayloadLogBytes int
	// TraceIDHeader configures the header name used for trace ID propagation (default: X-Request-ID).
	// Under X-Request-ID (any case) the client sends only an id trace.ValidateRequestID accepts;
	// under any other header it sends any id without a control byte, so vendor formats pass.
	// A value the caller sets through Request.Headers or DefaultHeaders is sent as it is.
	TraceIDHeader string
	// NewTraceID generates a trace ID when the extractor yields none the header accepts
	// (default: uuid). It runs at most once per call: every attempt sends the same id. A
	// result the header refuses is replaced by a fresh UUID, never truncated.
	NewTraceID func() string
	// TraceIDExtractor allows advanced extraction of a trace ID from context; return ok=false,
	// or an id the header refuses (see TraceIDHeader), to fall back to the generator.
	TraceIDExtractor func(_ context.Context) (traceID string, ok bool)
	// EnableW3CTrace enables W3C Trace Context (traceparent/tracestate) propagation and generation
	EnableW3CTrace bool
	// PeerName is a low-cardinality logical service name attached to every metric emitted
	// by this client. Intended for SLO attribution (e.g., "stripe", "visa-vts").
	// When unset, only the high-cardinality server.address is recorded.
	PeerName string
}

// NewTraceIDInterceptor creates a request interceptor that adds trace ID headers
// This provides an alternative approach for users who want explicit control
func NewTraceIDInterceptor() RequestInterceptor {
	return NewTraceIDInterceptorFor(gobrickstrace.HeaderXRequestID)
}

// NewTraceIDInterceptorFor creates an interceptor that uses a custom header name. It sends the
// context's trace ID when the header accepts it (see Config.TraceIDHeader), otherwise the id the
// client mints for the call, the same on every attempt.
func NewTraceIDInterceptorFor(header string) RequestInterceptor {
	if header == "" {
		header = gobrickstrace.HeaderXRequestID
	}
	return func(ctx context.Context, req *nethttp.Request) error {
		if req.Header.Get(header) == "" {
			id, _ := gobrickstrace.IDFromContext(ctx)
			if id = outboundTraceID(header, id); id == "" {
				id = mintedTraceID(ctx, header)
			}
			req.Header.Set(header, id)
		}
		return nil
	}
}

// outboundTraceID returns id when the client may send it under header, otherwise "".
// X-Request-ID answers to the one request-id grammar every other door applies (ADR-070);
// a custom header carries vendor formats that grammar refuses, so only a control byte
// (tab included, though net/http would send it) disqualifies the id there.
func outboundTraceID(header, id string) string {
	if strings.EqualFold(header, gobrickstrace.HeaderXRequestID) {
		return gobrickstrace.ValidateRequestID(id)
	}
	if strings.ContainsFunc(id, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return ""
	}
	return id
}

// freshTraceID mints the id sent when no source yields one the header accepts.
func freshTraceID() string {
	return uuid.New().String()
}

type callTraceIDsKey struct{}

// callTraceIDs holds the ids one Do call mints, each on first use, so every attempt, and
// every header filled on it, sends the same one.
type callTraceIDs struct {
	generated func() string // the generator's id
	fresh     func() string // the UUID a header takes when it refuses generated
}

// withCallTraceIDs starts a call's minted ids.
func withCallTraceIDs(ctx context.Context, generator func() string) context.Context {
	return context.WithValue(ctx, callTraceIDsKey{}, &callTraceIDs{
		generated: sync.OnceValue(generator),
		fresh:     sync.OnceValue(freshTraceID),
	})
}

// mintedTraceID returns the id the call behind ctx mints for header. An interceptor run
// outside a client's call has no such call, and gets a fresh UUID each time.
func mintedTraceID(ctx context.Context, header string) string {
	ids, ok := ctx.Value(callTraceIDsKey{}).(*callTraceIDs)
	if !ok {
		return freshTraceID()
	}
	if id := outboundTraceID(header, ids.generated()); id != "" {
		return id
	}
	return ids.fresh()
}
