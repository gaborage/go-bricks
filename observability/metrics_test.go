package observability

import (
	"context"
	goruntime "runtime"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/runtime"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const (
	testMeterName          = "test-meter"
	testAPIEndpoint        = "/api/users"
	testCardinalityCounter = "test.cardinality.counter"
)

func TestCreateCounter(t *testing.T) {
	// Create a manual reader for testing
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter(testMeterName)

	// Create a counter using the helper function
	counter, err := CreateCounter(meter, "test.counter", "Test counter description")
	require.NoError(t, err)
	assert.NotNil(t, counter)

	// Record some values
	ctx := context.Background()
	counter.Add(ctx, 5, metric.WithAttributes(attribute.String("key", "value1")))
	counter.Add(ctx, 10, metric.WithAttributes(attribute.String("key", "value2")))

	// Collect metrics
	var rm metricdata.ResourceMetrics
	err = reader.Collect(ctx, &rm)
	require.NoError(t, err)

	// Verify we got metrics
	require.Len(t, rm.ScopeMetrics, 1)
	require.Len(t, rm.ScopeMetrics[0].Metrics, 1)

	// Verify metric name and description
	metricRecord := rm.ScopeMetrics[0].Metrics[0]
	assert.Equal(t, "test.counter", metricRecord.Name)
	assert.Equal(t, "Test counter description", metricRecord.Description)

	// Verify data type
	sum, ok := metricRecord.Data.(metricdata.Sum[int64])
	require.True(t, ok, "expected Sum[int64] data type")

	// Verify monotonicity (counters are always monotonic)
	assert.True(t, sum.IsMonotonic)

	// Verify data points
	// Verify data points
	require.Len(t, sum.DataPoints, 2)
	// Verify data points
	require.Len(t, sum.DataPoints, 2)
	valuesByKey := make(map[string]int64, len(sum.DataPoints))
	for _, dp := range sum.DataPoints {
		attrVal, ok := dp.Attributes.Value("key")
		require.True(t, ok, "missing expected attribute 'key'")
		valuesByKey[attrVal.AsString()] = dp.Value
	}

	assert.Equal(t, int64(5), valuesByKey["value1"])
	assert.Equal(t, int64(10), valuesByKey["value2"])
}

func TestCreateHistogram(t *testing.T) {
	// Create a manual reader for testing
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter(testMeterName)

	// Create a histogram using the helper function
	histogram, err := CreateHistogram(meter, "test.histogram", "Test histogram description")
	require.NoError(t, err)
	assert.NotNil(t, histogram)

	// Record some values
	ctx := context.Background()
	histogram.Record(ctx, 10.5, metric.WithAttributes(attribute.String("endpoint", testAPIEndpoint)))
	histogram.Record(ctx, 25.3, metric.WithAttributes(attribute.String("endpoint", testAPIEndpoint)))
	histogram.Record(ctx, 15.7, metric.WithAttributes(attribute.String("endpoint", testAPIEndpoint)))

	// Collect metrics
	var rm metricdata.ResourceMetrics
	err = reader.Collect(ctx, &rm)
	require.NoError(t, err)

	// Verify we got metrics
	require.Len(t, rm.ScopeMetrics, 1)
	require.Len(t, rm.ScopeMetrics[0].Metrics, 1)

	// Verify metric name and description
	metricRecord := rm.ScopeMetrics[0].Metrics[0]
	assert.Equal(t, "test.histogram", metricRecord.Name)
	assert.Equal(t, "Test histogram description", metricRecord.Description)

	// Verify data type
	hist, ok := metricRecord.Data.(metricdata.Histogram[float64])
	require.True(t, ok, "expected Histogram[float64] data type")

	// Verify data points
	require.Len(t, hist.DataPoints, 1)
	dp := hist.DataPoints[0]
	assert.Equal(t, uint64(3), dp.Count) // 3 recordings
	assert.InDelta(t, 51.5, dp.Sum, 0.1) // Sum of values
}

func TestCreateUpDownCounter(t *testing.T) {
	// Create a manual reader for testing
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter(testMeterName)

	// Create an up-down counter using the helper function
	upDownCounter, err := CreateUpDownCounter(meter, "test.updown", "Test up-down counter description")
	require.NoError(t, err)
	assert.NotNil(t, upDownCounter)

	// Record some values (can be positive or negative)
	ctx := context.Background()
	upDownCounter.Add(ctx, 10) // Increment
	upDownCounter.Add(ctx, -3) // Decrement
	upDownCounter.Add(ctx, 5)  // Increment

	// Collect metrics
	var rm metricdata.ResourceMetrics
	err = reader.Collect(ctx, &rm)
	require.NoError(t, err)

	// Verify we got metrics
	require.Len(t, rm.ScopeMetrics, 1)
	require.Len(t, rm.ScopeMetrics[0].Metrics, 1)

	// Verify metric name and description
	metricRecord := rm.ScopeMetrics[0].Metrics[0]
	assert.Equal(t, "test.updown", metricRecord.Name)
	assert.Equal(t, "Test up-down counter description", metricRecord.Description)

	// Verify data type
	sum, ok := metricRecord.Data.(metricdata.Sum[int64])
	require.True(t, ok, "expected Sum[int64] data type")

	// Verify non-monotonicity (up-down counters are not monotonic)
	assert.False(t, sum.IsMonotonic)

	// Verify data points (sum should be 12)
	require.Len(t, sum.DataPoints, 1)
	assert.Equal(t, int64(12), sum.DataPoints[0].Value)
}

// TestCreateObservableGauge tests observable gauge creation.
// Note: Observable instruments use callbacks and are tested via integration tests.
func TestCreateObservableGauge(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter(testMeterName)

	// Create an observable gauge
	_, err := meter.Int64ObservableGauge(
		"test.gauge",
		metric.WithDescription("Test gauge description"),
	)
	require.NoError(t, err)
}

