package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// gremlins derives each mutant's wall-clock ceiling as
// max(coverage_elapsed, 1s) × timeout-coefficient, raises it to --timeout-min,
// and enforces it with a hard deadline over the mutant's whole `go test`. Its
// coverage pass runs with -count=1, so coverage_elapsed is the real suite, and
// the engine timeout is max(3 × max(suite, 1s), floor).
//
// The floor carries the cost of compiling and linking the mutated test binary,
// which the suite time alone does not cover; without it the engine reports TIMED
// OUT for every mutant of a fast suite and the gate has nothing to judge. With
// coefficient c, floor × (c−1)/c ≥ 20s of build headroom is the invariant that
// makes max(c × suite, floor) ≥ suite + 20s hold for every suite (30s × 2/3 = 20s).
//
// These constants are the single source: both make targets pass the flags
// (`make mutate-baseline` through `mutatediff -timeout-args`) and .gremlins.yaml
// carries no timeout keys. MUTATE_CEILING_FLOOR can only RAISE the floor: below
// 30s the invariant breaks, so a lower value, or one without a unit, stops the
// run rather than silently thinning the build headroom. See
// wiki/testing.md#timeout-ceiling.
const (
	// engineTimeoutCoefficient multiplies the real suite time.
	engineTimeoutCoefficient = 3
	// defaultCeilingFloor is the minimum per-mutant ceiling; see the invariant
	// above.
	defaultCeilingFloor = 30 * time.Second
	// ceilingFloorEnv lets an operator raise the floor without a code change.
	ceilingFloorEnv = "MUTATE_CEILING_FLOOR"
	// coefficientFlag and timeoutMinFlag are the engine flags both make targets
	// pass. --timeout-min takes a duration with a unit; a bare number is rejected.
	coefficientFlag = "--timeout-coefficient"
	timeoutMinFlag  = "--timeout-min"
	// workersFlag caps concurrent `go test` processes.
	workersFlag = "--workers"
)

// ceilingFloor is the per-mutant ceiling floor for this run: the default, or a
// higher MUTATE_CEILING_FLOOR. A value that does not parse, or that would lower
// the floor below the default, is an error rather than a silent fallback.
func ceilingFloor() (time.Duration, error) {
	raw := os.Getenv(ceilingFloorEnv)
	if raw == "" {
		return defaultCeilingFloor, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < defaultCeilingFloor {
		return 0, fmt.Errorf("%s=%q: want a duration of at least %s (the build headroom the ceiling rule relies on), such as 45s",
			ceilingFloorEnv, raw, defaultCeilingFloor)
	}
	return d, nil
}

// gremlinsTimeoutArgs returns the engine flags that pin the ceiling rule.
func gremlinsTimeoutArgs(floor time.Duration) []string {
	return []string{coefficientFlag, strconv.Itoa(engineTimeoutCoefficient), timeoutMinFlag, floor.String()}
}

// describeCeiling is printed once per run so an overridden floor is visible in
// the transcript.
func describeCeiling(floor time.Duration) string {
	return fmt.Sprintf("mutatediff: per-mutant ceiling max(%d x suite, %s) — %s sets the floor",
		engineTimeoutCoefficient, floor, ceilingFloorEnv)
}

// workerArgs returns the engine's worker flag, or nothing when workers is 0 so
// .gremlins.yaml stays in charge. Each worker is a concurrent `go test`, which is
// the knob that matters on a laptop now that mutants run to completion.
func workerArgs(workers int) []string {
	if workers <= 0 {
		return nil
	}
	return []string{workersFlag, strconv.Itoa(workers)}
}
