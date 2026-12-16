// Package logger provides logging functionality with zerolog adapter
package logger

import (
	"encoding/json"
	"time"

	"github.com/rs/zerolog"
)

// LogEventAdapter adapts zerolog events to our logger interface
type LogEventAdapter struct {
	event  *zerolog.Event
	filter *SensitiveDataFilter
	level  zerolog.Level
	hook   func(zerolog.Level)
	ids    lineIDs // what the bound context supplied; fillIDs writes them
	set    idKeys  // the id keys this line already carries
}

// maskIfSensitive masks the key in place when it is sensitive, signaling via ok. It
// also records an id key the line sets itself, so fillIDs does not write it again.
// Centralizes the typed-method mask check so adding a new typed slot (e.g. Float64) cannot
// silently bypass the privacy boundary by forgetting to wire the same conditional.
// zerolog's *Event.Interface mutates the event in place and returns the same pointer, so
// reusing the receiver here avoids allocating a wrapper per masked field.
func (lea *LogEventAdapter) maskIfSensitive(key string) (LogEvent, bool) {
	lea.set |= idKeyOf(key)
	if lea.filter != nil && lea.filter.isSensitiveField(key) {
		lea.event = lea.event.Interface(key, lea.filter.config.MaskValue)
		return lea, true
	}
	return nil, false
}

// Msg logs the message
func (lea *LogEventAdapter) Msg(msg string) {
	lea.trackSeverity()
	lea.fillIDs()
	lea.event.Msg(msg)
}

// Msgf logs a formatted message
func (lea *LogEventAdapter) Msgf(format string, args ...any) {
	lea.trackSeverity()
	lea.fillIDs()
	lea.event.Msgf(format, args...)
}

// Err adds an error to the log event. With neither an ErrorRedactor nor an
// "error" needle configured, it hands the error to zerolog's own Err without
// rendering it. Otherwise a typed-nil pointer error (a nil pointer inside a
// non-nil error) emits no field and never reaches the redactor, and the message
// is rendered only on a needle hit with no redactor.
func (lea *LogEventAdapter) Err(err error) LogEvent {
	// A nil err emits nothing (zerolog's own behavior) and never reaches the
	// redactor. Neither does a disabled level: zerolog hands back a nil *Event
	// there and drops the field, but a redactor is unbounded consumer code, so
	// the framework checks before paying for it rather than after — unlike the
	// bounded needle lookups the other typed methods run.
	if err != nil && lea.event != nil && lea.filter != nil && lea.rewriteErr(err) {
		return lea
	}
	if lea.event != nil && lea.ids.supplies(idKeyOf(zerolog.ErrorFieldName)) {
		lea.errUnderIDKey(err)
		return lea
	}
	lea.event = lea.event.Err(err)
	return lea
}

// claimErrorField records the error field as the line's own when an application
// has named zerolog's error field after an id key, so fillIDs does not add the
// context's value beside the error.
func (lea *LogEventAdapter) claimErrorField() {
	lea.set |= idKeyOf(zerolog.ErrorFieldName)
}

// errUnderIDKey writes Err's field when an application has named zerolog's error
// field after an id key the bound context supplies. It calls ErrorMarshalFunc once,
// through marshalError, and claims the key exactly when a field is written, so
// fillIDs neither repeats the key nor drops the context's value from a line whose
// error wrote nothing. It writes no stack field, which only a zerolog logger with
// Stack() enabled would add: the framework never enables it, and a zerolog logger
// put in the context gets no ids, so it never reaches here.
func (lea *LogEventAdapter) errUnderIDKey(err error) {
	switch value := marshalError(err).(type) {
	case nil:
		return
	case string:
		lea.event = lea.event.Str(zerolog.ErrorFieldName, value)
	case json.RawMessage:
		lea.event = lea.event.RawJSON(zerolog.ErrorFieldName, value)
	default: // an object: Interface renders a LogObjectMarshaler as one
		lea.event = lea.event.Interface(zerolog.ErrorFieldName, value)
	}
	lea.claimErrorField()
}

