package action

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
)

type otherKey struct{}

func spanContext(t *testing.T, spanHex string, remote bool) trace.SpanContext {
	t.Helper()
	traceID, err := trace.TraceIDFromHex("0af7651916cd43dd8448eb211c80319c")
	require.NoError(t, err)
	spanID, err := trace.SpanIDFromHex(spanHex)
	require.NoError(t, err)
	return trace.NewSpanContext(trace.SpanContextConfig{TraceID: traceID, SpanID: spanID, Remote: remote})
}

func TestStartTakesTheIDOfTheUnitsSpan(t *testing.T) {
	sc := spanContext(t, "b7ad6b7169203331", false)

	ctx := Start(trace.ContextWithSpanContext(context.Background(), sc))

	assert.Equal(t, sc.SpanID(), From(ctx).ID())
}

// A remote parent is the caller's span, not this unit's: taking its id would give
// every consumer of one message the publisher's span id.
func TestStartDrawsAFreshIDUnderARemoteOrMissingSpan(t *testing.T) {
	remote := spanContext(t, "b7ad6b7169203331", true)
	parents := map[string]context.Context{
		"remote_span": trace.ContextWithRemoteSpanContext(context.Background(), remote),
		"no_span":     context.Background(),
	}
	for name, parent := range parents {
		t.Run(name, func(t *testing.T) {
			first, second := From(Start(parent)).ID(), From(Start(parent)).ID()

			assert.True(t, first.IsValid())
			assert.NotEqual(t, first, second)
			assert.NotEqual(t, remote.SpanID(), first)
		})
	}
}

func TestIDIsDrawnOnceAndKept(t *testing.T) {
	unit := From(Start(context.Background()))

	first := unit.ID()

	assert.True(t, first.IsValid())
	assert.Equal(t, first, unit.ID())
	assert.Equal(t, first, unit.ID())
}

// A handler may hand its context to goroutines: whichever asks first draws the id,
// and every goroutine gets that one. A start gate lines the callers up on fresh
// units, so a lost race shows on most runs, not a few.
func TestHasIDSeesTheIDWithoutDrawingIt(t *testing.T) {
	spanned := From(Start(trace.ContextWithSpanContext(context.Background(), spanContext(t, "b7ad6b7169203331", false))))
	fresh := From(Start(context.Background()))

	assert.True(t, spanned.HasID(), "a unit holds its span's id from Start")
	assert.False(t, fresh.HasID(), "a unit with no span holds no id before ID")
	assert.False(t, fresh.HasID(), "HasID drew the id")
	fresh.ID()
	assert.True(t, fresh.HasID())
	assert.False(t, (*Action)(nil).HasID())
}

func TestIDAgreesAcrossConcurrentCallers(t *testing.T) {
	for range 50 {
		unit := From(Start(context.Background()))
		ids := make([]trace.SpanID, 8)
		gate := make(chan struct{})

		var wg sync.WaitGroup
		for i := range ids {
			wg.Go(func() {
				<-gate
				ids[i] = unit.ID()
			})
		}
		close(gate)
		wg.Wait()

		require.True(t, ids[0].IsValid())
		for _, id := range ids {
			require.Equal(t, ids[0], id)
		}
	}
}

func TestStartReplacesTheParentsUnit(t *testing.T) {
	parent := Start(context.Background())
	From(parent).DBCount.Add(1)

	child := Start(parent)
	From(child).DBCount.Add(5)

	assert.NotSame(t, From(parent), From(child))
	assert.NotEqual(t, From(parent).ID(), From(child).ID())
	assert.Equal(t, int64(1), From(parent).DBCount.Load(), "the child's work leaked into the parent")
	assert.Equal(t, int64(5), From(child).DBCount.Load())
}

func TestUnitContextPassesOtherKeysToItsParent(t *testing.T) {
	ctx := Start(context.WithValue(context.Background(), otherKey{}, "kept"))

	assert.Equal(t, "kept", ctx.Value(otherKey{}))
	assert.Nil(t, ctx.Value("absent"))
}

func TestUnitContextKeepsItsParentsCancellation(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	child, stop := context.WithCancel(Start(parent))
	defer stop()

	cancel()

	<-child.Done()
	assert.ErrorIs(t, child.Err(), context.Canceled)
}

func TestSeedCountersSeedsOnceAndCarriesNoID(t *testing.T) {
	seeded := SeedCounters(context.Background())
	require.NotNil(t, From(seeded))
	From(seeded).AMQPCount.Add(2)

	assert.Same(t, seeded, SeedCounters(seeded), "a second seed must not reset the counters")
	assert.Equal(t, int64(2), From(seeded).AMQPCount.Load())
	assert.False(t, From(seeded).ID().IsValid(), "a counters-only unit has no id")

	started := Start(context.Background())
	assert.Same(t, started, SeedCounters(started), "a started unit already counts")
}

func TestNilAndEmptyContextsCarryNoUnit(t *testing.T) {
	var nilCtx context.Context // nil-safety is the contract under test
	assert.Nil(t, SeedCounters(nilCtx))
	assert.Nil(t, From(nilCtx))
	assert.Nil(t, From(context.Background()))
	assert.False(t, From(context.Background()).ID().IsValid())
}