// TestCreateObservableCounter tests observable counter creation.
// Note: Observable instruments use callbacks and are tested via integration tests.
func TestCreateObservableCounter(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	meter := provider.Meter(testMeterName)

	// Create an observable counter
	_, err := meter.Float64ObservableCounter(
		"test.observable.counter",
		metric.WithDescription("Test observable counter description"),
	)
	require.NoError(t, err)
}

func TestMeterProviderIntegration(t *testing.T) {
	// Test that MeterProvider is properly initialized with metrics enabled
	cfg := &Config{
		Enabled: true,
		Service: ServiceConfig{
			Name: testServiceName,
		},
		Metrics: MetricsConfig{
			Enabled:  BoolPtr(true),
			Endpoint: "stdout",
			Interval: 1 * time.Second,
		},
		Trace: TraceConfig{
			Enabled: BoolPtr(false), // Disable tracing for this test
		},
	}

	provider, err := NewProvider(cfg)
	require.NoError(t, err)
	defer provider.Shutdown(context.Background())

	// Verify MeterProvider is available
	meterProvider := provider.MeterProvider()
	assert.NotNil(t, meterProvider)

	// Create a meter and verify it works
	meter := meterProvider.Meter("test-integration")
	counter, err := meter.Int64Counter("integration.test.counter")
	require.NoError(t, err)
	counter.Add(context.Background(), 1)
}

func TestMeterProviderWithMetricsDisabled(t *testing.T) {
	// Test that when metrics are disabled, we get a no-op MeterProvider
	cfg := &Config{
		Enabled: true,
		Service: ServiceConfig{
			Name: testServiceName,
		},
		Metrics: MetricsConfig{
			Enabled: BoolPtr(false), // Metrics disabled
		},
		Trace: TraceConfig{
			Enabled: BoolPtr(false),
		},
	}

	provider, err := NewProvider(cfg)
	require.NoError(t, err)
	defer provider.Shutdown(context.Background())

	// Verify MeterProvider is available (but it's a no-op)
	meterProvider := provider.MeterProvider()
	assert.NotNil(t, meterProvider)

	// Create a meter (should work without error, but won't record anything)
	meter := meterProvider.Meter("test-noop")
	counter, err := meter.Int64Counter("noop.counter")
	require.NoError(t, err)
	counter.Add(context.Background(), 1) // Should not panic
}

func TestMeterProviderShutdown(t *testing.T) {
	cfg := &Config{
		Enabled: true,
		Service: ServiceConfig{
			Name: testServiceName,
		},
		Metrics: MetricsConfig{
			Enabled:  BoolPtr(true),
			Endpoint: "stdout",
		},
		Trace: TraceConfig{
			Enabled: BoolPtr(false),
		},
	}

	provider, err := NewProvider(cfg)
	require.NoError(t, err)

	// Shutdown should work without error
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = provider.Shutdown(ctx)
	assert.NoError(t, err)
}

func TestMeterProviderForceFlush(t *testing.T) {
	cfg := &Config{
		Enabled: true,
		Service: ServiceConfig{
			Name: testServiceName,
		},
		Metrics: MetricsConfig{
			Enabled:  BoolPtr(true),
			Endpoint: "stdout",
		},
		Trace: TraceConfig{
			Enabled: BoolPtr(false),
		},
	}

	provider, err := NewProvider(cfg)
	require.NoError(t, err)
	defer provider.Shutdown(context.Background())

	// Create and record some metrics
	meterProvider := provider.MeterProvider()
	meter := meterProvider.Meter("test-flush")
	counter, err := meter.Int64Counter("flush.test.counter")
	require.NoError(t, err)
	counter.Add(context.Background(), 10)

	// ForceFlush should work without error
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = provider.ForceFlush(ctx)
	assert.NoError(t, err)
}

// TestRuntimeMetricsExported verifies that Go runtime metrics are automatically
// collected and exported when observability is enabled.
func TestRuntimeMetricsExported(t *testing.T) {
	// Create test exporter to capture metrics
	exporter := &inMemoryMetricExporter{}

	// Create minimal config with metrics enabled
	cfg := &Config{
		Enabled: true,
		Service: ServiceConfig{
			Name:    "test-runtime-service",
			Version: "1.0.0",
		},
		Environment: EnvironmentDevelopment,
		Metrics: MetricsConfig{
			Enabled:  BoolPtr(true),
			Endpoint: "stdout", // Use stdout to avoid network calls
			Interval: 100 * time.Millisecond,
		},
	}
	cfg.ApplyDefaults()

	// Wrap exporter for testing
	originalWrapper := getMetricExporterWrapper()
	setMetricExporterWrapper(func(_ sdkmetric.Exporter) sdkmetric.Exporter {
		return exporter
	})
	defer setMetricExporterWrapper(originalWrapper)

	// Create provider (should start runtime metrics collection)
	provider, err := NewProvider(cfg)
	require.NoError(t, err, "provider creation should succeed")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = provider.Shutdown(ctx)
	}()

	// Wait for metrics collection cycle to complete
	// Runtime metrics are collected asynchronously via callbacks
	time.Sleep(200 * time.Millisecond)

	// Force flush to ensure all metrics are exported
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = provider.ForceFlush(ctx)
	require.NoError(t, err, "force flush should succeed")

	// Retrieve exported metrics
	metrics := exporter.GetMetrics()

	// Assert standard runtime metrics exist
	t.Run("StandardMetrics", func(t *testing.T) {
		// Memory metrics
		assertMetricExists(t, metrics, "go.memory.used", "memory usage metric should exist")
		assertMetricExists(t, metrics, "go.memory.allocated", "heap allocations metric should exist")
		assertMetricExists(t, metrics, "go.memory.allocations", "allocation count metric should exist")

		// GC metrics
		assertMetricExists(t, metrics, "go.memory.gc.goal", "GC goal metric should exist")

		// Goroutine metrics
		assertMetricExists(t, metrics, "go.goroutine.count", "goroutine count metric should exist")

		// Processor metrics
		assertMetricExists(t, metrics, "go.processor.limit", "GOMAXPROCS metric should exist")

		// Config metrics
		assertMetricExists(t, metrics, "go.config.gogc", "GOGC config metric should exist")
	})

	// Assert scheduler histogram metrics exist (from runtime.Producer)
	t.Run("SchedulerMetrics", func(t *testing.T) {
		assertMetricExists(t, metrics, "go.schedule.duration", "scheduler latency histogram should exist")
	})

	// Verify at least one metric has non-zero data points
	t.Run("NonZeroDataPoints", func(t *testing.T) {
		foundNonZero := false
		for _, rm := range metrics {
			for _, sm := range rm.ScopeMetrics {
				if len(sm.Metrics) > 0 {
					foundNonZero = true
					break
				}
			}
		}
		assert.True(t, foundNonZero, "at least one metric should have data points")
	})
}

