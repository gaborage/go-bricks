package tracking

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/gaborage/go-bricks/internal/otelbind/bindtest"
	"github.com/gaborage/go-bricks/multitenant"
	obtest "github.com/gaborage/go-bricks/observability/testing"
)

const (
	attributeMismatchErrMsg = "attribute %s value mismatch"
)

func setupTestMeterProvider(t *testing.T) *sdkmetric.ManualReader {
	t.Helper()

	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	prev := otel.GetMeterProvider()
	otel.SetMeterProvider(provider)

	t.Cleanup(func() {
		// Reinstate the previous provider, and do NOT shut this one down.
		//
		// otel's global provider delegates, and it binds its delegate exactly once
		// per process (internal/global/state.go, delegateMeterOnce sync.Once). The
		// first SetMeterProvider in the binary therefore points that delegator at
		// `provider` PERMANENTLY. Restoring `prev` restores the delegator, not its
		// delegate — so shutting `provider` down leaves every later otel.Meter call
		// routed through a corpse, handing out instruments that record nothing and
		// report no error. Restoring identity does not restore function.
		//
		// Leaving it running costs nothing: a ManualReader has no exporter and no
		// background goroutine, so an unread provider is inert rather than leaky.
		otel.SetMeterProvider(prev)
	})

	return reader
}

func TestSetupTestMeterProviderLeavesItsProviderUsable(t *testing.T) {
	before := otel.GetMeterProvider()
	var reader *sdkmetric.ManualReader

	t.Run("inner", func(t *testing.T) {
		reader = setupTestMeterProvider(t)
		require.NotEqual(t, before, otel.GetMeterProvider(), "the helper installs its own provider")
	})

	// inner's t.Cleanup has run by the time the subtest returns.
	require.Equal(t, before, otel.GetMeterProvider(), "the helper reinstates the previous global")

	// The property that identity cannot see. otel binds its delegator's delegate
	// once per process (internal/global/state.go, delegateMeterOnce), so restoring
	// the global does not un-delegate this provider — shutting it down would leave
	// instrument creation silently returning noop.Int64Counter with a nil error.
	//
	// Asserted against THIS helper's own reader rather than against whatever the
	// process-wide delegator happens to point at. Six tests in this package call
	// this helper, so which provider won that once-per-process race depends on test
	// order; the helper's contract — do not leave a dead provider reachable — does
	// not. A shut-down provider's reader reports "reader is shutdown" here.
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm),
		"cleanup must leave this provider alive; the global still delegates to it")
}

func TestRecordCacheOperationDuration(t *testing.T) {
	reader := setupTestMeterProvider(t)

	// Record a cache operation
	RecordCacheOperation(context.Background(), OpGet, 50*time.Millisecond, true, nil, "0")

	// Collect metrics
	var rm metricdata.ResourceMetrics
	err := reader.Collect(context.Background(), &rm)
	require.NoError(t, err)

	// Find duration histogram
	var foundDuration bool
	for _, sm := range rm.ScopeMetrics {
		if sm.Scope.Name != cacheMeterName {
			continue
		}
		for _, m := range sm.Metrics {
			if m.Name != metricCacheOperationDuration {
				continue
			}
			foundDuration = true
			hist, ok := m.Data.(metricdata.Histogram[float64])
			require.True(t, ok, "expected histogram data")
			require.NotEmpty(t, hist.DataPoints, "expected at least one data point")

			// Verify attributes
			dp := hist.DataPoints[0]
			attrs := dp.Attributes.ToSlice()
			assertAttribute(t, attrs, attrDBSystem, "redis")
			assertAttribute(t, attrs, attrDBOperation, "get")
			assertAttribute(t, attrs, attrDBNamespace, "0")
		}
	}

	assert.True(t, foundDuration, "expected to find db.client.operation.duration metric")
}

func TestRecordCacheHitMiss(t *testing.T) {
	reader := setupTestMeterProvider(t)

	// Record cache hits and misses
	RecordCacheOperation(context.Background(), OpGet, 10*time.Millisecond, true, nil, "")
	RecordCacheOperation(context.Background(), OpGet, 10*time.Millisecond, true, nil, "")
	RecordCacheOperation(context.Background(), OpGet, 10*time.Millisecond, false, nil, "")
	RecordCacheOperation(context.Background(), OpGetOrSet, 10*time.Millisecond, true, nil, "")
	RecordCacheOperation(context.Background(), OpGetOrSet, 10*time.Millisecond, false, nil, "")

	// Collect metrics
	var rm metricdata.ResourceMetrics
	err := reader.Collect(context.Background(), &rm)
	require.NoError(t, err)

	// Verify hit/miss counts
	hitCount, missCount := collectHitMissCounts(t, rm)
	assert.Equal(t, int64(3), hitCount, "expected 3 cache hits")
	assert.Equal(t, int64(2), missCount, "expected 2 cache misses")
}