// rewriteErr writes Err's field itself when a redactor is set or "error" is a
// needle, reporting whether it took over; false leaves zerolog's own Err to it.
func (lea *LogEventAdapter) rewriteErr(err error) bool {
	sensitive := lea.filter.isSensitiveField(zerolog.ErrorFieldName)
	// Where the adapter writes the field itself, it drops a typed nil the way
	// zerolog does on the plain path: its Error() may dereference nil, and a
	// redactor is consumer code that would render it.
	if (sensitive || lea.filter.hasErrorRedactor()) && isNilPointer(err) {
		return true
	}
	if redacted, ok := lea.filter.redactError(err); ok {
		// The redactor's output goes under zerolog's own field name. Masking
		// runs on it, not instead of it: both configured is the
		// stricter-of-the-two case, and the redacted string is still a value
		// under a field name the operator called sensitive.
		if masked, hit := lea.filter.maskField(zerolog.ErrorFieldName, redacted); hit {
			redacted = masked
		}
		lea.claimErrorField()
		lea.event = lea.event.Str(zerolog.ErrorFieldName, redacted)
		return true
	}
	// Field-name masking applies here too, so this door agrees with Str about a
	// field the operator marked sensitive. Without it, moving a call site from
	// Str("error", …) to Err would silently drop that masking and ship the
	// message in clear (CWE-532, found reviewing #1182). Only a HIT renders the
	// message — a miss falls through to zerolog's own Err, so the default
	// configuration, where "error" is not a needle, keeps its byte-identical
	// rendering and its ErrorMarshalFunc.
	if sensitive {
		lea.claimErrorField()
		lea.event = lea.event.Str(zerolog.ErrorFieldName, lea.filter.maskString(err.Error()))
		return true
	}
	return false
}

// Str adds a string field to the log event
func (lea *LogEventAdapter) Str(key, value string) LogEvent {
	lea.set |= idKeyOf(key)
	if lea.filter != nil {
		// The name decides first, and it decides alone: a sensitive key masks
		// whatever the value holds, payload or not.
		if lea.filter.isSensitiveField(key) {
			lea.event = lea.event.Str(key, lea.filter.maskString(value))
			return lea
		}
		// Then the payload door, called with the CONCRETE string rather than
		// through FilterValue — whose `any` parameter boxes the string header,
		// an allocation on every string field logged, paid before the door's
		// cheap not-a-payload rejection has even run. Benchmarked against an
		// unfiltered logger: this door now costs what zerolog's own Str costs.
		if filtered, handled := opaquePayloadValue(lea.filter, value); handled {
			lea.event = lea.event.Interface(key, filtered)
			return lea
		}
	}
	lea.event = lea.event.Str(key, value)
	return lea
}

// Int adds an integer field to the log event
func (lea *LogEventAdapter) Int(key string, value int) LogEvent {
	if masked, ok := lea.maskIfSensitive(key); ok {
		return masked
	}
	lea.event = lea.event.Int(key, value)
	return lea
}

// Int64 adds an int64 field to the log event
func (lea *LogEventAdapter) Int64(key string, value int64) LogEvent {
	if masked, ok := lea.maskIfSensitive(key); ok {
		return masked
	}
	lea.event = lea.event.Int64(key, value)
	return lea
}

// Uint64 adds a uint64 field to the log event
func (lea *LogEventAdapter) Uint64(key string, value uint64) LogEvent {
	if masked, ok := lea.maskIfSensitive(key); ok {
		return masked
	}
	lea.event = lea.event.Uint64(key, value)
	return lea
}

// Dur adds a duration field to the log event
func (lea *LogEventAdapter) Dur(key string, d time.Duration) LogEvent {
	if masked, ok := lea.maskIfSensitive(key); ok {
		return masked
	}
	lea.event = lea.event.Dur(key, d)
	return lea
}