// TestRuntimeMetricsDisabledWhenMetricsDisabled verifies that runtime metrics
// are not collected when metrics are explicitly disabled.
func TestRuntimeMetricsDisabledWhenMetricsDisabled(t *testing.T) {
	// Create test exporter
	exporter := &inMemoryMetricExporter{}

	// Create config with metrics explicitly disabled
	cfg := &Config{
		Enabled: true,
		Service: ServiceConfig{
			Name:    "test-runtime-service",
			Version: "1.0.0",
		},
		Metrics: MetricsConfig{
			Enabled: BoolPtr(false), // Explicitly disabled
		},
	}
	cfg.ApplyDefaults()

	// Wrap exporter for testing
	originalWrapper := getMetricExporterWrapper()
	setMetricExporterWrapper(func(_ sdkmetric.Exporter) sdkmetric.Exporter {
		return exporter
	})
	defer setMetricExporterWrapper(originalWrapper)

	// Create provider
	provider, err := NewProvider(cfg)
	require.NoError(t, err, "provider creation should succeed")
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = provider.Shutdown(ctx)
	}()

	// Wait briefly
	time.Sleep(100 * time.Millisecond)

	// Metrics should be empty (no meter provider created)
	metrics := exporter.GetMetrics()
	assert.Empty(t, metrics, "no metrics should be collected when metrics are disabled")
}

// assertMetricExists checks if a metric with the given name exists in the exported metrics.
func assertMetricExists(t *testing.T, metrics []metricdata.ResourceMetrics, name string, msgAndArgs ...any) {
	t.Helper()

	for _, rm := range metrics {
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name == name {
					return // Found it!
				}
			}
		}
	}

	// Not found - fail the test
	assert.Fail(t, "metric not found", "Expected metric '%s' to exist in exported metrics. %v", name, msgAndArgs)
}

// inMemoryMetricExporter is a test exporter that captures metrics in memory. Each metric's Data
// still aliases data-point buffers the reader reuses on its next collect, so read data-point
// values only where no collect can follow (recordSeriesAndFlush's hour-long interval).
type inMemoryMetricExporter struct {
	mu      sync.Mutex
	metrics []metricdata.ResourceMetrics
}

func (e *inMemoryMetricExporter) Temporality(sdkmetric.InstrumentKind) metricdata.Temporality {
	return metricdata.CumulativeTemporality
}

func (e *inMemoryMetricExporter) Aggregation(sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return sdkmetric.AggregationDefault{}
}

// Export copies the scope and metric slices: the periodic reader reuses rm's buffers on the
// next collect and clears producer-owned scopes as soon as Export returns.
func (e *inMemoryMetricExporter) Export(_ context.Context, rm *metricdata.ResourceMetrics) error {
	cp := *rm
	cp.ScopeMetrics = slices.Clone(rm.ScopeMetrics)
	for i := range cp.ScopeMetrics {
		cp.ScopeMetrics[i].Metrics = slices.Clone(cp.ScopeMetrics[i].Metrics)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.metrics = append(e.metrics, cp)
	return nil
}

func (e *inMemoryMetricExporter) ForceFlush(_ context.Context) error {
	return nil
}

func (e *inMemoryMetricExporter) Shutdown(_ context.Context) error {
	return nil
}

func (e *inMemoryMetricExporter) GetMetrics() []metricdata.ResourceMetrics {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.metrics)
}

func TestRuntimeReadFloor(t *testing.T) {
	tests := []struct {
		name     string
		interval time.Duration
		want     time.Duration
	}{
		{name: "default_interval", interval: 10 * time.Second, want: 5 * time.Second},
		{name: "sub_second_interval", interval: 300 * time.Millisecond, want: 150 * time.Millisecond},
		{name: "odd_nanoseconds_round_down", interval: 3 * time.Nanosecond, want: time.Nanosecond},
		{name: "zero_interval", interval: 0, want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, runtimeReadFloor(tt.interval))
		})
	}
}

// TestRuntimeMetricsReadFreshInsideTheExportInterval collects twice, 0.75 interval apart, on a
// reader that cannot tick: each collect must carry a fresh runtime/metrics read.
func TestRuntimeMetricsReadFreshInsideTheExportInterval(t *testing.T) {
	const interval = 400 * time.Millisecond
	floorOpt := newRuntimeReadFloorOption(runtimeReadFloor(interval))

	reader := sdkmetric.NewManualReader(sdkmetric.WithProducer(runtime.NewProducer(floorOpt)))
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	require.NoError(t, runtime.Start(floorOpt, runtime.WithMeterProvider(mp)))

	first := collectRuntimeSample(t, reader)
	spawnBlockedGoroutines(t, 50)
	time.Sleep(interval * 3 / 4)
	second := collectRuntimeSample(t, reader)

	assert.Greater(t, second.goroutines, first.goroutines, "go.goroutine.count repeated the previous read")
	assert.True(t, second.schedTime.After(first.schedTime), "go.schedule.duration repeated the previous read's timestamp")
}

