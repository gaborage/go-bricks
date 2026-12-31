package tracking

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"

	"github.com/gaborage/go-bricks/logger"
	obtest "github.com/gaborage/go-bricks/observability/testing"
	testconsts "github.com/gaborage/go-bricks/testing"
)

const (
	singleEventExpected = "expected a single log event, got %d"
)

type eventRecord struct {
	Level  string
	Msg    string
	Err    error
	Fields map[string]any
}

// recordingLogger is a recording SPY: it records every adapter method call —
// including calls made on disabled events (e.g. Msg on a dropped WARN) — so tests
// can assert exactly what production invoked. Enabled() faithfully reports the
// per-level state (via disabledLevels), but the spy intentionally does NOT emulate
// zerolog's drop-the-line behavior: a disabled event still records its Msg and any
// fields set on it, letting tests verify the severity-escalation path (Msg is called
// on a disabled WARN/ERROR) while also asserting the field-build short-circuit.
type recordingLogger struct {
	sink   *recordingSink
	fields map[string]any
	// disabledLevels holds level names for which the produced event reports
	// Enabled() == false and records no fields — emulating zerolog dropping
	// events below the configured threshold (e.g. debug at LOG_LEVEL=info).
	disabledLevels map[string]bool
}

type recordingSink struct {
	events []*eventRecord
}

type recordingEvent struct {
	record  *eventRecord
	enabled bool
}

func newRecordingLogger() *recordingLogger {
	return &recordingLogger{
		sink:           &recordingSink{},
		fields:         map[string]any{},
		disabledLevels: map[string]bool{},
	}
}

// newRecordingLoggerWithDisabled returns a recordingLogger whose events at the given
// levels report Enabled() == false (and therefore must not have fields built on them).
func newRecordingLoggerWithDisabled(levels ...string) *recordingLogger {
	l := newRecordingLogger()
	for _, lvl := range levels {
		l.disabledLevels[lvl] = true
	}
	return l
}

func (l *recordingLogger) clone() *recordingLogger {
	cloned := &recordingLogger{
		sink:           l.sink,
		fields:         make(map[string]any, len(l.fields)),
		disabledLevels: make(map[string]bool, len(l.disabledLevels)),
	}
	for k, v := range l.fields {
		cloned.fields[k] = v
	}
	// Deep-copy disabledLevels too (symmetry with fields); avoids a clone sharing
	// the parent's level map and decoupling the spy's enablement state.
	for k, v := range l.disabledLevels {
		cloned.disabledLevels[k] = v
	}
	return cloned
}

func (l *recordingLogger) newEvent(level string) logger.LogEvent {
	record := &eventRecord{
		Level:  level,
		Fields: make(map[string]any, len(l.fields)),
	}
	for k, v := range l.fields {
		record.Fields[k] = v
	}
	l.sink.events = append(l.sink.events, record)
	return &recordingEvent{record: record, enabled: !l.disabledLevels[level]}
}

func (l *recordingLogger) Info() logger.LogEvent  { return l.newEvent(levelInfo) }
func (l *recordingLogger) Error() logger.LogEvent { return l.newEvent(levelError) }
func (l *recordingLogger) Debug() logger.LogEvent { return l.newEvent(levelDebug) }
func (l *recordingLogger) Warn() logger.LogEvent  { return l.newEvent(levelWarn) }
func (l *recordingLogger) Fatal() logger.LogEvent { return l.newEvent(levelFatal) }

func (l *recordingLogger) WithContext(_ any) logger.Logger { return l.clone() }

func (l *recordingLogger) WithFields(fields map[string]any) logger.Logger {
	cloned := l.clone()
	for k, v := range fields {
		cloned.fields[k] = v
	}
	return cloned
}

func (l *recordingLogger) events() []*eventRecord {
	return l.sink.events
}

func (e *recordingEvent) Msg(msg string) {
	e.record.Msg = msg
}

func (e *recordingEvent) Msgf(format string, args ...any) {
	e.record.Msg = fmt.Sprintf(format, args...)
}

func (e *recordingEvent) Err(err error) logger.LogEvent {
	e.record.Err = err
	return e
}

func (e *recordingEvent) Str(key, value string) logger.LogEvent {
	e.record.Fields[key] = value
	return e
}

func (e *recordingEvent) Int(key string, value int) logger.LogEvent {
	e.record.Fields[key] = value
	return e
}

func (e *recordingEvent) Int64(key string, value int64) logger.LogEvent {
	e.record.Fields[key] = value
	return e
}

func (e *recordingEvent) Uint64(key string, value uint64) logger.LogEvent {
	e.record.Fields[key] = value
	return e
}

func (e *recordingEvent) Dur(key string, d time.Duration) logger.LogEvent {
	e.record.Fields[key] = d
	return e
}

func (e *recordingEvent) Interface(key string, value any) logger.LogEvent {
	e.record.Fields[key] = value
	return e
}

func (e *recordingEvent) Bytes(key string, value []byte) logger.LogEvent {
	copied := append([]byte(nil), value...)
	e.record.Fields[key] = copied
	return e
}

func (e *recordingEvent) Bool(key string, value bool) logger.LogEvent {
	e.record.Fields[key] = value
	return e
}

