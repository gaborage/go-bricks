package app

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"

	"github.com/gaborage/go-bricks/config"
)

// depsBaseline is what every module was handed: the ModuleDeps fields and one fingerprint per
// config section. Comparing it with the live values tells whether a module wrote to either.
type depsBaseline struct {
	deps     ModuleDeps
	sections map[string]config.SectionFingerprint
}

func newDepsBaseline(deps *ModuleDeps) (*depsBaseline, error) {
	sections, err := deps.Config.SectionFingerprints()
	if err != nil {
		return nil, fmt.Errorf("module registry: %w", err)
	}
	return &depsBaseline{deps: *deps, sections: sections}, nil
}

// check refuses any difference between the baseline and deps. The error names the ModuleDeps
// fields and config sections that differ, and the checkpoint `at` which that was seen, never a
// value. The func fields are not compared: Go cannot tell two method values or two closures of
// one literal apart (ADR-205).
func (b *depsBaseline) check(deps *ModuleDeps, at string) error {
	changed := changedDepsFields(&b.deps, deps)
	if b.deps.Config == deps.Config {
		sections, err := deps.Config.SectionFingerprints()
		if err != nil {
			return fmt.Errorf("module registry: %s: %w", at, err)
		}
		for _, key := range slices.Sorted(maps.Keys(sections)) {
			if sections[key] != b.sections[key] {
				changed = append(changed, fmt.Sprintf("config section %q", key))
			}
		}
	}
	if len(changed) == 0 {
		return nil
	}
	return fmt.Errorf("module registry: shared dependencies changed: %s, detected %s; "+
		"modules must not write to ModuleDeps or its Config", strings.Join(changed, ", "), at)
}

func changedDepsFields(before, after *ModuleDeps) []string {
	was, is := reflect.ValueOf(before).Elem(), reflect.ValueOf(after).Elem()
	var changed []string
	for i := range was.NumField() {
		if field := was.Type().Field(i); !sameDependency(was.Field(i), is.Field(i)) {
			changed = append(changed, "ModuleDeps."+field.Name)
		}
	}
	return changed
}

// sameDependency compares one ModuleDeps field. An interface is the same when its dynamic type
// is and its value is ==, which is identity for a pointer; a value that cannot be compared
// matches on type alone. A func always matches.
func sameDependency(was, is reflect.Value) bool {
	if was.Kind() == reflect.Interface {
		was, is = was.Elem(), is.Elem()
	}
	if !was.IsValid() || !is.IsValid() {
		return was.IsValid() == is.IsValid()
	}
	if was.Type() != is.Type() {
		return false
	}
	return !was.Comparable() || !is.Comparable() || was.Equal(is)
}