// TestInitMeterProviderPassesTheReadFloorToBothRuntimeDoors runs a reader too slow to tick with
// the floor injected: a door that misses the floor keeps upstream's 15s and repeats its sample.
func TestInitMeterProviderPassesTheReadFloorToBothRuntimeDoors(t *testing.T) {
	t.Setenv(envMetricExportMaxBatchSize, "")
	var derived []time.Duration
	swapRuntimeReadFloorOption(t, func(d time.Duration) runtime.ProducerOption {
		derived = append(derived, d)
		return runtime.WithMinimumRefreshInterval(time.Nanosecond)
	})

	exporter := &runtimeSampleExporter{}
	originalWrapper := getMetricExporterWrapper()
	setMetricExporterWrapper(func(inner sdkmetric.Exporter) sdkmetric.Exporter {
		exporter.Exporter = inner
		return exporter
	})
	t.Cleanup(func() { setMetricExporterWrapper(originalWrapper) })

	p := newRuntimeFloorTestProvider()
	require.NoError(t, p.initMeterProvider(context.Background()))
	t.Cleanup(func() { _ = p.meterProvider.Shutdown(context.Background()) })
	assert.Equal(t, []time.Duration{30 * time.Minute}, derived)

	require.NoError(t, p.meterProvider.ForceFlush(context.Background()))
	spawnBlockedGoroutines(t, 50)
	// A 1ns floor needs the clock to move: Windows' monotonic clock advances in coarse ticks.
	mark := time.Now()
	require.Eventually(t, func() bool { return time.Since(mark) > 0 }, time.Second, time.Millisecond)
	require.NoError(t, p.meterProvider.ForceFlush(context.Background()))

	samples := exporter.recorded()
	require.Len(t, samples, 2)
	requireRuntimeSample(t, samples[0])
	requireRuntimeSample(t, samples[1])
	assert.Greater(t, samples[1].goroutines, samples[0].goroutines, "runtime.Start did not receive the read floor")
	assert.True(t, samples[1].schedTime.After(samples[0].schedTime), "runtime.NewProducer did not receive the read floor")
}

func newRuntimeFloorTestProvider() *provider {
	return &provider{
		config: Config{
			Service:     ServiceConfig{Name: "test-service", Version: "1.0.0"},
			Environment: "test",
			Metrics: MetricsConfig{
				Enabled:              BoolPtr(true),
				Endpoint:             EndpointStdout,
				Interval:             time.Hour,
				HistogramAggregation: HistogramAggregationExplicit,
				Export:               MetricsExportConfig{Timeout: 10 * time.Second},
			},
		},
	}
}

// runtimeSample holds the two values that show whether a collect re-read runtime/metrics.
type runtimeSample struct {
	goroutines int64
	schedTime  time.Time
}

func runtimeSampleOf(rm *metricdata.ResourceMetrics) runtimeSample {
	sample := runtimeSample{goroutines: -1}
	if sum, ok := metricData(rm, "go.goroutine.count").(metricdata.Sum[int64]); ok && len(sum.DataPoints) > 0 {
		sample.goroutines = sum.DataPoints[0].Value
	}
	if hist, ok := metricData(rm, "go.schedule.duration").(metricdata.Histogram[float64]); ok && len(hist.DataPoints) > 0 {
		sample.schedTime = hist.DataPoints[0].Time
	}
	return sample
}

func metricData(rm *metricdata.ResourceMetrics, name string) metricdata.Aggregation {
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == name {
				return m.Data
			}
		}
	}
	return nil
}

func collectRuntimeSample(t *testing.T, reader *sdkmetric.ManualReader) runtimeSample {
	t.Helper()
	var rm metricdata.ResourceMetrics
	require.NoError(t, reader.Collect(context.Background(), &rm))
	sample := runtimeSampleOf(&rm)
	requireRuntimeSample(t, sample)
	return sample
}

func requireRuntimeSample(t *testing.T, sample runtimeSample) {
	t.Helper()
	require.GreaterOrEqual(t, sample.goroutines, int64(0), "go.goroutine.count missing")
	require.False(t, sample.schedTime.IsZero(), "go.schedule.duration missing")
}

func swapRuntimeReadFloorOption(t *testing.T, build func(time.Duration) runtime.ProducerOption) {
	t.Helper()
	prev := newRuntimeReadFloorOption
	newRuntimeReadFloorOption = build
	t.Cleanup(func() { newRuntimeReadFloorOption = prev })
}

// spawnBlockedGoroutines parks n goroutines until the test ends. Its cleanup waits until they
// have exited, so none survives into the next test's go.goroutine.count read.
func spawnBlockedGoroutines(t *testing.T, n int) {
	t.Helper()
	baseline := goruntime.NumGoroutine()
	release := make(chan struct{})
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() { <-release })
	}
	t.Cleanup(func() {
		close(release)
		wg.Wait()
		// wg.Done runs before a goroutine has exited. Eventually runs the condition on a
		// goroutine of its own, hence baseline+1.
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			assert.LessOrEqual(c, goruntime.NumGoroutine(), baseline+1, "spawned goroutines outlived the test")
		}, time.Second, time.Millisecond)
	})
}

// runtimeSampleExporter reads each export at Export time: the periodic reader reuses its
// ResourceMetrics buffer, so a retained copy would alias the next collect.
type runtimeSampleExporter struct {
	sdkmetric.Exporter
	mu      sync.Mutex
	samples []runtimeSample
}

func (e *runtimeSampleExporter) Export(_ context.Context, rm *metricdata.ResourceMetrics) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.samples = append(e.samples, runtimeSampleOf(rm))
	return nil
}

func (e *runtimeSampleExporter) recorded() []runtimeSample {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]runtimeSample(nil), e.samples...)
}

const otlpMetricsTemporalityPreferenceEnv = "OTEL_EXPORTER_OTLP_METRICS_TEMPORALITY_PREFERENCE"

