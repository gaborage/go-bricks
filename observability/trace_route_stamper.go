package observability

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// traceRouteStamper is the trace slot of the framework's dual-mode processor. It labels a record
// that carries no log.type as log.type="trace", then hands it to the batch processor the action
// slot also feeds. The label goes on before the record is queued: both routes share one queue,
// one worker and one exporter, so nothing downstream can tell which route a record came from.
// The action slot needs no stamp, because a record reaches it only by carrying
// log.type="action" already.
//
// next is not owned: the action slot holds the same processor and shuts it down and flushes it,
// so Shutdown and ForceFlush here do nothing.
type traceRouteStamper struct {
	next sdklog.Processor
}

// OnEmit stamps log.type only when the record lacks the key. A record's own value wins, whatever
// its type, which keeps a caller-set log.type authoritative.
func (s traceRouteStamper) OnEmit(ctx context.Context, rec *sdklog.Record) error {
	if !recordHasKey(rec, logTypeKey) {
		rec.AddAttributes(attribute.String(logTypeKey, logTypeTrace))
	}
	return s.next.OnEmit(ctx, rec)
}

// Enabled defers to the shared processor.
//
//nolint:gocritic // hugeParam: EnabledParameters passed by value per OTel SDK interface contract
func (s traceRouteStamper) Enabled(ctx context.Context, param sdklog.EnabledParameters) bool {
	return s.next.Enabled(ctx, param)
}

// Shutdown does nothing: the action slot owns the shared processor.
func (traceRouteStamper) Shutdown(context.Context) error { return nil }

// ForceFlush does nothing: the action slot owns the shared processor.
func (traceRouteStamper) ForceFlush(context.Context) error { return nil }

// recordHasKey reports whether rec already carries key.
func recordHasKey(rec *sdklog.Record, key attribute.Key) bool {
	found := false
	rec.WalkAttributes(func(kv attribute.KeyValue) bool {
		if kv.Key == key {
			found = true
			return false
		}
		return true
	})
	return found
}