func (e *recordingEvent) Enabled() bool { return e.enabled }

func TestTruncateStringNoTruncation(t *testing.T) {
	original := "short"
	if TruncateString(original, len(original)+1) != original {
		t.Fatalf("expected string to remain unchanged when shorter than max")
	}
	if TruncateString(original, 0) != original {
		t.Fatalf("expected string to remain unchanged when max <= 0")
	}
}

func TestTruncateStringShortMax(t *testing.T) {
	value := "abcdef"
	if got := TruncateString(value, 3); got != "abc" {
		t.Fatalf("expected first max characters when max <= 3, got %q", got)
	}
}

func TestTruncateStringAddsEllipsis(t *testing.T) {
	value := "abcdefghij"
	if got := TruncateString(value, 6); got != "abc..." {
		t.Fatalf("unexpected truncated result: %q", got)
	}
}

func TestSanitizeArgsHandlesVariousTypes(t *testing.T) {
	args := []any{"verylong", []byte{0x01, 0x02}, 12345}
	sanitized := SanitizeArgs(args, 5)
	if sanitized[0] != "ve..." {
		t.Fatalf("expected truncated string, got %v", sanitized[0])
	}
	if sanitized[1] != "<bytes len=2>" {
		t.Fatalf("expected byte placeholder, got %v", sanitized[1])
	}
	if sanitized[2] != "12345" {
		t.Fatalf("expected formatted scalar, got %v", sanitized[2])
	}
}

func TestSanitizeArgsReturnsNilForEmptySlice(t *testing.T) {
	if SanitizeArgs(nil, 10) != nil {
		t.Fatalf("expected nil for empty input")
	}
	if SanitizeArgs([]any{}, 10) != nil {
		t.Fatalf("expected nil for empty slice")
	}
}

func TestTrackDBOperationRecordsSuccess(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLogger()
	settings := Settings{
		slowQueryThreshold: time.Second,
		maxQueryLength:     50,
		logQueryParameters: false,
	}

	start := time.Now().Add(-25 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, []any{"param"}, start, 0, nil)

	if logger.GetDBCounter(ctx) != 1 {
		t.Fatalf("expected db counter to increment")
	}
	elapsed := logger.GetDBElapsed(ctx)
	if elapsed <= 0 {
		t.Fatalf("expected elapsed time to be recorded")
	}

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf("expected a single log event, got %d", len(events))
	}
	event := events[0]
	if event.Level != levelDebug {
		t.Fatalf("expected debug level, got %s", event.Level)
	}
	if event.Msg != msgDBOperationExecuted {
		t.Fatalf("unexpected log message: %q", event.Msg)
	}
	if event.Fields["query"] != selectOne {
		t.Fatalf("expected query field to be stored")
	}
	if _, exists := event.Fields["args"]; exists {
		t.Fatalf("did not expect args when LogQueryParameters is false")
	}
}

// TestTrackDBOperationSlowQueryBoundary pins both arms of the slow-query selector
// (utils.go: `case settings.isSlow(elapsed)`) — a fast operation
// logs at DEBUG, a slow one at WARN — without letting the host clock decide.
//
// Why this cannot flake on a coarse-tick platform: TrackDBOperation takes `start`
// as a parameter and `time.Since(start)` is its only clock read, so the elapsed
// value the selector sees is `chosen offset + however long the call itself takes`.
// The monotonic clock never runs backwards, so a PAST start is a hard LOWER bound —
// the slow case (start 400ms in the past against a 200ms threshold) is above the
// threshold on every OS by construction. The fast case needs an UPPER bound instead,
// and any real time spent inside the call inflates it: a scheduler pause, a GC stop,
// a suspended VM or a coarse platform tick can each add far more than a few
// milliseconds. So the fast case takes a start in the FUTURE (an hour ahead), which
// makes elapsed NEGATIVE: no amount of real time spent in the call can push it past
// a positive threshold, on any platform, without a clock jump of an hour.
//
// This is exactly what the stub-driven tracker.Query test in querier_test.go could
// not do: there the elapsed time was whatever the machine measured for a stub call,
// which on Windows is 0, so a 1ns threshold selected DEBUG and the WARN assertion
// failed.
func TestTrackDBOperationSlowQueryBoundary(t *testing.T) {
	const threshold = 200 * time.Millisecond

	tests := []struct {
		name string
		// startOffset is added to time.Now() to build the start passed to
		// TrackDBOperation: negative puts the start in the past (positive
		// elapsed), positive puts it in the future (negative elapsed).
		startOffset  time.Duration
		slowDisabled bool
		wantLevel    string
		wantMsg      string
	}{
		{
			name:        "negative_elapsed_logs_debug",
			startOffset: time.Hour,
			wantLevel:   levelDebug,
			wantMsg:     msgDBOperationExecuted,
		},
		{
			name:        "well_over_threshold_logs_warn",
			startOffset: -400 * time.Millisecond,
			wantLevel:   levelWarn,
		},
		{
			name:         "well_over_threshold_logs_debug_when_disabled",
			startOffset:  -400 * time.Millisecond,
			slowDisabled: true,
			wantLevel:    levelDebug,
			wantMsg:      msgDBOperationExecuted,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := logger.WithRequestCounters(context.Background())
			recLogger := newRecordingLogger()
			settings := Settings{slowQueryThreshold: threshold, slowQueryDisabled: tt.slowDisabled, maxQueryLength: 50}
			tc := &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}

			start := time.Now().Add(tt.startOffset)
			TrackDBOperation(ctx, tc, selectOne, nil, start, 0, nil)

			events := recLogger.events()
			require.Lenf(t, events, 1, singleEventExpected, len(events))
			assert.Equal(t, tt.wantLevel, events[0].Level)
			if tt.wantMsg != "" {
				assert.Equal(t, tt.wantMsg, events[0].Msg)
			} else {
				assert.Contains(t, events[0].Msg, "Slow database operation detected")
			}
		})
	}
}