// TestCreateMetricExporterTemporalityPerKind pins the temporality each OTLP exporter
// reports per instrument kind, as built through the provider's construction path.
func TestCreateMetricExporterTemporalityPerKind(t *testing.T) {
	const (
		delta      = metricdata.DeltaTemporality
		cumulative = metricdata.CumulativeTemporality
	)
	deltaPreference := map[sdkmetric.InstrumentKind]metricdata.Temporality{
		sdkmetric.InstrumentKindCounter:                 delta,
		sdkmetric.InstrumentKindHistogram:               delta,
		sdkmetric.InstrumentKindObservableCounter:       delta,
		sdkmetric.InstrumentKindUpDownCounter:           cumulative,
		sdkmetric.InstrumentKindObservableUpDownCounter: cumulative,
		sdkmetric.InstrumentKindObservableGauge:         cumulative,
		sdkmetric.InstrumentKindGauge:                   cumulative,
	}
	require.Len(t, deltaPreference, 7, "every sdkmetric.InstrumentKind must be pinned")
	allCumulative := make(map[sdkmetric.InstrumentKind]metricdata.Temporality, len(deltaPreference))
	for kind := range deltaPreference {
		allCumulative[kind] = cumulative
	}
	protocols := []struct {
		protocol string
		endpoint string
	}{
		{protocol: ProtocolGRPC, endpoint: "localhost:4317"},
		{protocol: ProtocolHTTP, endpoint: "http://localhost:4318"},
	}
	tests := []struct {
		name          string
		temporality   string
		envPreference string
		want          map[sdkmetric.InstrumentKind]metricdata.Temporality
	}{
		{name: "delta", temporality: TemporalityDelta, want: deltaPreference},
		{name: "cumulative", temporality: TemporalityCumulative, want: allCumulative},
		{name: "cumulative_honors_env_preference", temporality: TemporalityCumulative, envPreference: "delta", want: deltaPreference},
	}

	for _, tt := range tests {
		for _, pc := range protocols {
			t.Run(tt.name+"_"+pc.protocol, func(t *testing.T) {
				t.Setenv(otlpMetricsTemporalityPreferenceEnv, tt.envPreference)
				p := &provider{config: Config{Metrics: MetricsConfig{
					Endpoint:    pc.endpoint,
					Protocol:    pc.protocol,
					Insecure:    BoolPtr(true),
					Compression: CompressionNone,
					Temporality: tt.temporality,
				}}}

				exporter, err := p.createMetricExporter(context.Background())
				require.NoError(t, err)
				t.Cleanup(func() { _ = exporter.Shutdown(context.Background()) })

				for kind, want := range tt.want {
					assert.Equal(t, want, exporter.Temporality(kind), "temporality for %s", kind)
				}
			})
		}
	}
}

// TestCreateExponentialHistogramView verifies that exponential histogram view is created correctly
func TestCreateExponentialHistogramView(t *testing.T) {
	p := &provider{}
	view := p.createExponentialHistogramView()

	require.NotNil(t, view, "Exponential histogram view should not be nil")

	// The view is configured with MaxSize=160 and MaxScale=20 (New Relic recommendation)
	// We can't easily inspect its internal state without applying it to actual instruments,
	// but we can verify it doesn't panic when created
}

// sumTemporalityExporter delegates Temporality and Aggregation to a real exporter
// and records each exported int64 Sum's temporality by metric name.
type sumTemporalityExporter struct {
	sdkmetric.Exporter
	mu     sync.Mutex
	byName map[string]metricdata.Temporality
}

func (e *sumTemporalityExporter) Export(_ context.Context, rm *metricdata.ResourceMetrics) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if sum, ok := m.Data.(metricdata.Sum[int64]); ok {
				e.byName[m.Name] = sum.Temporality
			}
		}
	}
	return nil
}

func (e *sumTemporalityExporter) temporality(name string) (metricdata.Temporality, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	temporality, ok := e.byName[name]
	return temporality, ok
}

// TestInitMeterProviderWithDeltaTemporality verifies that an OTLP pipeline under
// delta exports a Counter as Delta and an UpDownCounter as Cumulative.
func TestInitMeterProviderWithDeltaTemporality(t *testing.T) {
	exporter := &sumTemporalityExporter{byName: map[string]metricdata.Temporality{}}
	originalWrapper := getMetricExporterWrapper()
	setMetricExporterWrapper(func(inner sdkmetric.Exporter) sdkmetric.Exporter {
		exporter.Exporter = inner
		return exporter
	})
	t.Cleanup(func() { setMetricExporterWrapper(originalWrapper) })

	p := &provider{
		config: Config{
			Service: ServiceConfig{
				Name:    "test-service",
				Version: "1.0.0",
			},
			Environment: "test",
			Metrics: MetricsConfig{
				Enabled:              BoolPtr(true),
				Endpoint:             "localhost:4317",
				Protocol:             ProtocolGRPC,
				Insecure:             BoolPtr(true),
				Interval:             time.Hour,
				Temporality:          TemporalityDelta,
				HistogramAggregation: HistogramAggregationExplicit,
				Export: MetricsExportConfig{
					Timeout: 10 * time.Second,
				},
			},
		},
	}

	require.NoError(t, p.initMeterProvider(context.Background()))
	t.Cleanup(func() { _ = p.meterProvider.Shutdown(context.Background()) })

	meter := p.meterProvider.Meter(testMeterName)
	counter, err := meter.Int64Counter("test.counter")
	require.NoError(t, err)
	counter.Add(context.Background(), 1)
	upDownCounter, err := meter.Int64UpDownCounter("test.updowncounter")
	require.NoError(t, err)
	upDownCounter.Add(context.Background(), 1)

	require.NoError(t, p.meterProvider.ForceFlush(context.Background()))

	counterTemporality, ok := exporter.temporality("test.counter")
	require.True(t, ok, "counter was not exported")
	assert.Equal(t, metricdata.DeltaTemporality, counterTemporality)
	upDownTemporality, ok := exporter.temporality("test.updowncounter")
	require.True(t, ok, "updowncounter was not exported")
	assert.Equal(t, metricdata.CumulativeTemporality, upDownTemporality)
}

