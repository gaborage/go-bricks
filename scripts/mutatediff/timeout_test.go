package main

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestGremlinsTimeoutArgsPinsCoefficientAndFloor(t *testing.T) {
	cases := []struct {
		name  string
		floor time.Duration
		want  []string
	}{
		{name: "default_floor", floor: defaultCeilingFloor, want: []string{"--timeout-coefficient", "3", "--timeout-min", "30s"}},
		// The engine rejects a bare number, so a compound duration must stay a
		// time.ParseDuration string.
		{name: "custom_floor_over_a_minute", floor: 90 * time.Second, want: []string{"--timeout-coefficient", "3", "--timeout-min", "1m30s"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := gremlinsTimeoutArgs(tc.floor); !slices.Equal(got, tc.want) {
				t.Errorf("gremlinsTimeoutArgs(%s) = %v, want %v", tc.floor, got, tc.want)
			}
		})
	}
}

// TestCeilingCoversSuitePlusBuildHeadroom pins the invariant that makes
// max(c × suite, floor) ≥ suite + 20s hold for every suite: floor × (c−1)/c ≥ 20s.
func TestCeilingCoversSuitePlusBuildHeadroom(t *testing.T) {
	// Headroom for compiling and linking the mutated test binary.
	const buildHeadroom = 20 * time.Second
	if got := defaultCeilingFloor * (engineTimeoutCoefficient - 1) / engineTimeoutCoefficient; got < buildHeadroom {
		t.Errorf("floor × (c−1)/c = %s, want at least %s of build headroom", got, buildHeadroom)
	}
}

// assertFloorError checks that a rejected floor names the variable, the value
// and the minimum, so the operator can fix it from the message alone.
func assertFloorError(t *testing.T, raw string, got time.Duration, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("ceilingFloor() = %s, nil; want an error for %q", got, raw)
	}
	msg := err.Error()
	if !strings.Contains(msg, ceilingFloorEnv) || !strings.Contains(msg, strconv.Quote(raw)) ||
		!strings.Contains(msg, "at least "+defaultCeilingFloor.String()) {
		t.Errorf("error %q does not name the variable, the value %q and the minimum", msg, raw)
	}
}

func TestDescribeCeilingNamesTheRuleAndTheFloor(t *testing.T) {
	got := describeCeiling(45 * time.Second)
	want := "mutatediff: per-mutant ceiling max(3 x suite, 45s) — MUTATE_CEILING_FLOOR sets the floor"
	if got != want {
		t.Errorf("describeCeiling(45s) = %q, want %q", got, want)
	}
}

// TestCeilingFloorOnlyRaisesTheFloor pins that MUTATE_CEILING_FLOOR can raise
// the floor but never lower it below the invariant, and that a bad value stops
// the run instead of falling back in silence.
func TestCeilingFloorOnlyRaisesTheFloor(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{name: "unset", raw: "", want: defaultCeilingFloor},
		{name: "valid_above_the_minimum", raw: "45s", want: 45 * time.Second},
		{name: "exactly_the_minimum", raw: "30s", want: defaultCeilingFloor},
		{name: "below_the_minimum", raw: "10s", wantErr: true},
		{name: "unitless", raw: "45", wantErr: true},
		{name: "garbage", raw: "not-a-duration", wantErr: true},
		{name: "negative", raw: "-5s", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(ceilingFloorEnv, tc.raw)
			got, err := ceilingFloor()
			if tc.wantErr {
				assertFloorError(t, tc.raw, got, err)
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("ceilingFloor() = %s, %v; want %s, nil", got, err, tc.want)
			}
		})
	}
}

func TestWorkerArgsOnlyOverridesWhenAsked(t *testing.T) {
	if got := workerArgs(2); !slices.Equal(got, []string{workersFlag, "2"}) {
		t.Errorf("workerArgs(2) = %v, want [--workers 2]", got)
	}
	for _, n := range []int{0, -1} {
		if got := workerArgs(n); got != nil {
			t.Errorf("workerArgs(%d) = %v, want nil so .gremlins.yaml stays in charge", n, got)
		}
	}
}
