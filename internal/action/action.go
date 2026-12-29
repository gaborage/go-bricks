// Package action is one unit of work: one HTTP request, one consumed message, or
// one scheduled job run. It carries the unit's id (its span's id, or a random id
// drawn on first use) and its operation counters (database and messaging calls),
// which the logger package reads and writes through its counter functions.
package action

import (
	"context"
	"encoding/binary"
	"math/rand/v2"
	"sync/atomic"

	"go.opentelemetry.io/otel/trace"
)

type key struct{}

// Action is one unit of work. Its id, once set, never changes; the id and the
// counters are atomic because a handler may hand its context to goroutines.
// Always stored and passed by pointer: never copy an Action.
type Action struct {
	id      atomic.Uint64 // the id's bytes, big-endian; zero while unset
	started bool          // set by Start before the unit is shared; SeedCounters leaves it false

	AMQPCount, AMQPElapsed, DBCount, DBElapsed atomic.Int64
}

// Start begins a new unit on ctx, replacing any unit the parent carried, so a
// message consumed while a request is in flight counts its own work. Call it
// after the unit's span has started: the id is that span's id when ctx carries
// a local span, and ID draws a random one otherwise, on first use, so a unit
// nobody asks the id of costs no random draw. A remote parent does not count,
// or every consumer of one message would share the publisher's span id.
func Start(ctx context.Context) context.Context {
	unit := &unitCtx{Context: ctx}
	unit.started = true
	if sc := trace.SpanContextFromContext(ctx); sc.IsValid() && !sc.IsRemote() {
		spanID := sc.SpanID()
		unit.id.Store(binary.BigEndian.Uint64(spanID[:]))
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
// paid by every request, consumed message and job run.
type unitCtx struct {
	context.Context // NOSONAR S8242: this is a context node, and wrapping its parent is its job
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

// ID returns the unit's id: its span's id, or a random one drawn on the first
// call and returned by every later one, whichever goroutine asks first. It is
// invalid (zero) for a nil unit and for one SeedCounters made.
func (a *Action) ID() trace.SpanID {
	var id trace.SpanID
	if a == nil || !a.started {
		return id
	}
	v := a.id.Load()
	if v == 0 {
		v = mint()
		if !a.id.CompareAndSwap(0, v) {
			v = a.id.Load()
		}
	}
	binary.BigEndian.PutUint64(id[:], v)
	return id
}

// HasID reports whether the unit holds its id yet, its span's or one ID drew, without drawing one.
func (a *Action) HasID() bool {
	return a != nil && a.id.Load() != 0
}

// mint draws a non-zero id. It must be unique, not secret: the OTel SDK's own
// span ids come from math/rand too.
func mint() uint64 {
	for {
		if v := rand.Uint64(); v != 0 { //#nosec G404 -- a log correlation id, not a secret
			return v
		}
	}
}