func TestRecordCacheOperationWithError(t *testing.T) {
	reader := setupTestMeterProvider(t)

	// Record an operation with error
	testErr := errors.New("connection refused")
	RecordCacheOperation(context.Background(), OpSet, 100*time.Millisecond, false, testErr, "")

	// Collect metrics
	var rm metricdata.ResourceMetrics
	err := reader.Collect(context.Background(), &rm)
	require.NoError(t, err)

	// Find duration histogram with error attribute
	for _, sm := range rm.ScopeMetrics {
		if sm.Scope.Name != cacheMeterName {
			continue
		}
		for _, m := range sm.Metrics {
			if m.Name != metricCacheOperationDuration {
				continue
			}
			hist, ok := m.Data.(metricdata.Histogram[float64])
			require.True(t, ok)
			require.NotEmpty(t, hist.DataPoints)

			attrs := hist.DataPoints[0].Attributes.ToSlice()
			assertAttribute(t, attrs, attrErrorType, "connection_error")
			return
		}
	}
	t.Fatal("expected to find duration metric with error attribute")
}

func TestClassifyError(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		expected string
	}{
		{name: "nil_error", err: nil, expected: ""},
		{name: "connection_error", err: errors.New("connection refused"), expected: "connection_error"},
		{name: "timeout_error", err: errors.New("context deadline exceeded timeout"), expected: "timeout"},
		{name: "closed_error", err: errors.New("cache closed"), expected: "closed"},
		{name: "not_found", err: errors.New("key not found"), expected: "not_found"},
		{name: "generic_error", err: errors.New("something went wrong"), expected: "error"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := classifyError(tt.err)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestRegisterManagerMetrics(t *testing.T) {
	reader := setupTestMeterProvider(t)

	// Create a mock stats provider
	stats := ManagerMetricsStats{
		ActiveCaches: 5,
		TotalCreated: 10,
		Evictions:    2,
		IdleCleanups: 3,
		Errors:       1,
	}

	cleanup := RegisterManagerMetrics(func() ManagerMetricsStats {
		return stats
	}, "test-pool")
	defer cleanup()

	// Collect metrics
	var rm metricdata.ResourceMetrics
	err := reader.Collect(context.Background(), &rm)
	require.NoError(t, err)

	// Verify manager metrics
	foundMetrics := make(map[string]int64)
	for _, sm := range rm.ScopeMetrics {
		if sm.Scope.Name != cacheMeterName {
			continue
		}
		for _, m := range sm.Metrics {
			switch m.Name {
			case metricCacheManagerActiveCaches,
				metricCacheManagerTotalCreated,
				metricCacheManagerEvictions,
				metricCacheManagerIdleCleanups,
				metricCacheManagerErrors:
				sum, ok := m.Data.(metricdata.Sum[int64])
				require.True(t, ok)
				if len(sum.DataPoints) > 0 {
					foundMetrics[m.Name] = sum.DataPoints[0].Value
				}
			}
		}
	}

	assert.Equal(t, int64(5), foundMetrics[metricCacheManagerActiveCaches])
	assert.Equal(t, int64(10), foundMetrics[metricCacheManagerTotalCreated])
	assert.Equal(t, int64(2), foundMetrics[metricCacheManagerEvictions])
	assert.Equal(t, int64(3), foundMetrics[metricCacheManagerIdleCleanups])
	assert.Equal(t, int64(1), foundMetrics[metricCacheManagerErrors])
}

func TestNonGetOperationsDoNotRecordHitMiss(t *testing.T) {
	reader := setupTestMeterProvider(t)

	// Record Set and Delete operations (should not record hit/miss)
	RecordCacheOperation(context.Background(), OpSet, 10*time.Millisecond, true, nil, "")
	RecordCacheOperation(context.Background(), OpDelete, 10*time.Millisecond, false, nil, "")

	// Collect metrics
	var rm metricdata.ResourceMetrics
	err := reader.Collect(context.Background(), &rm)
	require.NoError(t, err)

	// Hit/miss should not be recorded for Set/Delete
	hitCount, missCount := collectHitMissCounts(t, rm)
	assert.Equal(t, int64(0), hitCount, "expected no cache hits for non-Get operations")
	assert.Equal(t, int64(0), missCount, "expected no cache misses for non-Get operations")
}

// assertAttribute checks that an attribute with the given key and value exists.
func assertAttribute(t *testing.T, attrs []attribute.KeyValue, key string, expectedValue any) {
	t.Helper()
	for _, kv := range attrs {
		if string(kv.Key) == key {
			switch ev := expectedValue.(type) {
			case int64:
				assert.Equal(t, ev, kv.Value.AsInt64(), attributeMismatchErrMsg, key)
			case int:
				assert.Equal(t, int64(ev), kv.Value.AsInt64(), attributeMismatchErrMsg, key)
			case string:
				assert.Equal(t, ev, kv.Value.AsString(), attributeMismatchErrMsg, key)
			default:
				t.Errorf("unsupported expected value type for attribute %s", key)
			}
			return
		}
	}
	t.Errorf("attribute %s not found in %v", key, attrs)
}

// sumCounterValue finds a counter metric by name within the cache scope
// and returns the sum of all data point values.
func sumCounterValue(t *testing.T, rm metricdata.ResourceMetrics, metricName string) int64 {
	t.Helper()
	for _, sm := range rm.ScopeMetrics {
		if sm.Scope.Name != cacheMeterName {
			continue
		}
		for _, m := range sm.Metrics {
			if m.Name != metricName {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			require.True(t, ok, "expected Sum[int64] data for %s", metricName)

			var total int64
			for _, dp := range sum.DataPoints {
				total += dp.Value
			}
			return total
		}
	}
	return 0 // Metric not found - valid for "no operations recorded" scenarios
}

// collectHitMissCounts returns the accumulated hit and miss counter values.
func collectHitMissCounts(t *testing.T, rm metricdata.ResourceMetrics) (hits, misses int64) {
	t.Helper()
	return sumCounterValue(t, rm, metricCacheHit), sumCounterValue(t, rm, metricCacheMiss)
}

func TestRecordCacheFill(t *testing.T) {
	reader := setupTestMeterProvider(t)

	RecordCacheFill(multitenant.SetTenant(context.Background(), "tenant-a"), FillLeader, 40*time.Millisecond, nil)
	RecordCacheFill(context.Background(), FillFollower, 10*time.Millisecond, errors.New("connection refused"))

	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))

	m := obtest.FindMetric(rm, metricCacheFillDuration)
	require.NotNil(t, m, "expected %s to be recorded", metricCacheFillDuration)
	assert.Equal(t, "s", m.Unit)
	hist, ok := m.Data.(metricdata.Histogram[float64])
	require.True(t, ok, "expected histogram data")
	require.Len(t, hist.DataPoints, 2, "one data point per attribute set")

	for _, dp := range hist.DataPoints {
		role, _ := dp.Attributes.Value(attribute.Key(attrCacheFillRole))
		ns, hasNS := dp.Attributes.Value(attribute.Key(attrDBNamespace))
		errType, hasErr := dp.Attributes.Value(attribute.Key(attrErrorType))
		switch role.AsString() {
		case FillLeader:
			assert.True(t, hasNS, "tenant on ctx must become db.namespace")
			assert.Equal(t, "tenant-a", ns.AsString())
			assert.False(t, hasErr, "a successful fill carries no error.type")
			assert.InDelta(t, 0.04, dp.Sum, 1e-9)
		case FillFollower:
			assert.False(t, hasNS, "no tenant on ctx means no db.namespace")
			assert.True(t, hasErr)
			assert.Equal(t, errClassConnection, errType.AsString())
		default:
			t.Fatalf("unexpected role %q", role.AsString())
		}
	}
}

func TestRecordCacheOperationFollowsProviderSwap(t *testing.T) {
	sw := bindtest.NewMeterSwap(t)
	record := func() {
		RecordCacheOperation(context.Background(), OpGet, time.Millisecond, true, nil, "")
		RecordCacheFill(context.Background(), FillLeader, time.Millisecond, nil)
	}

	record()
	assertCacheRecorded(t, sw.First.Collect(t))

	sw.Swap(t)
	record()
	assertCacheRecorded(t, sw.Second.Collect(t))
}

func assertCacheRecorded(t *testing.T, rm metricdata.ResourceMetrics) {
	t.Helper()
	assert.Equal(t, int64(1), sumCounterValue(t, rm, metricCacheHit))
	for _, name := range []string{metricCacheOperationDuration, metricCacheFillDuration} {
		count, err := obtest.GetMetricHistogramCount(rm, name)
		require.NoError(t, err, name)
		assert.Equal(t, uint64(1), count, name)
	}
}

// A manager registered after the swap reports to the second provider; one
// registered before it stays with the first, so the second sees only the later
// manager.
func TestRegisterManagerMetricsBindsAtRegistration(t *testing.T) {
	sw := bindtest.NewMeterSwap(t)
	stats := func() ManagerMetricsStats { return ManagerMetricsStats{ActiveCaches: 1} }

	t.Cleanup(RegisterManagerMetrics(stats, "first-pool"))
	assert.Equal(t, []string{"first-pool"}, activeCachePools(t, sw.First.Collect(t)))

	sw.Swap(t)
	t.Cleanup(RegisterManagerMetrics(stats, "second-pool"))
	assert.Equal(t, []string{"second-pool"}, activeCachePools(t, sw.Second.Collect(t)))
}

func activeCachePools(t *testing.T, rm metricdata.ResourceMetrics) []string {
	t.Helper()
	m := obtest.FindMetric(rm, metricCacheManagerActiveCaches)
	require.NotNil(t, m)
	sum, ok := m.Data.(metricdata.Sum[int64])
	require.True(t, ok)
	pools := make([]string, 0, len(sum.DataPoints))
	for _, dp := range sum.DataPoints {
		pool, _ := dp.Attributes.Value(attrPoolName)
		pools = append(pools, pool.AsString())
	}
	return pools
}
