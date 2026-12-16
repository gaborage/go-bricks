package logger

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/rs/zerolog"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// ZeroLogger wraps zerolog.Logger to implement the Logger interface.
// It provides structured logging functionality with configurable output formatting.
type ZeroLogger struct {
	zlog         *zerolog.Logger
	filter       *SensitiveDataFilter
	pretty       bool // tracks if logger uses pretty (console) formatting vs JSON
	severityHook func(zerolog.Level)
	ids          lineIDs // the ids WithContext found, written per line by fillIDs
	owns         idKeys  // the id keys WithFields baked into zlog
}

// Ensure ZeroLogger implements the interface
var _ Logger = (*ZeroLogger)(nil)

var callerMarshalOnce sync.Once

// New creates a new ZeroLogger instance with the specified log level and formatting options.
// If pretty is true, output will be formatted for human readability.
func New(level string, pretty bool) *ZeroLogger {
	return NewWithFilter(level, pretty, DefaultFilterConfig())
}

// NewWithFilter creates a new ZeroLogger instance with custom filter configuration.
// This allows applications to customize which fields are considered sensitive.
func NewWithFilter(level string, pretty bool, filterConfig *FilterConfig) *ZeroLogger {
	callerMarshalOnce.Do(func() {
		zerolog.CallerMarshalFunc = func(_ uintptr, file string, line int) string {
			base := filepath.Base(file)
			parent := filepath.Base(filepath.Dir(file))
			if parent != "." && parent != "" {
				return parent + "/" + base + ":" + strconv.Itoa(line)
			}
			return base + ":" + strconv.Itoa(line)
		}
	})

	var l zerolog.Logger

	if pretty {
		l = zerolog.New(zerolog.ConsoleWriter{
			Out:           os.Stdout,
			TimeFormat:    time.RFC3339,
			FormatPrepare: quoteControlMessage,
		}).With().Timestamp().CallerWithSkipFrameCount(3).Logger()
	} else {
		l = zerolog.New(os.Stdout).With().Timestamp().CallerWithSkipFrameCount(3).Logger()
	}

	zLevel, err := zerolog.ParseLevel(level)
	if err != nil {
		zLevel = zerolog.InfoLevel
	}
	l = l.Level(zLevel)

	// Initialize the sensitive data filter with provided configuration
	filter := NewSensitiveDataFilter(filterConfig)

	zl := &ZeroLogger{zlog: &l, filter: filter, pretty: pretty}
	// Judged on the EFFECTIVE needle list, not the raw slice: construction drops
	// entries that are empty after trimming, so a list made only of those masks
	// nothing and has to warn like an empty one.
	if len(filter.needles.fields) == 0 {
		l.Warn().Msg("sensitive-data masking is DISABLED: FilterConfig.SensitiveFields is empty — " +
			"if you meant to change only MaskValue, start from logger.DefaultFilterConfig()")
	}
	return zl
}

// WithContext returns a logger with context information attached.
// It follows a two-phase approach for maximum flexibility:
//
// Phase 1 (Explicit): If the context contains an explicit zerolog logger
// (set via zerolog.Ctx), that logger takes precedence. This maintains
// backward compatibility with existing code that uses zerolog's context pattern.
//
// Phase 2 (Automatic): If no explicit logger is found, every line the bound
// logger sends carries the ids the context holds: correlation_id (the request id),
// action_id (the unit of work), and trace_id/span_id when a span is active. A line
// that sets one of those keys itself keeps its own value; correlation_id and
// action_id pass the same name masking as any other field, trace_id and span_id
// are never masked (ADR-190). Rebinding replaces the ids.
// An explicit logger from Phase 1 gets none of them.
//
// This hybrid approach provides:
//   - Deterministic behavior: same context always produces same logger
//   - Backward compatibility: existing zerolog.Ctx usage continues to work
//   - Automatic correlation: trace IDs appear in logs without boilerplate
func (l *ZeroLogger) WithContext(ctx any) Logger {
	if c, ok := ctx.(context.Context); ok {
		hook := l.severityHook
		if ctxHook := severityHookFromContext(c); ctxHook != nil {
			hook = ctxHook
		}

		// OPTION 1: Explicit logger in context (backward compatibility)
		// Check if there's an explicit zerolog logger set in the context
		zl := zerolog.Ctx(c)
		if zl != nil && zl.GetLevel() != zerolog.Disabled {
			return &ZeroLogger{zlog: zl, filter: l.filter, pretty: l.pretty, severityHook: hook}
		}

		// OPTION 2: the ids ctx carries, written when each line is sent.
		bound := *l
		bound.severityHook = hook
		bound.ids = idsFromContext(c)
		return &bound
	}
	return l
}

