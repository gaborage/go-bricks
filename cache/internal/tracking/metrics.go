package tracking

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/gaborage/go-bricks/internal/otelbind"
	"github.com/gaborage/go-bricks/multitenant"
)

const (
	// Meter name for cache metrics instrumentation
	cacheMeterName = "go-bricks/cache"

	// Metric names following OpenTelemetry semantic conventions
	// Using db.client.operation.duration for Redis (as Redis is a database)
	metricCacheOperationDuration = "db.client.operation.duration" // Histogram in seconds

	// Cache-specific metrics
	metricCacheHit          = "cache.hit"           // Counter for cache hits
	metricCacheMiss         = "cache.miss"          // Counter for cache misses
	metricCacheFillDuration = "cache.fill.duration" // Histogram in seconds, per load-through fill

	// Manager metrics (GoBricks-specific)
	metricCacheManagerActiveCaches = "cache.manager.active_caches" // UpDownCounter
	metricCacheManagerEvictions    = "cache.manager.evictions"     // Counter
	metricCacheManagerIdleCleanups = "cache.manager.idle_cleanups" // Counter
	metricCacheManagerTotalCreated = "cache.manager.total_created" // Counter
	metricCacheManagerErrors       = "cache.manager.errors"        // Counter

	// Attribute keys per OTel semantic conventions
	attrDBSystem       = "db.system.name"
	attrDBOperation    = "db.operation.name"
	attrDBNamespace    = "db.namespace"
	attrErrorType      = "error.type"
	attrCacheHitStatus = "cache.hit"       // Boolean attribute for hit/miss
	attrPoolName       = "pool.name"       // For multi-tenant cache identification
	attrCacheFillRole  = "cache.fill.role" // Fill role: leader ran the origin load, follower waited on it
)

// Fill roles emitted as the cache.fill.role attribute.
const (
	FillLeader   = "leader"
	FillFollower = "follower"
)

// Cache operation names
const (
	OpGet              = "get"
	OpSet              = "set"
	OpDelete           = "delete"
	OpGetOrSet         = "getorset"
	OpCompareAndSet    = "cas"
	OpCompareAndDelete = "cad"
	OpHealth           = "ping"
)

// Error classification labels emitted as metric attributes.
const (
	errClassConnection = "connection_error"
	errClassNotFound   = "not_found"
)

// isLookupOperation returns true if the operation is a cache lookup (get or getorset).
// These operations track hit/miss statistics. Mutations — set, delete, cas, cad — are not
// lookups and emit no hit/miss counters.
func isLookupOperation(operation string) bool {
	return operation == OpGet || operation == OpGetOrSet
}

// cacheInstruments are the cache meter and its instruments, bound to the
// installed MeterProvider and re-bound when another one is installed.
type cacheInstruments struct {
	meter             metric.Meter
	operationDuration metric.Float64Histogram
	hits              metric.Int64Counter
	misses            metric.Int64Counter
	fillDuration      metric.Float64Histogram
}

var cacheMetrics = otelbind.NewMeter(cacheMeterName, newCacheInstruments)

// logMetricError logs a metric setup or teardown error to stderr.
func logMetricError(metricName string, err error) {
	if err != nil {
		fmt.Fprintf(os.Stderr, "WARNING: Failed to configure cache metric %s: %v\n", metricName, err)
	}
}

// newCacheInstruments creates the cache instruments on meter. A creation error
// is logged and leaves that instrument nil.
func newCacheInstruments(meter metric.Meter) cacheInstruments {
	inst := cacheInstruments{meter: meter}
	var err error

	// Histogram for operation duration (in seconds per OTel spec)
	inst.operationDuration, err = meter.Float64Histogram(
		metricCacheOperationDuration,
		metric.WithDescription("Duration of cache/Redis operations"),
		metric.WithUnit("s"),
	)
	logMetricError(metricCacheOperationDuration, err)

	inst.hits, err = meter.Int64Counter(
		metricCacheHit,
		metric.WithDescription("Number of cache hits"),
		metric.WithUnit("{hit}"),
	)
	logMetricError(metricCacheHit, err)

	inst.misses, err = meter.Int64Counter(
		metricCacheMiss,
		metric.WithDescription("Number of cache misses"),
		metric.WithUnit("{miss}"),
	)
	logMetricError(metricCacheMiss, err)

	inst.fillDuration, err = meter.Float64Histogram(
		metricCacheFillDuration,
		metric.WithDescription("Duration of load-through fills from the origin"),
		metric.WithUnit("s"),
	)
	logMetricError(metricCacheFillDuration, err)

	return inst
}