// TestTrackDBOperationSkipsFieldBuildWhenDebugDisabled verifies the success fast path:
// when the debug level is disabled (e.g. LOG_LEVEL=info on a healthy query), no log
// fields are built, yet the DB counter/elapsed metrics still fire — proving the level
// short-circuit never gates observability. Msg is still called on the disabled event so
// the severity-parity path runs (a no-op at debug level, but exercised identically to
// the WARN/ERROR branches, where escalation must be preserved).
func TestTrackDBOperationSkipsFieldBuildWhenDebugDisabled(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLoggerWithDisabled(levelDebug)
	settings := Settings{
		slowQueryThreshold: time.Second,
		maxQueryLength:     50,
		logQueryParameters: true,
	}

	start := time.Now().Add(-25 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, []any{"param"}, start, 0, nil)

	// Metrics/counters must still fire even though the debug log is disabled.
	if logger.GetDBCounter(ctx) != 1 {
		t.Fatalf("expected db counter to increment even when debug log is disabled")
	}
	if logger.GetDBElapsed(ctx) <= 0 {
		t.Fatalf("expected elapsed time to be recorded even when debug log is disabled")
	}

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelDebug {
		t.Fatalf("expected debug level event, got %s", event.Level)
	}
	// Short-circuit must prevent any field construction.
	if len(event.Fields) != 0 {
		t.Fatalf("expected no fields built when level disabled, got %v", event.Fields)
	}
	// Msg must still be called on the disabled event so the severity-parity path runs.
	if event.Msg != msgDBOperationExecuted {
		t.Fatalf("expected success message even when level disabled (Msg still called), got %q", event.Msg)
	}
}

// TestTrackDBOperationDisabledWarnStillEscalates verifies the disabled-WARN slow-query
// path: when the warn level is disabled, no log fields are built (the allocation win),
// but event.Msg is still called with the slow-query message — proving severity escalation
// is preserved (the adapter's Msg -> trackSeverity hook fires regardless of Enabled()).
func TestTrackDBOperationDisabledWarnStillEscalates(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLoggerWithDisabled(levelWarn)
	settings := Settings{
		slowQueryThreshold: 5 * time.Millisecond,
		maxQueryLength:     100,
		logQueryParameters: true,
	}

	start := time.Now().Add(-20 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, []any{"param"}, start, 0, nil)

	if logger.GetDBCounter(ctx) != 1 {
		t.Fatalf("expected db counter to increment even when warn log is disabled")
	}

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelWarn {
		t.Fatalf("expected warn level event, got %s", event.Level)
	}
	// Field construction must be short-circuited.
	if len(event.Fields) != 0 {
		t.Fatalf("expected no fields built when warn level disabled, got %v", event.Fields)
	}
	// Msg must still be called so the WARN escalates request severity.
	elapsed := logger.GetDBElapsed(ctx)
	if elapsed <= 0 {
		t.Fatalf("expected elapsed time to be recorded")
	}
	expectedMsg := fmt.Sprintf("Slow database operation detected (%s)", time.Duration(elapsed))
	if event.Msg != expectedMsg {
		t.Fatalf("expected slow-query message on disabled WARN, got %q", event.Msg)
	}
}

// TestTrackDBOperationDisabledErrorStillEscalates verifies the disabled-ERROR path:
// when the error level is disabled, no fields are built (including error_type, which is
// only built on the enabled path) and event.Err stays nil (redaction), but event.Msg is
// still called with the error message — proving severity escalation is preserved on a
// dropped ERROR line.
func TestTrackDBOperationDisabledErrorStillEscalates(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLoggerWithDisabled(levelError)
	settings := Settings{slowQueryThreshold: time.Second}

	failure := errors.New("boom")
	start := time.Now().Add(-10 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, nil, start, 0, failure)

	if logger.GetDBCounter(ctx) != 1 {
		t.Fatalf("expected db counter to increment even when error log is disabled")
	}

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelError {
		t.Fatalf("expected error level event, got %s", event.Level)
	}
	// error_type is only built on the ENABLED path (right before the vendor/duration/query
	// chain); the fields map itself must remain empty on a disabled event (allocation win).
	if len(event.Fields) != 0 {
		t.Fatalf("expected no fields built when error level disabled, got %v", event.Fields)
	}
	if event.Err != nil {
		t.Fatalf("expected the raw driver error to stay unattached (redacted), got %v", event.Err)
	}
	if event.Msg != msgDBOperationError {
		t.Fatalf("expected error message on disabled ERROR, got %q", event.Msg)
	}
	if strings.Contains(event.Msg, failure.Error()) {
		t.Fatalf("log message must not leak the raw driver error, got %q", event.Msg)
	}
}

