package observability

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// serialExportProbe is an exporter that holds every non-empty Export for latency, honoring the
// export deadline the batch processor sets, and counts each Export that starts while another is
// still running. The SDK forbids that overlap: an exporter may assume Export is never concurrent.
type serialExportProbe struct {
	latency  time.Duration
	inFlight atomic.Int32
	overlaps atomic.Int32

	mu      sync.Mutex
	bodies  []string
	expired int
}

func (e *serialExportProbe) Export(ctx context.Context, records []sdklog.Record) error {
	if e.inFlight.Add(1) > 1 {
		e.overlaps.Add(1)
	}
	defer e.inFlight.Add(-1)
	if len(records) == 0 {
		return nil
	}

	select {
	case <-time.After(e.latency):
	case <-ctx.Done():
		e.mu.Lock()
		e.expired++
		e.mu.Unlock()
		return ctx.Err()
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range records {
		e.bodies = append(e.bodies, records[i].Body().AsString())
	}
	return nil
}

func (*serialExportProbe) Shutdown(context.Context) error   { return nil }
func (*serialExportProbe) ForceFlush(context.Context) error { return nil }

// Exported returns the bodies of the records exported so far and the exports whose deadline
// ended first, which the batch processor drops without a retry.
func (e *serialExportProbe) Exported() (bodies []string, expired int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.bodies...), e.expired
}

// dualModeOverProbe builds the production dual-mode processor over exp with the given export
// interval and export timeout.
func dualModeOverProbe(exp sdklog.Exporter, interval, exportTimeout time.Duration) sdklog.Processor {
	p := batchProcessorTestProvider()
	p.config.Logs.Batch.Timeout = interval
	p.config.Logs.Export.Timeout = exportTimeout
	return p.createDualModeProcessor(exp)
}

// TestDualModeExportsNeverOverlapOnTheSharedExporter keeps both routes holding records across
// several export ticks while each Export is held open, so two workers over one exporter would
// enter Export together on the first tick that finds both routes non-empty.
func TestDualModeExportsNeverOverlapOnTheSharedExporter(t *testing.T) {
	t.Parallel()
	exp := &serialExportProbe{latency: 50 * time.Millisecond}
	processor := dualModeOverProbe(exp, 10*time.Millisecond, 10*time.Second)

	const rounds = 5
	for range rounds {
		emitBothRoutes(t, processor)
		time.Sleep(20 * time.Millisecond)
	}

	require.Eventually(t, func() bool {
		bodies, _ := exp.Exported()
		return len(bodies) == 2*rounds
	}, 5*time.Second, 10*time.Millisecond, "every record of both routes must be exported")
	require.NoError(t, processor.Shutdown(context.Background()))

	assert.Zero(t, exp.overlaps.Load(), "two Export calls overlapped on the exporter both routes share")
	bodies, _ := exp.Exported()
	assert.Contains(t, bodies, "action-tail")
	assert.Contains(t, bodies, "trace-tail")
}

// slowCollector is an exporter latency above half the export timeout. Serializing two routes'
// exports behind one lock while each carries its own deadline would make the second wait out
// the first and expire; one export per tick carrying both routes stays inside the deadline.
const (
	slowCollectorExportTimeout = time.Second
	slowCollectorLatency       = 600 * time.Millisecond
)

func TestDualModeSlowCollectorKeepsBothRoutesInSteadyState(t *testing.T) {
	t.Parallel()
	exp := &serialExportProbe{latency: slowCollectorLatency}
	processor := dualModeOverProbe(exp, 20*time.Millisecond, slowCollectorExportTimeout)
	t.Cleanup(func() {
		require.NoError(t, processor.Shutdown(context.Background()))
	})

	emitBothRoutes(t, processor)

	require.Eventually(t, func() bool {
		bodies, _ := exp.Exported()
		return len(bodies) == 2
	}, 5*time.Second, 20*time.Millisecond, "both routes' records must be exported")
	bodies, expired := exp.Exported()
	assert.ElementsMatch(t, []string{"action-tail", "trace-tail"}, bodies)
	assert.Zero(t, expired, "no export may outlive its deadline")
}

func TestDualModeSlowCollectorShutdownKeepsBothRoutesTails(t *testing.T) {
	t.Parallel()
	exp := &serialExportProbe{latency: slowCollectorLatency}
	processor := dualModeOverProbe(exp, time.Hour, slowCollectorExportTimeout)
	emitBothRoutes(t, processor)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, processor.Shutdown(ctx))

	bodies, expired := exp.Exported()
	assert.ElementsMatch(t, []string{"action-tail", "trace-tail"}, bodies, "both routes' tails must survive the shutdown drain")
	assert.Zero(t, expired, "no drain export may outlive its deadline")
}