// RecordCacheOperation records cache operation metrics.
// This should be called after each cache operation.
//
// Parameters:
//   - ctx: context for metric recording
//   - operation: operation name (get, set, delete, cas, etc.)
//   - duration: operation duration
//   - hit: whether this was a cache hit (for lookup operations: get and getorset)
//   - err: error if operation failed
//   - namespace: optional tenant identifier
func RecordCacheOperation(ctx context.Context, operation string, duration time.Duration, hit bool, err error, namespace string) {
	inst := cacheMetrics.Get()

	attrs := []attribute.KeyValue{
		attribute.String(attrDBSystem, "redis"),
		attribute.String(attrDBOperation, operation),
	}

	// Add optional namespace
	if namespace != "" {
		attrs = append(attrs, attribute.String(attrDBNamespace, namespace))
	}

	// Add hit/miss attribute for cache lookup operations
	if isLookupOperation(operation) {
		attrs = append(attrs, attribute.Bool(attrCacheHitStatus, hit))
	}

	// Add error type if present
	if err != nil {
		attrs = append(attrs, attribute.String(attrErrorType, classifyError(err)))
	}

	if inst.operationDuration != nil {
		durationSec := duration.Seconds()
		inst.operationDuration.Record(ctx, durationSec, metric.WithAttributes(attrs...))
	}

	// Record hit/miss counters for lookup operations
	if isLookupOperation(operation) {
		recordHitMissCounters(ctx, &inst, hit, attrs)
	}
}

// RecordCacheFill records one load-through fill: role is FillLeader or FillFollower,
// duration spans the fill from miss to outcome, and err is the fill's error if any. The
// tenant on ctx, when present, becomes db.namespace.
func RecordCacheFill(ctx context.Context, role string, duration time.Duration, err error) {
	fillDuration := cacheMetrics.Get().fillDuration
	if fillDuration == nil {
		return
	}

	attrs := []attribute.KeyValue{attribute.String(attrCacheFillRole, role)}
	if tenantID, ok := multitenant.GetTenant(ctx); ok {
		attrs = append(attrs, attribute.String(attrDBNamespace, tenantID))
	}
	if err != nil {
		attrs = append(attrs, attribute.String(attrErrorType, classifyError(err)))
	}
	fillDuration.Record(ctx, duration.Seconds(), metric.WithAttributes(attrs...))
}

// classifyError returns an error classification string for metrics.
func classifyError(err error) string {
	if err == nil {
		return ""
	}

	// errStr holds the error message, matched by substring below
	errStr := err.Error()

	// Common cache error patterns
	switch {
	case strings.Contains(errStr, "connection"):
		return errClassConnection
	case strings.Contains(errStr, "timeout"):
		return "timeout"
	case strings.Contains(errStr, "closed"):
		return "closed"
	case strings.Contains(errStr, "not found"):
		return errClassNotFound
	default:
		return "error"
	}
}

// recordHitMissCounters records cache hit or miss counters for lookup operations.
// This helper is extracted to reduce cognitive complexity of RecordCacheOperation.
func recordHitMissCounters(ctx context.Context, inst *cacheInstruments, hit bool, attrs []attribute.KeyValue) {
	if hit {
		if inst.hits != nil {
			inst.hits.Add(ctx, 1, metric.WithAttributes(attrs...))
		}
	} else {
		if inst.misses != nil {
			inst.misses.Add(ctx, 1, metric.WithAttributes(attrs...))
		}
	}
}

// ManagerMetricsStats holds the stats needed for manager metrics.
type ManagerMetricsStats struct {
	ActiveCaches int
	TotalCreated int
	Evictions    int
	IdleCleanups int
	Errors       int
}

// managerMetricsRegistration encapsulates manager metrics state.
type managerMetricsRegistration struct {
	statsProvider func() ManagerMetricsStats
	poolName      string

	activeCachesCounter metric.Int64ObservableUpDownCounter
	totalCreatedCounter metric.Int64ObservableCounter
	evictionsCounter    metric.Int64ObservableCounter
	idleCleanupsCounter metric.Int64ObservableCounter
	errorsCounter       metric.Int64ObservableCounter

	baseAttrs []attribute.KeyValue
}