// TestTrackDBOperationDisabledDeclaredExpectedErrorDoesNotEscalate is the
// counterpart of TestTrackDBOperationDisabledErrorStillEscalates: the same failure,
// declared expected on the context, is a DEBUG event and never reaches the
// severity hook, while the undeclared control still escalates.
func TestTrackDBOperationDisabledDeclaredExpectedErrorDoesNotEscalate(t *testing.T) {
	failure := errors.New("boom")
	expected := func(err error) bool { return errors.Is(err, failure) }
	ctx := WithExpectedError(logger.WithRequestCounters(context.Background()), expected)
	recLogger := newRecordingLoggerWithDisabled(levelError)
	settings := Settings{slowQueryThreshold: time.Second}

	start := time.Now().Add(-10 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, nil, start, 0, failure)

	events := recLogger.events()
	require.Len(t, events, 1)
	assert.Equal(t, levelDebug, events[0].Level)
	assert.Equal(t, msgDBOperationExpectedError, events[0].Msg)

	disabled := &Context{Logger: logger.New(testconsts.TestLoggerLevelDisabled, false), Vendor: "postgresql", Settings: settings}

	declaredCtx, declaredLevels := severityHookCtx(WithExpectedError(context.Background(), expected))
	TrackDBOperation(declaredCtx, disabled, selectOne, nil, start, 0, failure)
	assert.Empty(t, declaredLevels(), "a declared-expected error must not escalate request severity")

	controlCtx, controlLevels := severityHookCtx(context.Background())
	TrackDBOperation(controlCtx, disabled, selectOne, nil, start, 0, failure)
	assert.Equal(t, []zerolog.Level{zerolog.ErrorLevel}, controlLevels())
}

// TestTrackDBOperationDisabledDebugErrNoRows verifies the disabled-DEBUG sql.ErrNoRows
// path short-circuits field construction yet still records its benign message and
// increments the counter (trackSeverity is a no-op below WarnLevel).
func TestTrackDBOperationDisabledDebugErrNoRows(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLoggerWithDisabled(levelDebug)
	settings := Settings{slowQueryThreshold: time.Second}

	start := time.Now().Add(-10 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, nil, start, 0, sql.ErrNoRows)

	if logger.GetDBCounter(ctx) != 1 {
		t.Fatalf("expected db counter to increment even when debug log is disabled")
	}

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelDebug {
		t.Fatalf("expected debug level for sql.ErrNoRows, got %s", event.Level)
	}
	if len(event.Fields) != 0 {
		t.Fatalf("expected no fields built when debug level disabled, got %v", event.Fields)
	}
	if event.Msg != msgDBOperationNoRows {
		t.Fatalf("unexpected message on disabled ErrNoRows: %q", event.Msg)
	}
}

// TestTrackDBOperationDisabledDebugErrTxDone verifies the disabled-DEBUG sql.ErrTxDone
// path short-circuits field construction yet still records its benign message and
// increments the counter.
func TestTrackDBOperationDisabledDebugErrTxDone(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLoggerWithDisabled(levelDebug)
	settings := Settings{slowQueryThreshold: time.Second}

	start := time.Now().Add(-10 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, "ROLLBACK", nil, start, 0, sql.ErrTxDone)

	if logger.GetDBCounter(ctx) != 1 {
		t.Fatalf("expected db counter to increment even when debug log is disabled")
	}

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelDebug {
		t.Fatalf("expected debug level for sql.ErrTxDone, got %s", event.Level)
	}
	if len(event.Fields) != 0 {
		t.Fatalf("expected no fields built when debug level disabled, got %v", event.Fields)
	}
	if event.Msg != msgDBTxFinalized {
		t.Fatalf("unexpected message on disabled ErrTxDone: %q", event.Msg)
	}
}

func TestTrackDBOperationTruncatesQueryAndLogsArgs(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLogger()
	settings := Settings{
		slowQueryThreshold: time.Second,
		maxQueryLength:     5,
		logQueryParameters: true,
	}

	start := time.Now().Add(-10 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "oracle", Settings: settings}, "SELECT something", []any{"verylongparameter", []byte{0x1, 0x2}}, start, 0, nil)

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Fields["query"].(string) != "SE..." {
		t.Fatalf("expected truncated query, got %v", event.Fields["query"])
	}
	argsField, ok := event.Fields["args"].([]any)
	if !ok {
		t.Fatalf("expected args field to be []any, got %T", event.Fields["args"])
	}
	if argsField[0] != "ve..." {
		t.Fatalf("expected sanitized string argument, got %v", argsField[0])
	}
	if argsField[1] != "<bytes len=2>" {
		t.Fatalf("expected sanitized byte argument, got %v", argsField[1])
	}
}