// WithFields returns a logger with additional fields attached to all log entries.
func (l *ZeroLogger) WithFields(fields map[string]any) Logger {
	// Filter sensitive data from fields before adding them
	if l.filter != nil {
		fields = l.filter.FilterFields(fields)
		marshalNilErrors(fields)
	}
	log := l.zlog.With().Fields(fields).Logger()
	derived := *l
	derived.zlog = &log
	derived.owns |= idKeysOf(fields)
	return &derived
}

// marshalNilErrors replaces each typed-nil pointer error with what zerolog's
// Fields would write for it. Fields writes the key and then no value when
// ErrorMarshalFunc returns a nil pointer, which leaves every later line invalid
// JSON; drop this once a zerolog bump carries rs/zerolog#802.
func marshalNilErrors(fields map[string]any) {
	for key, value := range fields {
		if err, ok := value.(error); ok && isNilPointer(err) {
			fields[key] = marshalError(err)
		}
	}
}

// marshalError calls ErrorMarshalFunc once and returns what zerolog's AnErr would
// write for err: nil for no field, else a string, an object or raw JSON, which
// Fields and Interface render without calling ErrorMarshalFunc again.
func marshalError(err error) any {
	marshaled := zerolog.ErrorMarshalFunc(err)
	if marshaled == nil {
		return nil
	}
	if object, ok := marshaled.(zerolog.LogObjectMarshaler); ok {
		return objectOnly{object}
	}
	if e, ok := marshaled.(error); ok {
		if isNilPointer(e) {
			return nil
		}
		return e.Error()
	}
	if s, ok := marshaled.(string); ok {
		return s
	}
	encoded, encodeErr := zerolog.InterfaceMarshalFunc(marshaled)
	if encodeErr != nil {
		return fmt.Sprintf("marshaling error: %v", encodeErr)
	}
	return json.RawMessage(encoded)
}

// objectOnly hides an Error method, so Fields renders the value as an object.
type objectOnly struct{ zerolog.LogObjectMarshaler }

// OTelProvider is a minimal interface for accessing OpenTelemetry logger provider
// and configuration. This interface allows the logger package to integrate with
// observability without creating circular dependencies.
type OTelProvider interface {
	// LoggerProvider returns the configured logger provider.
	// Returns nil if logging is disabled.
	LoggerProvider() *sdklog.LoggerProvider

	// ShouldDisableStdout returns true if stdout should be disabled when OTLP is enabled.
	// This method is implemented via type assertion to avoid exposing internal config.
	ShouldDisableStdout() bool
}

// WithOTelProvider attaches an OpenTelemetry logger provider for OTLP log export.
// Returns the same logger if provider is nil/disabled, or creates a new logger
// with dual output (stdout + OTLP) or OTLP-only based on the provider's configuration.
//
// IMPORTANT: OTLP export requires JSON mode (pretty=false). This method fails fast
// with a panic if pretty mode is active, ensuring configuration errors are caught
// during initialization rather than silently degrading observability.
//
// Configuration conflict detection:
//   - If logger is created with pretty=true AND OTLP export is enabled, panics with
//     clear error message directing user to fix their configuration.
//
// Output modes:
//   - DisableStdout=false (default): logs go to both stdout and OTLP (useful for dev)
//   - DisableStdout=true: logs only go to OTLP (production efficiency)
func (l *ZeroLogger) WithOTelProvider(provider OTelProvider) *ZeroLogger {
	if provider == nil || provider.LoggerProvider() == nil {
		return l
	}

	// Fail-fast: pretty mode incompatible with OTLP bridge
	// The OTel bridge requires JSON output to parse log entries, but pretty mode
	// outputs human-readable console format. Rather than silently skip OTLP export,
	// we fail fast to ensure users are aware of the configuration conflict.
	if l.pretty {
		panic("OTLP log export requires JSON mode (pretty=false). " +
			"Configuration conflict detected: logger.pretty=true AND observability.logs.enabled=true. " +
			"Fix: Set logger.pretty=false in config or disable observability.logs.enabled")
	}

	bridge := NewOTelBridge(provider.LoggerProvider())
	if bridge == nil {
		// Defensive: NewOTelBridge returns nil only for a nil provider, which is already
		// guaranteed non-nil above; kept as a belt-and-suspenders guard.
		return l
	}

	// Determine output destination based on DisableStdout configuration
	var output io.Writer
	if provider.ShouldDisableStdout() {
		// OTLP only - reduces disk I/O in production
		output = bridge
	} else {
		// Both stdout and OTLP - useful for local debugging
		output = io.MultiWriter(os.Stdout, bridge)
	}

	// Swap the writer while preserving all existing context, fields, and hooks
	// Using Output() instead of zerolog.New() maintains the logger's accumulated state
	newLog := l.zlog.Output(output)

	out := *l // keeps the bound ids and the id keys zlog already carries
	out.zlog = &newLog
	return &out
}