// Interface adds an any field to the log event
func (lea *LogEventAdapter) Interface(key string, i any) LogEvent {
	lea.set |= idKeyOf(key)
	if lea.filter != nil {
		i = lea.filter.FilterValue(key, i)
	}
	lea.event = lea.event.Interface(key, i)
	return lea
}

// Bytes adds a byte slice field to the log event.
//
// A byte slice is an OPAQUE payload: the name filter sees one leaf called by
// this key, however many named fields the bytes carry of their own. So the
// payload goes through the filter rather than straight to the encoder, and what
// comes back decides the door — an untouched payload keeps zerolog's own Bytes
// rendering, while a masked one is written as the value the filter chose
// (#1133).
//
// It calls the payload door DIRECTLY rather than through FilterValue, whose
// parameter is `any`: a slice header does not fit in an interface word, so
// boxing one costs an allocation on every byte-slice field logged — paid before
// the cheap not-JSON rejection inside the door has even run. The door answers
// without boxing on the untouched path, which is the common one.
func (lea *LogEventAdapter) Bytes(key string, val []byte) LogEvent {
	if masked, ok := lea.maskIfSensitive(key); ok {
		return masked
	}
	if lea.filter != nil {
		if filtered, handled := opaquePayloadValue(lea.filter, val); handled {
			lea.event = lea.event.Interface(key, filtered)
			return lea
		}
	}
	lea.event = lea.event.Bytes(key, val)
	return lea
}

// Bool adds a boolean field to the log event
func (lea *LogEventAdapter) Bool(key string, value bool) LogEvent {
	lea.set |= idKeyOf(key)
	if lea.filter != nil {
		filtered := lea.filter.FilterValue(key, value)
		if b, ok := filtered.(bool); ok {
			lea.event = lea.event.Bool(key, b)
			return lea
		}
		// Sensitive field was masked to a string — fall back to Interface to preserve the mask
		lea.event = lea.event.Interface(key, filtered)
		return lea
	}
	lea.event = lea.event.Bool(key, value)
	return lea
}

// Enabled reports whether the underlying zerolog event will be emitted. It is
// nil-safe: zerolog returns a nil *Event for disabled levels, and *Event.Enabled
// returns false on a nil receiver.
func (lea *LogEventAdapter) Enabled() bool {
	return lea.event.Enabled()
}

func (lea *LogEventAdapter) trackSeverity() {
	if lea.hook != nil && lea.level >= zerolog.WarnLevel {
		lea.hook(lea.level)
	}
}

// Info creates an info-level log event
func (l *ZeroLogger) Info() LogEvent {
	return &LogEventAdapter{event: l.zlog.Info(), filter: l.filter, level: zerolog.InfoLevel, hook: l.severityHook, ids: l.ids, set: l.owns}
}

func (l *ZeroLogger) Error() LogEvent {
	return &LogEventAdapter{event: l.zlog.Error(), filter: l.filter, level: zerolog.ErrorLevel, hook: l.severityHook, ids: l.ids, set: l.owns}
}

// Debug creates a debug-level log event
func (l *ZeroLogger) Debug() LogEvent {
	return &LogEventAdapter{event: l.zlog.Debug(), filter: l.filter, level: zerolog.DebugLevel, hook: l.severityHook, ids: l.ids, set: l.owns}
}

// Warn creates a warning-level log event
func (l *ZeroLogger) Warn() LogEvent {
	return &LogEventAdapter{event: l.zlog.Warn(), filter: l.filter, level: zerolog.WarnLevel, hook: l.severityHook, ids: l.ids, set: l.owns}
}

// Fatal creates a fatal-level log event
func (l *ZeroLogger) Fatal() LogEvent {
	return &LogEventAdapter{event: l.zlog.Fatal(), filter: l.filter, level: zerolog.FatalLevel, hook: l.severityHook, ids: l.ids, set: l.owns}
}