func TestTrackDBOperationLogsSlowQuery(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLogger()
	settings := Settings{
		slowQueryThreshold: 5 * time.Millisecond,
		maxQueryLength:     100,
	}

	start := time.Now().Add(-20 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, nil, start, 0, nil)

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelWarn {
		t.Fatalf("expected warn level for slow query, got %s", event.Level)
	}
	if !strings.HasPrefix(event.Msg, "Slow database operation detected (") {
		t.Fatalf("expected slow query warning message, got %q", event.Msg)
	}
}

func TestTrackDBOperationHandlesSqlErrNoRows(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLogger()
	settings := Settings{slowQueryThreshold: time.Second}

	start := time.Now().Add(-10 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, nil, start, 0, sql.ErrNoRows)

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelDebug {
		t.Fatalf("expected debug level for sql.ErrNoRows, got %s", event.Level)
	}
	if event.Msg != msgDBOperationNoRows {
		t.Fatalf("unexpected message: %q", event.Msg)
	}
}

func TestTrackDBOperationHandlesSqlErrTxDone(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLogger()
	settings := Settings{slowQueryThreshold: time.Second}

	start := time.Now().Add(-10 * time.Millisecond)
	// A deferred Rollback after a successful Commit returns sql.ErrTxDone; it must
	// be treated as benign (debug), not logged at error level.
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, "ROLLBACK", nil, start, 0, sql.ErrTxDone)

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelDebug {
		t.Fatalf("expected debug level for sql.ErrTxDone, got %s", event.Level)
	}
	if event.Msg != msgDBTxFinalized {
		t.Fatalf("unexpected message: %q", event.Msg)
	}
}

func TestTrackDBOperationLogsErrors(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLogger()
	settings := Settings{slowQueryThreshold: time.Second}

	failure := errors.New("boom")
	start := time.Now().Add(-10 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, nil, start, 0, failure)

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelError {
		t.Fatalf("expected error level, got %s", event.Level)
	}
	if event.Err != nil {
		t.Fatalf("expected the raw driver error to stay unattached (redacted), got %v", event.Err)
	}
	if event.Fields["error_type"] != dbErrorClass(failure) {
		t.Fatalf("expected error_type field to hold the driver error's Go type, got %v", event.Fields["error_type"])
	}
	assertNoFieldsLeak(t, event.Fields, failure.Error())
	if event.Msg != msgDBOperationError {
		t.Fatalf("unexpected message: %q", event.Msg)
	}
}

// assertNoFieldsLeak fails if any field value stringifies to something containing one of
// needles — used to prove the raw driver error / embedded row data never reaches a log field.
func assertNoFieldsLeak(t *testing.T, fields map[string]any, needles ...string) {
	t.Helper()
	for key, value := range fields {
		str := fmt.Sprintf("%v", value)
		for _, needle := range needles {
			assert.NotContainsf(t, str, needle, "field %s leaked %q: %q", key, needle, str)
		}
	}
}

// TestTrackDBOperationRedactsDriverErrorMessage guards against raw driver errors
// (which can embed offending row data, e.g. a PAN in a unique-constraint
// violation) leaking to log backends unfiltered via the ERROR branch's event.Err.
func TestTrackDBOperationRedactsDriverErrorMessage(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLogger()
	settings := Settings{slowQueryThreshold: time.Second}

	sensitiveValue := "4111" + strings.Repeat("1", 12) // built at runtime so no PAN-like literal sits in test source
	rawMessage := "duplicate key value violates unique constraint: Key (pan)=(" + sensitiveValue + ") already exists"
	driverErr := errors.New(rawMessage)

	start := time.Now().Add(-10 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings}, selectOne, nil, start, 0, driverErr)

	events := recLogger.events()
	if len(events) != 1 {
		t.Fatalf(singleEventExpected, len(events))
	}
	event := events[0]
	if event.Level != levelError {
		t.Fatalf("expected error level, got %s", event.Level)
	}
	if event.Msg != msgDBOperationError {
		t.Fatalf("unexpected message: %q", event.Msg)
	}

	assert.NotContains(t, event.Msg, sensitiveValue, "log message must not leak the sensitive value")
	assert.NotContains(t, event.Msg, rawMessage, "log message must not leak the raw driver error")

	assertNoFieldsLeak(t, event.Fields, sensitiveValue, rawMessage)
	require.NoError(t, event.Err, "the raw driver error must not be attached via .Err()")

	assert.Equal(t, dbErrorClass(driverErr), event.Fields["error_type"], "error_type must hold the error's Go type")
}

func TestTrackDBOperationNoLoggerOrContext(t *testing.T) {
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("expected no panic when logger is nil: %v", r)
		}
	}()
	TrackDBOperation(context.Background(), nil, "SELECT", nil, time.Now(), 0, nil)
	TrackDBOperation(context.Background(), &Context{}, "SELECT", nil, time.Now(), 0, nil)
}