// TestInitMeterProviderWithExponentialHistogram verifies meter provider initialization with exponential histogram
func TestInitMeterProviderWithExponentialHistogram(t *testing.T) {
	p := &provider{
		config: Config{
			Service: ServiceConfig{
				Name:    "test-service",
				Version: "1.0.0",
			},
			Environment: "test",
			Metrics: MetricsConfig{
				Enabled:              BoolPtr(true),
				Endpoint:             EndpointStdout,
				Interval:             10 * time.Second,
				Temporality:          TemporalityCumulative,
				HistogramAggregation: HistogramAggregationExponential,
				Export: MetricsExportConfig{
					Timeout: 10 * time.Second,
				},
			},
		},
	}

	err := p.initMeterProvider(context.Background())
	require.NoError(t, err)
	assert.NotNil(t, p.meterProvider)

	// Verify meter provider can create meters
	meter := p.meterProvider.Meter("test-meter")
	assert.NotNil(t, meter)

	// Create a histogram to verify pipeline works with exponential aggregation
	histogram, err := meter.Float64Histogram("test.histogram")
	require.NoError(t, err)
	histogram.Record(context.Background(), 123.45)

	// Cleanup
	err = p.meterProvider.Shutdown(context.Background())
	assert.NoError(t, err)
}

// TestCreateOTLPHTTPMetricExporterWithCompression verifies HTTP metric exporter with compression settings
func TestCreateOTLPHTTPMetricExporterWithCompression(t *testing.T) {
	tests := []struct {
		name        string
		config      MetricsConfig
		traceConfig TraceConfig
		wantErr     bool
	}{
		{
			name: "http_with_gzip_compression_and_delta_temporality",
			config: MetricsConfig{
				Endpoint:             "http://localhost:4318",
				Protocol:             ProtocolHTTP,
				Compression:          CompressionGzip,
				Temporality:          TemporalityDelta,
				Insecure:             BoolPtr(true),
				HistogramAggregation: HistogramAggregationExplicit,
			},
			wantErr: false,
		},
		{
			name: "http_with_no_compression_and_cumulative",
			config: MetricsConfig{
				Endpoint:             "http://localhost:4318",
				Protocol:             ProtocolHTTP,
				Compression:          CompressionNone,
				Temporality:          TemporalityCumulative,
				Insecure:             BoolPtr(true),
				HistogramAggregation: HistogramAggregationExplicit,
			},
			wantErr: false,
		},
		{
			name: "http_with_exponential_histogram",
			config: MetricsConfig{
				Endpoint:             "http://localhost:4318",
				Protocol:             ProtocolHTTP,
				Compression:          CompressionGzip,
				Temporality:          TemporalityCumulative,
				Insecure:             BoolPtr(true),
				HistogramAggregation: HistogramAggregationExponential,
			},
			wantErr: false,
		},
		{
			name: "http_with_custom_headers",
			config: MetricsConfig{
				Endpoint:    "http://localhost:4318",
				Protocol:    ProtocolHTTP,
				Compression: CompressionGzip,
				Insecure:    BoolPtr(true),
				Headers: map[string]string{
					"DD-API-KEY":   "test-datadog-key",
					"X-Custom-Key": "custom-value",
				},
				Temporality:          TemporalityDelta,
				HistogramAggregation: HistogramAggregationExplicit,
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &provider{
				config: Config{
					Metrics: tt.config,
					Trace:   tt.traceConfig,
				},
			}

			useInsecure := false
			if tt.config.Insecure != nil {
				useInsecure = *tt.config.Insecure
			}

			exporter, err := p.createOTLPHTTPMetricExporter(context.Background(), useInsecure, tt.config.Headers)

			if tt.wantErr {
				assert.Nil(t, exporter)
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				require.NotNil(t, exporter)

				// Cleanup
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = exporter.Shutdown(shutdownCtx) // May error if no collector
			}
		})
	}
}

// TestCreateOTLPGRPCMetricExporterWithCompression verifies gRPC metric exporter with compression settings
func TestCreateOTLPGRPCMetricExporterWithCompression(t *testing.T) {
	tests := []struct {
		name        string
		config      MetricsConfig
		traceConfig TraceConfig
		wantErr     bool
	}{
		{
			name: "grpc_with_gzip_compression_and_delta_temporality",
			config: MetricsConfig{
				Endpoint:             "localhost:4317",
				Protocol:             ProtocolGRPC,
				Compression:          CompressionGzip,
				Temporality:          TemporalityDelta,
				Insecure:             BoolPtr(true),
				HistogramAggregation: HistogramAggregationExplicit,
			},
			wantErr: false,
		},
		{
			name: "grpc_with_no_compression_and_cumulative",
			config: MetricsConfig{
				Endpoint:             "localhost:4317",
				Protocol:             ProtocolGRPC,
				Compression:          CompressionNone,
				Temporality:          TemporalityCumulative,
				Insecure:             BoolPtr(true),
				HistogramAggregation: HistogramAggregationExplicit,
			},
			wantErr: false,
		},
		{
			name: "grpc_with_exponential_histogram",
			config: MetricsConfig{
				Endpoint:             "localhost:4317",
				Protocol:             ProtocolGRPC,
				Compression:          CompressionGzip,
				Temporality:          TemporalityCumulative,
				Insecure:             BoolPtr(true),
				HistogramAggregation: HistogramAggregationExponential,
			},
			wantErr: false,
		},
		{
			name: "grpc_with_custom_headers",
			config: MetricsConfig{
				Endpoint:    "localhost:4317",
				Protocol:    ProtocolGRPC,
				Compression: CompressionGzip,
				Insecure:    BoolPtr(true),
				Headers: map[string]string{
					"api-key":      "test-nr-key",
					"X-Custom-Key": "custom-value",
				},
				Temporality:          TemporalityDelta,
				HistogramAggregation: HistogramAggregationExplicit,
			},
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := &provider{
				config: Config{
					Metrics: tt.config,
					Trace:   tt.traceConfig,
				},
			}

			useInsecure := false
			if tt.config.Insecure != nil {
				useInsecure = *tt.config.Insecure
			}

			exporter, err := p.createOTLPGRPCMetricExporter(context.Background(), useInsecure, tt.config.Headers)

			if tt.wantErr {
				assert.Nil(t, exporter)
				assert.Error(t, err)
			} else {
				require.NoError(t, err)
				require.NotNil(t, exporter)

				// Cleanup
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				_ = exporter.Shutdown(shutdownCtx) // May error if no collector
			}
		})
	}
}

