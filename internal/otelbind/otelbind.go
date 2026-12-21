// Package otelbind holds package-level OpenTelemetry instruments bound to the
// global provider currently installed. A binding re-binds when a different
// provider has been installed since it last bound, so a second App in the same
// process exports through its own provider instead of the first App's, which is
// usually shut down by then.
//
// The steady state is one atomic load of the global provider and one of the
// binding: no lock and no allocation. Only a provider change takes the lock.
package otelbind

import (
	"sync"
	"sync/atomic"
	"unsafe"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Binding holds a value built from a provider P, rebuilt when the installed P
// changes. The value must be safe to read concurrently once built: a recorder
// reads one snapshot and uses only it. P is always an interface type: NewMeter
// and NewTracer are the only way to build a usable Binding.
type Binding[P, V any] struct {
	installed func() P
	build     func(P) V

	mu    sync.Mutex
	bound atomic.Pointer[bound[P, V]]
}

// bound pairs a value with the provider it was built from. Holding the provider
// keeps it reachable, so its address cannot be reused by a later provider while
// sameProvider still compares against it.
type bound[P, V any] struct {
	provider P
	value    V
}

// NewMeter binds instruments built from the named meter of the installed
// MeterProvider.
func NewMeter[V any](name string, build func(metric.Meter) V) *Binding[metric.MeterProvider, V] {
	return &Binding[metric.MeterProvider, V]{
		installed: otel.GetMeterProvider,
		build: func(mp metric.MeterProvider) V {
			return build(mp.Meter(name))
		},
	}
}

// NewTracer binds the named tracer of the installed TracerProvider.
func NewTracer(name string) *Binding[trace.TracerProvider, trace.Tracer] {
	return &Binding[trace.TracerProvider, trace.Tracer]{
		installed: otel.GetTracerProvider,
		build: func(tp trace.TracerProvider) trace.Tracer {
			return tp.Tracer(name)
		},
	}
}

// Get returns the value bound to the installed provider, binding it first when
// the provider changed since the last bind or nothing is bound yet.
func (b *Binding[P, V]) Get() V {
	p := b.installed()
	if cur := b.bound.Load(); cur != nil && sameProvider(cur.provider, p) {
		return cur.value
	}
	return b.rebind()
}

// Bound returns the value bound last, without checking the installed provider,
// and false when nothing has been bound yet. Recorders use Get; Bound is for one
// that must never bind itself and relies on another call to keep it current.
func (b *Binding[P, V]) Bound() (V, bool) {
	if cur := b.bound.Load(); cur != nil {
		return cur.value, true
	}
	var zero V
	return zero, false
}

// rebind builds once per provider change: callers that saw the same change
// queue on the mutex, and all but the first find the new binding already stored.
func (b *Binding[P, V]) rebind() V {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := b.installed()
	if cur := b.bound.Load(); cur != nil && sameProvider(cur.provider, p) {
		return cur.value
	}
	v := b.build(p)
	b.bound.Store(&bound[P, V]{provider: p, value: v})
	return v
}

// sameProvider reports whether a and b hold the same provider. It compares the
// interface words instead of using ==, which panics when the dynamic type is not
// comparable. otel stores the provider it is given once per Set call and hands
// back that same interface value on every Get, so equal words mean no Set
// happened in between; a value that is not pointer-shaped is boxed once per Set,
// so setting it again reads as a change and costs one rebind.
func sameProvider(a, b any) bool {
	return *(*[2]unsafe.Pointer)(unsafe.Pointer(&a)) == *(*[2]unsafe.Pointer)(unsafe.Pointer(&b))
}