// TestExtractRowsAffected tests the extractRowsAffected helper function.
func TestExtractRowsAffected(t *testing.T) {
	tests := []struct {
		name     string
		result   sql.Result
		err      error
		expected int64
	}{
		{
			name:     "nil_result",
			result:   nil,
			err:      nil,
			expected: 0,
		},
		{
			name:     "error_present",
			result:   &mockResult{rows: 5},
			err:      errors.New("database error"),
			expected: 0,
		},
		{
			name:     "successful_operation",
			result:   &mockResult{rows: 10},
			err:      nil,
			expected: 10,
		},
		{
			name:     "zero_rows_affected",
			result:   &mockResult{rows: 0},
			err:      nil,
			expected: 0,
		},
		{
			name:     "rows_affected_error",
			result:   &mockResult{rows: 5, rowsErr: errors.New("rows affected failed")},
			err:      nil,
			expected: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractRowsAffected(tt.result, tt.err)
			assert.Equal(t, tt.expected, result, "extractRowsAffected should return expected value")
		})
	}
}

// mockResult is a mock implementation of sql.Result for testing.
type mockResult struct {
	rows    int64
	lastID  int64
	rowsErr error
}

func (m *mockResult) LastInsertId() (int64, error) {
	return m.lastID, nil
}

func (m *mockResult) RowsAffected() (int64, error) {
	if m.rowsErr != nil {
		return 0, m.rowsErr
	}
	return m.rows, nil
}