// TestNewProviderWithMetricsAndAllOptions verifies provider creation with all metrics options
func TestNewProviderWithMetricsAndAllOptions(t *testing.T) {
	cfg := &Config{
		Enabled: true,
		Service: ServiceConfig{
			Name:    "test-service",
			Version: "1.0.0",
		},
		Environment: "test",
		Metrics: MetricsConfig{
			Enabled:              BoolPtr(true),
			Endpoint:             EndpointStdout,
			Interval:             10 * time.Second,
			Compression:          CompressionGzip,
			Temporality:          TemporalityDelta,
			HistogramAggregation: HistogramAggregationExponential,
		},
	}

	provider, err := NewProvider(cfg)
	require.NoError(t, err)
	assert.NotNil(t, provider)

	// Verify meter provider is initialized
	mp := provider.MeterProvider()
	assert.NotNil(t, mp)

	// Verify we can create a meter
	meter := mp.Meter("test-meter")
	assert.NotNil(t, meter)

	// Create metrics to verify pipeline works
	counter, err := meter.Int64Counter("test.counter")
	require.NoError(t, err)
	counter.Add(context.Background(), 1)

	histogram, err := meter.Float64Histogram("test.histogram")
	require.NoError(t, err)
	histogram.Record(context.Background(), 123.45)

	// Cleanup
	err = provider.Shutdown(context.Background())
	assert.NoError(t, err)
}

// countingMetricExporter records the data-point count of every Export call.
type countingMetricExporter struct {
	inMemoryMetricExporter
	mu    sync.Mutex
	sizes []int
}

func (e *countingMetricExporter) Export(ctx context.Context, rm *metricdata.ResourceMetrics) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sizes = append(e.sizes, countDataPoints(rm))
	return e.inMemoryMetricExporter.Export(ctx, rm)
}

func (e *countingMetricExporter) exportSizes() []int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]int(nil), e.sizes...)
}

func countDataPoints(rm *metricdata.ResourceMetrics) int {
	n := 0
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				n += len(d.DataPoints)
			case metricdata.Sum[float64]:
				n += len(d.DataPoints)
			case metricdata.Gauge[int64]:
				n += len(d.DataPoints)
			case metricdata.Gauge[float64]:
				n += len(d.DataPoints)
			case metricdata.Histogram[int64]:
				n += len(d.DataPoints)
			case metricdata.Histogram[float64]:
				n += len(d.DataPoints)
			case metricdata.ExponentialHistogram[int64]:
				n += len(d.DataPoints)
			case metricdata.ExponentialHistogram[float64]:
				n += len(d.DataPoints)
			case metricdata.Summary:
				n += len(d.DataPoints)
			}
		}
	}
	return n
}

// recordSeriesAndFlush builds a stdout provider whose metric exporter is replaced
// by exporter, records one counter across `series` attribute sets and force-flushes
// once. envBatchSize pins OTEL_METRIC_EXPORT_MAX_BATCH_SIZE ("" blanks it) so the
// developer's shell cannot split the flush. The wrapper and provider are restored
// and shut down at test cleanup.
func recordSeriesAndFlush(t *testing.T, exporter sdkmetric.Exporter, metrics *MetricsConfig, envBatchSize, name string, series int) {
	t.Helper()
	t.Setenv(envMetricExportMaxBatchSize, envBatchSize)
	metrics.Enabled = BoolPtr(true)
	metrics.Endpoint = EndpointStdout
	metrics.Interval = time.Hour
	cfg := &Config{
		Enabled: true,
		Service: ServiceConfig{Name: "test-metrics-service", Version: "1.0.0"},
		Metrics: *metrics,
	}
	cfg.ApplyDefaults()

	originalWrapper := getMetricExporterWrapper()
	setMetricExporterWrapper(func(_ sdkmetric.Exporter) sdkmetric.Exporter {
		return exporter
	})
	t.Cleanup(func() { setMetricExporterWrapper(originalWrapper) })

	provider, err := NewProvider(cfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = provider.Shutdown(ctx)
	})

	counter, err := CreateCounter(provider.MeterProvider().Meter(testMeterName), name, "series test counter")
	require.NoError(t, err)
	for i := range series {
		counter.Add(context.Background(), 1, metric.WithAttributes(attribute.Int("series", i)))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, provider.ForceFlush(ctx))
}

// flushExportSizes records five counter series with metrics.max.batch.size = size
// and OTEL_METRIC_EXPORT_MAX_BATCH_SIZE = envBatchSize, and returns each Export
// call's point count.
func flushExportSizes(t *testing.T, size int, envBatchSize string) []int {
	t.Helper()
	exporter := &countingMetricExporter{}
	recordSeriesAndFlush(t, exporter, &MetricsConfig{Max: MetricsMaxConfig{Batch: MaxBatchConfig{Size: size}}}, envBatchSize, "test.batch.counter", 5)
	return exporter.exportSizes()
}