// observeManagerStats is called during metrics collection.
func (r *managerMetricsRegistration) observeManagerStats(_ context.Context, observer metric.Observer) error {
	stats := r.statsProvider()

	// Record current active caches (absolute value)
	if r.activeCachesCounter != nil {
		observer.ObserveInt64(r.activeCachesCounter, int64(stats.ActiveCaches), metric.WithAttributes(r.baseAttrs...))
	}

	// For observable counters, we need to report the cumulative value
	if r.totalCreatedCounter != nil {
		observer.ObserveInt64(r.totalCreatedCounter, int64(stats.TotalCreated), metric.WithAttributes(r.baseAttrs...))
	}

	if r.evictionsCounter != nil {
		observer.ObserveInt64(r.evictionsCounter, int64(stats.Evictions), metric.WithAttributes(r.baseAttrs...))
	}

	if r.idleCleanupsCounter != nil {
		observer.ObserveInt64(r.idleCleanupsCounter, int64(stats.IdleCleanups), metric.WithAttributes(r.baseAttrs...))
	}

	if r.errorsCounter != nil {
		observer.ObserveInt64(r.errorsCounter, int64(stats.Errors), metric.WithAttributes(r.baseAttrs...))
	}

	return nil
}

func createObservableUpDownCounter(meter metric.Meter, name, description string) metric.Int64ObservableUpDownCounter {
	counter, err := meter.Int64ObservableUpDownCounter(name, metric.WithDescription(description))
	logMetricError(name, err)
	return counter
}

func createObservableCounter(meter metric.Meter, name, description string) metric.Int64ObservableCounter {
	counter, err := meter.Int64ObservableCounter(name, metric.WithDescription(description))
	logMetricError(name, err)
	return counter
}

// collectObservables collects non-nil observable instruments.
func collectObservables(instruments ...metric.Observable) []metric.Observable {
	var result []metric.Observable
	for _, inst := range instruments {
		if inst != nil {
			result = append(result, inst)
		}
	}
	return result
}

// noOpCleanup returns a no-op cleanup function.
func noOpCleanup() func() {
	return func() { /** no-op **/ }
}

// RegisterManagerMetrics registers observable metrics for cache manager.
// The statsProvider function is called during each metrics collection cycle.
// The metrics are registered on the MeterProvider installed at the call and stay
// with it: they belong to this manager. Returns a cleanup function to unregister
// the metrics.
//
// Metrics registered:
//   - cache.manager.active_caches: Current number of active cache instances
//   - cache.manager.total_created: Total caches created since manager start
//   - cache.manager.evictions: Total evictions due to LRU policy
//   - cache.manager.idle_cleanups: Total cleanups due to idle timeout
//   - cache.manager.errors: Total initialization and close errors
func RegisterManagerMetrics(statsProvider func() ManagerMetricsStats, poolName string) func() {
	meter := cacheMetrics.Get().meter

	baseAttrs := []attribute.KeyValue{}
	if poolName != "" {
		baseAttrs = append(baseAttrs, attribute.String(attrPoolName, poolName))
	}

	reg := &managerMetricsRegistration{
		statsProvider: statsProvider,
		poolName:      poolName,
		baseAttrs:     baseAttrs,
	}

	reg.activeCachesCounter = createObservableUpDownCounter(meter, metricCacheManagerActiveCaches,
		"Current number of active cache instances")
	reg.totalCreatedCounter = createObservableCounter(meter, metricCacheManagerTotalCreated,
		"Total cache instances created since manager start")
	reg.evictionsCounter = createObservableCounter(meter, metricCacheManagerEvictions,
		"Total evictions due to LRU policy")
	reg.idleCleanupsCounter = createObservableCounter(meter, metricCacheManagerIdleCleanups,
		"Total cleanups due to idle timeout")
	reg.errorsCounter = createObservableCounter(meter, metricCacheManagerErrors,
		"Total cache initialization and close errors")

	// Collect non-nil instruments
	instruments := collectObservables(
		reg.activeCachesCounter,
		reg.totalCreatedCounter,
		reg.evictionsCounter,
		reg.idleCleanupsCounter,
		reg.errorsCounter,
	)

	if len(instruments) == 0 {
		return noOpCleanup()
	}

	registration, err := meter.RegisterCallback(reg.observeManagerStats, instruments...)
	if err != nil {
		logMetricError("manager_metrics_callback", err)
		return noOpCleanup()
	}

	return func() {
		if err := registration.Unregister(); err != nil {
			logMetricError("manager_metrics_unregister", err)
		}
	}
}
