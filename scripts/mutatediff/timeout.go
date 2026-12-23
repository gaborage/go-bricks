package main

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// gremlins derives the timeout of each mutant's tests from the time its package's
// tests took in the coverage pass: max(suite, 1s) × timeout-coefficient, raised
// to --timeout-min, which also replaces the engine's own 60s per-package floor.
// With the flags below that is max(3 × max(suite, 1s), floor). The coverage pass
// runs with -count=1, so it times the real suite.
//
// The timeout bounds the test run alone: building the mutated test binary gets
// the engine's --compile-allowance (2m) on top. The floor is there for a mutant
// of a fast suite that waits on a fixed delay before a test fails it.
//
// These constants are the single source: both make targets pass the flags
// (`make mutate-baseline` through `mutatediff -timeout-args`) and .gremlins.yaml
// carries no timeout keys. MUTATE_CEILING_FLOOR can only RAISE the floor: a
// lower value, or one without a unit, stops the run rather than silently trading
// verdicts for timeouts. See wiki/testing.md#timeout-ceiling.
const (
	// engineTimeoutCoefficient multiplies the real suite time.
	engineTimeoutCoefficient = 3
	// defaultCeilingFloor is the minimum per-mutant ceiling.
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
		return 0, fmt.Errorf("%s=%q: want a duration of at least %s (a lower floor times out mutants that wait on a fixed delay), such as 45s",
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