// TestBuildPostgreSQLNamespace tests the PostgreSQL namespace builder.
func TestBuildPostgreSQLNamespace(t *testing.T) {
	tests := []struct {
		name     string
		database string
		schema   string
		expected string
	}{
		{
			name:     "withDatabaseAndSchema",
			database: "mydb",
			schema:   "public",
			expected: "mydb.public",
		},
		{
			name:     "withCustomSchema",
			database: "mydb",
			schema:   "analytics",
			expected: "mydb.analytics",
		},
		{
			name:     "emptyDatabase",
			database: "",
			schema:   "public",
			expected: "",
		},
		{
			name:     "emptySchema",
			database: "mydb",
			schema:   "",
			expected: "",
		},
		{
			name:     "bothEmpty",
			database: "",
			schema:   "",
			expected: "",
		},
		{
			name:     "complexNames",
			database: "my_app_db",
			schema:   "user_data",
			expected: "my_app_db.user_data",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := BuildPostgreSQLNamespace(tt.database, tt.schema)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// TestBuildOracleNamespace tests the Oracle namespace builder with priority logic.
func TestBuildOracleNamespace(t *testing.T) {
	tests := []struct {
		name        string
		serviceName string
		sid         string
		database    string
		expected    string
	}{
		{
			name:        "serviceNameOnly",
			serviceName: "PRODDB",
			sid:         "",
			database:    "",
			expected:    "PRODDB||",
		},
		{
			name:        "sidOnly",
			serviceName: "",
			sid:         "ORCL",
			database:    "",
			expected:    "|ORCL|",
		},
		{
			name:        "databaseOnly",
			serviceName: "",
			sid:         "",
			database:    "appdb",
			expected:    "||appdb",
		},
		{
			name:        "serviceNameTakesPrecedence",
			serviceName: "PRODDB",
			sid:         "ORCL",
			database:    "appdb",
			expected:    "PRODDB|ORCL|appdb",
		},
		{
			name:        "sidTakesPrecedenceOverDatabase",
			serviceName: "",
			sid:         "ORCL",
			database:    "appdb",
			expected:    "|ORCL|appdb",
		},
		{
			name:        "allEmpty",
			serviceName: "",
			sid:         "",
			database:    "",
			expected:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := BuildOracleNamespace(tt.serviceName, tt.sid, tt.database)
			assert.Equal(t, tt.expected, result)
		})
	}
}

// setupDBSpanTestTraceProvider installs an in-memory trace provider as the
// global tracer provider for the duration of the test. createDBSpan looks up
// its tracer fresh on every call (no package-level cache), so no tracer reset
// is needed between tests.
func setupDBSpanTestTraceProvider(t *testing.T) *obtest.TestTraceProvider {
	t.Helper()
	tp := obtest.NewTestTraceProvider()
	original := otel.GetTracerProvider()
	otel.SetTracerProvider(tp.TracerProvider)
	t.Cleanup(func() { otel.SetTracerProvider(original) })
	return tp
}

// TestCreateDBSpanRedactsDriverErrorMessage guards against raw driver errors
// (which can embed offending row data, e.g. a PAN in a unique-constraint
// violation) leaking to OTel backends unfiltered.
func TestCreateDBSpanRedactsDriverErrorMessage(t *testing.T) {
	tp := setupDBSpanTestTraceProvider(t)

	sensitiveValue := "4111" + strings.Repeat("1", 12) // built at runtime so no PAN-like literal sits in test source
	rawMessage := "duplicate key value violates unique constraint: Key (pan)=(" + sensitiveValue + ") already exists"
	driverErr := errors.New(rawMessage)

	createDBSpan(context.Background(), &Context{Vendor: "postgresql"}, selectOne, time.Now(), driverErr)

	got := obtest.NewSpanCollector(t, tp.Exporter).AssertCount(1).First()
	obtest.AssertSpanStatus(t, &got, codes.Error)

	assert.NotContains(t, got.Status.Description, sensitiveValue, "status description must not leak the raw driver error")
	assert.NotContains(t, got.Status.Description, rawMessage, "status description must not leak the raw driver error")

	if len(got.Events) != 1 {
		t.Fatalf("expected exactly one span event, got %d", len(got.Events))
	}
	event := got.Events[0]
	if event.Name != "exception" {
		t.Fatalf("expected an %q event, got %q", "exception", event.Name)
	}
	for _, attr := range event.Attributes {
		value := attr.Value.AsString()
		if strings.Contains(value, sensitiveValue) {
			t.Fatalf("exception event attribute %s leaked the sensitive value: %q", attr.Key, value)
		}
		if strings.Contains(value, rawMessage) {
			t.Fatalf("exception event attribute %s leaked the raw driver error: %q", attr.Key, value)
		}
	}
}

// TestCreateDBSpanIgnoresErrNoRowsAndTxDone verifies sql.ErrNoRows and
// sql.ErrTxDone remain benign: the span must not be marked errored.
func TestCreateDBSpanIgnoresErrNoRowsAndTxDone(t *testing.T) {
	tp := setupDBSpanTestTraceProvider(t)

	createDBSpan(context.Background(), &Context{Vendor: "postgresql"}, selectOne, time.Now(), sql.ErrNoRows)
	createDBSpan(context.Background(), &Context{Vendor: "postgresql"}, "ROLLBACK", time.Now(), sql.ErrTxDone)

	spans := obtest.NewSpanCollector(t, tp.Exporter).AssertCount(2)
	for i := range 2 {
		got := spans.Get(i)
		obtest.AssertSpanStatus(t, &got, codes.Unset)
		if len(got.Events) != 0 {
			t.Fatalf("expected no exception event for benign error, got %d", len(got.Events))
		}
	}
}

// BenchmarkExtractDBOperation measures extractDBOperation's per-call
// allocations. Baseline (pre-fold, whole-query strings.ToUpper) recorded in
// the plan 118 PR body; re-run after the hasPrefixFold/equalFoldASCII rewrite
// to confirm allocs/op decreased.
func BenchmarkExtractDBOperation(b *testing.B) {
	const q = "SELECT u.id, u.name, u.email FROM users u JOIN orders o ON u.id = o.user_id WHERE u.tenant_id = $1 AND o.created_at > $2 ORDER BY o.created_at DESC LIMIT 50"
	b.ReportAllocs()
	for b.Loop() {
		extractDBOperation(q)
	}
}

// TestHasPrefixFoldMatchesUpperPrefixOnASCII is a differential test against the
// removed strings.ToUpper(s) + strings.HasPrefix path, over an ASCII corpus.
func TestHasPrefixFoldMatchesUpperPrefixOnASCII(t *testing.T) {
	keywords := []string{"SELECT", "INSERT", "UPDATE", "DELETE", "PREPARE:"}
	queries := []string{
		"", "S", "SEL", "SELECT", "select", "SeLeCt", "SELECTED x",
		"SELECT * FROM users", "select * from products",
		"INSERT INTO users (name) VALUES ($1)", "insert into products (name) values ('x')",
		"UPDATE users SET name = $1", "update products set price = 1",
		"DELETE FROM users WHERE id = $1", "delete from products where x = true",
		"PREPARE:", "PREPARE: SELECT 1", "prepare: select 1",
		"BEGIN", "COMMIT", "CREATE_MIGRATION_TABLE", "   select 1",
	}
	for _, q := range queries {
		for _, kw := range keywords {
			want := strings.HasPrefix(strings.ToUpper(q), kw)
			assert.Equal(t, want, hasPrefixFold(q, kw), "query=%q keyword=%q", q, kw)
		}
	}
}

// TestHasPrefixFoldNarrowsOnNonASCII pins the documented ASCII-only narrowing
// (see hasPrefixFold's doc comment) so it is not "fixed" later: a query whose
// leading bytes are not all ASCII cannot match, unlike the removed
// strings.ToUpper Unicode-folding path.
func TestHasPrefixFoldNarrowsOnNonASCII(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{name: "long_s_select", query: "ſelect * from users"},
		{name: "dotless_i_insert", query: "ınsert into users values (1)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.False(t, hasPrefixFold(tt.query, "SELECT"))
			assert.False(t, hasPrefixFold(tt.query, "INSERT"))
		})
	}
}

// TestHasPrefixFoldRejectsExactBoundaryByte pins the >= 0x80 boundary (as opposed
// to > 0x80) introduced by the byte-wise ASCII fold: a byte of exactly 0x80 — the
// first non-ASCII value — must reject the match on its own, whether it leads the
// query or sits mid-prefix, not just byte values above it. equalFoldASCII is
// exercised too since it delegates to hasPrefixFold and both fixtures happen to
// match the compared keyword's length.
func TestHasPrefixFoldRejectsExactBoundaryByte(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{name: "boundary_byte_leading", query: "\x80ELECT"},
		{name: "boundary_byte_mid_prefix", query: "S\x80LECT"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.False(t, hasPrefixFold(tt.query, "SELECT"))
			assert.False(t, equalFoldASCII(tt.query, "SELECT"))
		})
	}
}