func TestMetricsMaxBatchSizeCapsEachExport(t *testing.T) {
	sizes := flushExportSizes(t, 2, "")

	require.GreaterOrEqual(t, len(sizes), 2, "a capped flush must split into several Export calls")
	for i, n := range sizes {
		assert.LessOrEqual(t, n, 2, "Export call %d carried %d points", i, n)
	}
}

func TestMetricsMaxBatchSizeZeroExportsOneBatch(t *testing.T) {
	sizes := flushExportSizes(t, 0, "")

	require.Len(t, sizes, 1, "an uncapped flush is a single Export call")
	assert.GreaterOrEqual(t, sizes[0], 5)
}

const envMetricExportMaxBatchSize = "OTEL_METRIC_EXPORT_MAX_BATCH_SIZE"

func TestMetricsMaxBatchSizeZeroLetsTheEnvironmentCap(t *testing.T) {
	sizes := flushExportSizes(t, 0, "2")

	require.GreaterOrEqual(t, len(sizes), 2, "the variable must split an uncapped flush")
	for i, n := range sizes {
		assert.LessOrEqual(t, n, 2, "Export call %d carried %d points", i, n)
	}
}

func TestMetricsMaxBatchSizePositiveWinsOverTheEnvironment(t *testing.T) {
	sizes := flushExportSizes(t, 3, "1")

	require.GreaterOrEqual(t, len(sizes), 2, "a capped flush must split into several Export calls")
	assert.Contains(t, sizes, 3, "the key's cap, not the variable's, sizes the batches")
	for i, n := range sizes {
		assert.LessOrEqual(t, n, 3, "Export call %d carried %d points", i, n)
	}
}

// flushCounterPoints records one counter across `series` attribute sets with the
// given metrics.cardinalitylimit and returns that counter's data points.
func flushCounterPoints(t *testing.T, limit *int, series int) []metricdata.DataPoint[int64] {
	t.Helper()
	exporter := &inMemoryMetricExporter{}
	recordSeriesAndFlush(t, exporter, &MetricsConfig{CardinalityLimit: limit}, "", testCardinalityCounter, series)

	for _, rm := range exporter.GetMetrics() {
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name == testCardinalityCounter {
					return m.Data.(metricdata.Sum[int64]).DataPoints
				}
			}
		}
	}
	t.Fatal(testCardinalityCounter + " was not exported")
	return nil
}

func overflowPoints(points []metricdata.DataPoint[int64]) int {
	n := 0
	for _, p := range points {
		if v, ok := p.Attributes.Value("otel.metric.overflow"); ok && v.AsBool() {
			n++
		}
	}
	return n
}

func TestMetricsCardinalityLimitKeepsLimitMinusOneSetsPlusOverflow(t *testing.T) {
	points := flushCounterPoints(t, new(3), 5)

	assert.Len(t, points, 3)
	assert.Equal(t, 1, overflowPoints(points))
}

// TestMetricsCardinalityLimitUnsetUsesTheSDKDefault pins the unset key to the SDK's 2000 limit and
// sets the env var the SDK ignores, so an SDK that reads it fails here.
func TestMetricsCardinalityLimitUnsetUsesTheSDKDefault(t *testing.T) {
	t.Setenv("OTEL_GO_X_CARDINALITY_LIMIT", "3")

	points := flushCounterPoints(t, nil, 2005)

	assert.Len(t, points, 2000)
	assert.Equal(t, 1, overflowPoints(points))
}

func TestCreateOTLPHTTPMetricExporterURLPath(t *testing.T) {
	testOTLPHTTPURLPaths(t, "metrics", func(t *testing.T, endpoint string) {
		p := &provider{config: Config{Metrics: MetricsConfig{
			Endpoint:    endpoint,
			Compression: CompressionNone,
		}}}
		exporter, err := p.createOTLPHTTPMetricExporter(context.Background(), true, nil)
		require.NoError(t, err)

		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(exporter)))
		counter, err := mp.Meter(testMeterName).Int64Counter("test.path.counter")
		require.NoError(t, err)
		counter.Add(context.Background(), 1)
		require.NoError(t, mp.ForceFlush(context.Background()))
		require.NoError(t, mp.Shutdown(context.Background()))
	})
}

func newMetricHTTPExport(t *testing.T, endpoint string, insecure bool, attempt time.Duration) (func(context.Context) error, error) {
	p := &provider{config: Config{Metrics: MetricsConfig{Endpoint: endpoint, Compression: CompressionNone, Export: MetricsExportConfig{Attempt: AttemptConfig{Timeout: attempt}}}}}
	exporter, err := p.createOTLPHTTPMetricExporter(context.Background(), insecure, nil)
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { shutdownWithin(exporter.Shutdown) })
	return func(ctx context.Context) error { return exporter.Export(ctx, probeResourceMetrics()) }, nil
}

func newMetricGRPCExport(t *testing.T, endpoint string, insecure bool, timeout time.Duration) (func(context.Context) error, error) {
	p := &provider{config: Config{Metrics: MetricsConfig{Endpoint: endpoint, Compression: CompressionNone, Export: MetricsExportConfig{Timeout: timeout}}}}
	exporter, err := p.createOTLPGRPCMetricExporter(context.Background(), insecure, nil)
	if err != nil {
		return nil, err
	}
	t.Cleanup(func() { shutdownWithin(exporter.Shutdown) })
	return func(ctx context.Context) error { return exporter.Export(ctx, probeResourceMetrics()) }, nil
}

func probeResourceMetrics() *metricdata.ResourceMetrics {
	return &metricdata.ResourceMetrics{ScopeMetrics: []metricdata.ScopeMetrics{{
		Metrics: []metricdata.Metrics{{
			Name: "test.probe.counter",
			Data: metricdata.Sum[int64]{
				DataPoints:  []metricdata.DataPoint[int64]{{Value: 1}},
				Temporality: metricdata.CumulativeTemporality,
				IsMonotonic: true,
			},
		}},
	}}}
}
