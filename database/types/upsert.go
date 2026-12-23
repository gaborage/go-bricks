//revive:disable-next-line:var-naming // Package name "types" avoids circular imports.
package types

import (
	"fmt"
	"reflect"
)

// UpsertOption configures one BuildUpsert call. Build one with
// WithConflictPredicate; a BuildUpsert implementation reads the set through
// ResolveUpsertOptions.
type UpsertOption func(*UpsertOptions)

// UpsertOptions is the option set a BuildUpsert call resolved.
type UpsertOptions struct {
	conflictPredicate     Filter
	conflictPredicateSets int
}

// WithConflictPredicate gives the upsert's conflict target a predicate, so it
// can name a partial unique index: PostgreSQL renders it as
// ON CONFLICT (cols) WHERE <predicate>. Only a predicate that binds no value is
// accepted (Null, NotNull, And/Or/Not of those, an argument-free Raw); Oracle
// accepts only NotNull on the single conflict column and renders nothing for it
// (ADR-196).
func WithConflictPredicate(predicate Filter) UpsertOption {
	return func(o *UpsertOptions) {
		o.conflictPredicate = predicate
		o.conflictPredicateSets++
	}
}

// ResolveUpsertOptions applies opts and returns the resolved set. A nil option,
// a nil conflict predicate (a typed nil included), or the conflict predicate
// given more than once is refused with ErrUpsertInvalidOption;
// a nil conflict predicate matches ErrPredicateRequired too.
func ResolveUpsertOptions(opts ...UpsertOption) (UpsertOptions, error) {
	var resolved UpsertOptions
	for i, opt := range opts {
		if opt == nil {
			return UpsertOptions{}, fmt.Errorf("%w: option %d is nil", ErrUpsertInvalidOption, i+1)
		}
		opt(&resolved)
	}
	if resolved.conflictPredicateSets > 1 {
		return UpsertOptions{}, fmt.Errorf("%w: conflict predicate given %d times", ErrUpsertInvalidOption, resolved.conflictPredicateSets)
	}
	if resolved.conflictPredicateSets == 1 && resolved.conflictPredicate == nil {
		return UpsertOptions{}, fmt.Errorf("%w: conflict predicate is nil: %w", ErrUpsertInvalidOption, ErrPredicateRequired)
	}
	if isNilValue(resolved.conflictPredicate) {
		return UpsertOptions{}, fmt.Errorf("%w: conflict predicate is a nil %T: %w", ErrUpsertInvalidOption, resolved.conflictPredicate, ErrPredicateRequired)
	}
	return resolved, nil
}

// ConflictPredicate returns the conflict-target predicate, or nil when none was given.
func (o UpsertOptions) ConflictPredicate() Filter {
	return o.conflictPredicate
}

// isNilValue reports a typed nil of any nil-capable kind, whose own methods
// may dereference or call it.
func isNilValue(v any) bool {
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Func, reflect.Map, reflect.Slice, reflect.Chan:
		return r.IsNil()
	default:
		return false
	}
}