// TestHasPrefixFoldRejectsIdenticalNonASCIIByte guards the reject itself, not
// just its downstream effect: when s and prefix carry the SAME raw byte >= 0x80,
// no ASCII fold ever touches it, so without the explicit check the two bytes
// would compare equal and wrongly report a match. The fixtures above (query
// non-ASCII, prefix plain ASCII) can't expose this — the trailing byte-mismatch
// check already returns false whenever exactly one side is non-ASCII, masking a
// weakened check; only an identical non-ASCII byte on both sides isolates it.
func TestHasPrefixFoldRejectsIdenticalNonASCIIByte(t *testing.T) {
	assert.False(t, hasPrefixFold("\x80", "\x80"))
	assert.False(t, equalFoldASCII("\x80", "\x80"))
}

// TestHasPrefixFoldFoldsAtZBoundary pins 'Z' as the fold range's upper edge (not
// narrower): both sides carry 'Z', in same- and mixed-case pairings, so a version
// that stopped folding just that endpoint left it unfolded and mismatched
// against the other side's lowercase.
func TestHasPrefixFoldFoldsAtZBoundary(t *testing.T) {
	assert.True(t, hasPrefixFold("Z", "Z"))
	assert.True(t, hasPrefixFold("Z", "z"))
	assert.True(t, hasPrefixFold("z", "Z"))
}

// TestEqualFoldASCII covers the whole-string fold, including length mismatch
// in both directions.
func TestEqualFoldASCII(t *testing.T) {
	tests := []struct {
		name string
		s    string
		want bool
	}{
		{name: "exact_match", s: "BEGIN", want: true},
		{name: "lowercase_match", s: "begin", want: true},
		{name: "mixed_case_match", s: "BeGiN", want: true},
		{name: "longer_no_match", s: "BEGINX", want: false},
		{name: "shorter_no_match", s: "BEGI", want: false},
		{name: "different_no_match", s: "COMMIT", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, equalFoldASCII(tt.s, "BEGIN"))
		})
	}
}

// credentialDDL is a password-bearing statement whose literal must never reach a
// log field or a span attribute.
const (
	credentialDDL      = `ALTER ROLE "svc" PASSWORD 'hunter2'`
	credentialLiteral  = "hunter2"
	credentialRedacted = `PASSWORD '[REDACTED]'`
	// credentialDDLRedacted is credentialDDL's scrubbed form, short enough to
	// survive a MaxQueryLength that the unscrubbed statement overruns.
	credentialDDLRedacted = `ALTER ROLE "svc" PASSWORD '[REDACTED]'`
)

// TestTrackDBOperationRedactsCredentialLiteral pins that a password-bearing DDL
// reaches the query log field scrubbed, at every level. The SensitiveDataFilter
// masks by field name and cannot see into statement text, so the scrub is the
// only defense on this path.
func TestTrackDBOperationRedactsCredentialLiteral(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		wantLevel string
	}{
		{name: "driver_error_logs_at_error", err: errors.New("permission denied"), wantLevel: levelError},
		{name: "success_logs_at_debug", err: nil, wantLevel: levelDebug},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := logger.WithRequestCounters(context.Background())
			recLogger := newRecordingLogger()
			settings := Settings{slowQueryThreshold: time.Second, maxQueryLength: DefaultMaxQueryLength}

			start := time.Now().Add(-10 * time.Millisecond)
			TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings},
				credentialDDL, nil, start, 0, tt.err)

			events := recLogger.events()
			require.Lenf(t, events, 1, singleEventExpected, len(events))
			assert.Equal(t, tt.wantLevel, events[0].Level)
			query, ok := events[0].Fields[logFieldQuery].(string)
			require.Truef(t, ok, "expected a string query field, got %v", events[0].Fields[logFieldQuery])
			assert.Contains(t, query, credentialRedacted)
			assert.NotContains(t, query, credentialLiteral)
		})
	}
}

// TestTrackDBOperationRedactsBeforeTruncation pins the scrub-before-truncate
// ordering. The statement carries a long literal that overruns MaxQueryLength:
// truncating first emits the literal's opening bytes, while scrubbing first
// drops it and brings the statement back under the limit.
func TestTrackDBOperationRedactsBeforeTruncation(t *testing.T) {
	ctx := logger.WithRequestCounters(context.Background())
	recLogger := newRecordingLogger()
	settings := Settings{slowQueryThreshold: time.Second, maxQueryLength: 40}

	stmt := `ALTER ROLE "svc" PASSWORD '` + credentialLiteral + strings.Repeat("x", 100) + `'`
	start := time.Now().Add(-10 * time.Millisecond)
	TrackDBOperation(ctx, &Context{Logger: recLogger, Vendor: "postgresql", Settings: settings},
		stmt, nil, start, 0, errors.New("permission denied"))

	events := recLogger.events()
	require.Lenf(t, events, 1, singleEventExpected, len(events))
	query, ok := events[0].Fields[logFieldQuery].(string)
	require.Truef(t, ok, "expected a string query field, got %v", events[0].Fields[logFieldQuery])
	assert.Equal(t, credentialDDLRedacted, query)
	assert.NotContains(t, query, credentialLiteral)
}
