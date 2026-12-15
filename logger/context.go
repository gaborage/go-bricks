package logger

import (
	"context"

	"github.com/rs/zerolog"

	"github.com/gaborage/go-bricks/internal/action"
)

// contextKey is the type for context keys to avoid collisions
type contextKey string

const (
	// severityHookKey stores a callback for request-level severity tracking
	severityHookKey contextKey = "severity_hook"
)

// countersFromContext returns the unit of work's counters, or nil when the
// context is nil or carries no unit (preserving nil-safe zero-value reads). The
// server seeds one per request and the messaging pipeline one per consumed
// message (internal/action), so a database or publish call counts against the
// unit it ran in.
func countersFromContext(ctx context.Context) *action.Action { return action.From(ctx) }

// WithRequestCounters attaches the shared per-request counters struct (AMQP and
// DB operation counts and elapsed times) exactly once. It is idempotent — a second
// call returns the context unchanged, never resetting recorded values — and
// nil-safe (a nil context is returned as-is). A seeded context exposes all four
// counters.
func WithRequestCounters(ctx context.Context) context.Context { return action.SeedCounters(ctx) }

// WithSeverityHook attaches a severity hook to the context. The logging adapter calls it for
// every WARN/ERROR line logged through the context, enabled or not, and the request
// middleware raises the request's access line to that level; it never drops the line.
func WithSeverityHook(ctx context.Context, hook func(zerolog.Level)) context.Context {
	if ctx == nil || hook == nil {
		return ctx
	}
	return context.WithValue(ctx, severityHookKey, hook)
}

// severityHookFromContext retrieves the severity hook from the context when present.
func severityHookFromContext(ctx context.Context) func(zerolog.Level) {
	if ctx == nil {
		return nil
	}
	if hook, ok := ctx.Value(severityHookKey).(func(zerolog.Level)); ok {
		return hook
	}
	return nil
}

// IncrementAMQPCounter increments the AMQP message counter in the context
func IncrementAMQPCounter(ctx context.Context) {
	if c := countersFromContext(ctx); c != nil {
		c.AMQPCount.Add(1)
	}
}

// GetAMQPCounter returns the current AMQP message count from the context
func GetAMQPCounter(ctx context.Context) int64 {
	if c := countersFromContext(ctx); c != nil {
		return c.AMQPCount.Load()
	}
	return 0
}

// AddAMQPElapsed adds elapsed nanoseconds to the AMQP elapsed time in the context
func AddAMQPElapsed(ctx context.Context, nanos int64) {
	if c := countersFromContext(ctx); c != nil {
		c.AMQPElapsed.Add(nanos)
	}
}

// GetAMQPElapsed returns the current AMQP elapsed time in nanoseconds from the context
func GetAMQPElapsed(ctx context.Context) int64 {
	if c := countersFromContext(ctx); c != nil {
		return c.AMQPElapsed.Load()
	}
	return 0
}

// IncrementDBCounter increments the database operation counter in the context
func IncrementDBCounter(ctx context.Context) {
	if c := countersFromContext(ctx); c != nil {
		c.DBCount.Add(1)
	}
}

// GetDBCounter returns the current database operation count from the context
func GetDBCounter(ctx context.Context) int64 {
	if c := countersFromContext(ctx); c != nil {
		return c.DBCount.Load()
	}
	return 0
}

// AddDBElapsed adds elapsed nanoseconds to the database elapsed time in the context
func AddDBElapsed(ctx context.Context, nanos int64) {
	if c := countersFromContext(ctx); c != nil {
		c.DBElapsed.Add(nanos)
	}
}

// GetDBElapsed returns the current database elapsed time in nanoseconds from the context
func GetDBElapsed(ctx context.Context) int64 {
	if c := countersFromContext(ctx); c != nil {
		return c.DBElapsed.Load()
	}
	return 0
}
