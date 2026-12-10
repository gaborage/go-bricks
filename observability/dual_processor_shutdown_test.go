package observability

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/stdout/stdoutlog"
	"go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.opentelemetry.io/otel/sdk/log/logtest"
)

// unflushedDualModeProcessor builds the production dual-mode processor over exp with an
// hour-long export interval, so records reach exp only through Shutdown.
func unflushedDualModeProcessor(exp sdklog.Exporter) sdklog.Processor {
	p := batchProcessorTestProvider()
	p.config.Logs.Batch.Timeout = time.Hour
	return p.createDualModeProcessor(exp)
}

// emitBothRoutes emits one action-routed and one trace-routed record. The trace record is
// WARN so the default 0.0 sampling rate keeps it.
func emitBothRoutes(t *testing.T, processor sdklog.Processor) {
	t.Helper()

	action := logtest.RecordFactory{
		Severity:   log.SeverityInfo,
		Body:       attribute.StringValue("action-tail"),
		Attributes: []attribute.KeyValue{attribute.String(logTypeKey, logTypeAction)},
	}.NewRecord()
	trace := logtest.RecordFactory{
		Severity: log.SeverityWarn,
		Body:     attribute.StringValue("trace-tail"),
	}.NewRecord()

	require.NoError(t, processor.OnEmit(context.Background(), &action))
	require.NoError(t, processor.OnEmit(context.Background(), &trace))
}

func TestDualModeShutdownExportsBothRoutesWithoutAPrecedingFlush(t *testing.T) {
	var out bytes.Buffer
	exp, err := stdoutlog.New(stdoutlog.WithWriter(&out))
	require.NoError(t, err)
	processor := unflushedDualModeProcessor(exp)
	emitBothRoutes(t, processor)

	err = processor.Shutdown(context.Background())

	require.NoError(t, err)
	assert.Contains(t, out.String(), "action-tail")
	assert.Contains(t, out.String(), "trace-tail")
}

// lifecycleLogExporter counts exported records and Shutdown calls.
type lifecycleLogExporter struct {
	exportCounter
	shutdowns int
	// exportedAtShutdown is the record count exported before the first Shutdown.
	exportedAtShutdown int
}

func newLifecycleLogExporter() *lifecycleLogExporter {
	return &lifecycleLogExporter{exportCounter: newExportCounter()}
}

func (e *lifecycleLogExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.add(len(records))
	return nil
}

func (e *lifecycleLogExporter) Shutdown(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.shutdowns == 0 {
		e.exportedAtShutdown = e.count
	}
	e.shutdowns++
	return nil
}

func (*lifecycleLogExporter) ForceFlush(context.Context) error { return nil }

// Shutdowns returns the Shutdown call count and the records exported before the first one.
func (e *lifecycleLogExporter) Shutdowns() (calls, exportedBefore int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.shutdowns, e.exportedAtShutdown
}

func TestDualModeShutdownShutsTheSharedExporterDownOnceAfterBothDrains(t *testing.T) {
	exp := newLifecycleLogExporter()
	processor := unflushedDualModeProcessor(exp)
	emitBothRoutes(t, processor)

	require.NoError(t, processor.Shutdown(context.Background()))
	require.NoError(t, processor.Shutdown(context.Background()), "a second Shutdown is harmless")

	calls, exportedBefore := exp.Shutdowns()
	assert.Equal(t, 1, calls)
	assert.Equal(t, 2, exportedBefore, "both routes drain before the shared exporter stops")
}

func TestDualModeFirstRouteShutdownLeavesTheSharedExporterRunning(t *testing.T) {
	exp := newLifecycleLogExporter()
	processor, ok := unflushedDualModeProcessor(exp).(*DualModeLogProcessor)
	require.True(t, ok)
	emitBothRoutes(t, processor)

	require.NoError(t, processor.actionProcessor.Shutdown(context.Background()))
	calls, _ := exp.Shutdowns()
	assert.Zero(t, calls, "the first holder's shutdown leaves the exporter running")

	require.NoError(t, processor.traceProcessor.Shutdown(context.Background()))
	calls, exportedBefore := exp.Shutdowns()
	assert.Equal(t, 1, calls)
	assert.Equal(t, 2, exportedBefore)
}

func TestCreateBatchProcessorShutdownStillShutsItsExporterDown(t *testing.T) {
	exp := newLifecycleLogExporter()
	processor := batchProcessorTestProvider().createBatchProcessor(exp, logTypeTrace)

	require.NoError(t, processor.Shutdown(context.Background()))

	calls, _ := exp.Shutdowns()
	assert.Equal(t, 1, calls)
}
