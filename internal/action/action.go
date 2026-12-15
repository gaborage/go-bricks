// Package action is one unit of work: one HTTP request or one consumed message.
// It carries the unit's id (its span's id, or random) and its operation counters
// (database and messaging calls), which the logger package reads and writes
// through its counter functions.
package action

import (
	"context"
	crand "crypto/rand"
	"sync/atomic"

	"go.opentelemetry.io/otel/trace"
)

type key struct{}

// Action is one unit of work. Its id is fixed by Start and never changes; the
// counters are atomic because a handler may hand its context to goroutines.
// Always stored and passed by pointer: never copy an Action.
type Action struct {
	id trace.SpanID

	AMQPCount, AMQPElapsed, DBCount, DBElapsed atomic.Int64
}

// Start begins a new unit on ctx, replacing any unit the parent carried, so a
// message consumed while a request is in flight counts its own work. Call it
// after the unit's span has started: the id is that span's id when ctx carries
// a local span, and random otherwise. A remote parent does not count, or every
// consumer of one message would share the publisher's span id.
func Start(ctx context.Context) context.Context {
	unit := &unitCtx{Context: ctx}
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() && !sc.IsRemote() {
		unit.id = sc.SpanID()
	} else {
		_, _ = crand.Read(unit.id[:]) // never fails (crypto/rand since Go 1.24)
	}
	return unit
}

// SeedCounters attaches a unit with counters and no id, once: a context that
// already carries a unit is returned unchanged, never resetting what it
// recorded, and a nil context is returned as-is.
func SeedCounters(ctx context.Context) context.Context {
	if ctx == nil || From(ctx) != nil {
		return ctx
	}
	return &unitCtx{Context: ctx}
}

// unitCtx is the context node that carries its unit. It stands in for
// context.WithValue(ctx, key{}, &Action{}) at one allocation instead of two,
// paid by every request and every consumed message.
type unitCtx struct {
	context.Context
	Action
}

func (c *unitCtx) Value(k any) any {
	if k == (key{}) {
		return &c.Action
	}
	return c.Context.Value(k)
}

// From returns the unit ctx carries, or nil.
func From(ctx context.Context) *Action {
	if ctx == nil {
		return nil
	}
	a, _ := ctx.Value(key{}).(*Action)
	return a
}

// ID returns the unit's id. It is invalid (zero) for a nil unit and for one
// SeedCounters made.
func (a *Action) ID() trace.SpanID {
	if a == nil {
		return trace.SpanID{}
	}
	return a.id
}
