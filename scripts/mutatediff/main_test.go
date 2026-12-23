package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testMergeBase stands in for the merge-base sha run computes.
const testMergeBase = "0123456789abcdef0123456789abcdef01234567"

func TestRunNoOpDiffExitsCleanWithoutEngine(t *testing.T) {
	isolateSandbox(t)
	committedModule(t)
	t.Setenv(ceilingFloorEnv, "")
	var buf bytes.Buffer
	if got := run(t.Context(), "false", "HEAD", throttle{}, false, &buf); got != 0 {
		t.Fatalf("run = %d, want 0; output: %s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "no mutatable changes") {
		t.Fatalf("missing no-op message, got: %s", buf.String())
	}
}

func TestReportWarningsDistinguishesTimeoutsFromUncovered(t *testing.T) {
	var buf bytes.Buffer
	got := reportWarnings([]mutantVerdict{
		{File: "observability/logs.go", Line: 27, Operator: "CONDITIONALS_NEGATION", Status: statusTimedOut},
		{File: "observability/logs.go", Line: 33, Operator: "ARITHMETIC_BASE", Status: statusNotCovered},
		{File: "messaging/client.go", Line: 91, Operator: "CONDITIONALS_BOUNDARY", Status: statusRunTimedOut},
	}, &buf)
	if got != 2 {
		t.Errorf("timedOut = %d, want 2", got)
	}
	out := buf.String()
	if !strings.Contains(out, "WARN TIMED OUT (") || !strings.Contains(out, "WARN RUN TIMED OUT (") || !strings.Contains(out, "indeterminate") {
		t.Errorf("timeouts must read as indeterminate, got: %s", out)
	}
	if !strings.Contains(out, "WARN not covered: observability/logs.go:33") {
		t.Errorf("uncovered mutant lost its own message, got: %s", out)
	}
}

// TestReportVerdictFailsVacuousBeforeSurvivors pins the ordering: with nothing
// judged, an empty failure list carries no information, so the vacuous packages
// come first — and a survivor in another package is still listed after them, so
// one re-run surfaces both.
func TestReportVerdictFailsVacuousBeforeSurvivors(t *testing.T) {
	var buf bytes.Buffer
	code := reportVerdict(&verdictSet{
		warnings: []mutantVerdict{{File: "observability/logs.go", Line: 27, Status: statusTimedOut}},
		failures: []mutantVerdict{{File: "config/injection.go", Line: 27, Operator: "CONDITIONALS_NEGATION", Status: statusLived}},
		unjudged: []unjudgedPkg{{pkg: "./observability", timedOut: 1}},
	}, &buf)
	if code != 1 {
		t.Errorf("reportVerdict = %d, want 1 for a vacuous package", code)
	}
	out := buf.String()
	unjudgedAt := strings.Index(out, "no verdict for these packages")
	survivorsAt := strings.Index(out, "FAIL surviving mutants on changed lines:\n  config/injection.go:27 CONDITIONALS_NEGATION\n")
	if unjudgedAt < 0 || survivorsAt < 0 || unjudgedAt > survivorsAt {
		t.Errorf("want the vacuous packages, then the survivor in another package; got: %s", out)
	}
	if strings.Contains(buf.String(), "all mutants on changed lines killed") {
		t.Error("must not claim a clean sweep")
	}
}

func TestReportVerdictCleanSweepOnlyWhenFullyJudged(t *testing.T) {
	var clean, withTimeout bytes.Buffer
	if code := reportVerdict(&verdictSet{decided: 1}, &clean); code != 0 {
		t.Errorf("reportVerdict = %d, want 0", code)
	}
	if !strings.Contains(clean.String(), "all mutants on changed lines killed") {
		t.Errorf("want the clean-sweep line, got: %s", clean.String())
	}
	// A timeout without a vacuous package still passes, but not as a clean sweep.
	code := reportVerdict(&verdictSet{decided: 1, warnings: []mutantVerdict{{File: "a.go", Line: 1, Status: statusTimedOut}}}, &withTimeout)
	if code != 0 {
		t.Errorf("reportVerdict = %d, want 0 (a timeout alone must not block)", code)
	}
	if strings.Contains(withTimeout.String(), "all mutants on changed lines killed") {
		t.Errorf("must not claim a clean sweep with a timeout outstanding, got: %s", withTimeout.String())
	}
}

// TestReportVerdictClosesOnlyOnKillsTheRunSaw: the clean-sweep line needs a
// kill this run judged; a run of cache hits and skips, or of uncovered mutants
// alone, says that nothing was judged.
func TestReportVerdictClosesOnlyOnKillsTheRunSaw(t *testing.T) {
	uncovered := []mutantVerdict{{File: "a.go", Line: 1, Status: statusNotCovered}, {File: "a.go", Line: 2, Status: statusNotCovered}}
	for _, tc := range []struct {
		name string
		v    verdictSet
		want string
	}{
		{name: "killed", v: verdictSet{decided: 3}, want: "mutatediff: all mutants on changed lines killed\n"},
		{name: "killed_and_not_covered", v: verdictSet{decided: 1, warnings: uncovered}, want: "mutatediff: all mutants on changed lines killed, 2 not covered\n"},
		{name: "not_covered_only", v: verdictSet{warnings: uncovered}, want: "mutatediff: no mutant on a changed line was run, 2 not covered\n"},
		{name: "nothing_judged", v: verdictSet{}, want: "mutatediff: no mutant on a changed line was judged in this run\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			assert.Equal(t, 0, reportVerdict(&tc.v, &buf))
			lines := strings.SplitAfter(buf.String(), "\n")
			assert.Equal(t, tc.want, lines[len(lines)-2], "closing line of %q", buf.String())
		})
	}
}

// TestReportVerdictNoViablePackageIsNotACleanSweep: a package in which no mutant
// compiled passes, but nothing in it was tested, so the closing line says so —
// alongside the timeout line when both are outstanding.
func TestReportVerdictNoViablePackageIsNotACleanSweep(t *testing.T) {
	cases := []struct {
		name     string
		v        verdictSet
		wantLine []string
	}{
		{
			name:     "no_viable_only",
			v:        verdictSet{decided: 1, noViablePkgs: 1},
			wantLine: []string{"but 1 package(s) produced no viable mutant"},
		},
		{
			name:     "every_mutant_timed_out",
			v:        verdictSet{decided: 1, allTimedOutPkgs: 1},
			wantLine: []string{"but 1 package(s) decided no mutant on the changed lines (some timed out, none was killed or survived)"},
		},
		{
			name: "no_viable_and_timed_out",
			v:    verdictSet{decided: 1, noViablePkgs: 2, warnings: []mutantVerdict{{File: "a.go", Line: 1, Status: statusTimedOut}}},
			wantLine: []string{
				"but 2 package(s) produced no viable mutant",
				"but 1 timed out without a verdict",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			assert.Equal(t, 0, reportVerdict(&tc.v, &buf))
			got := buf.String()
			for _, want := range tc.wantLine {
				assert.Contains(t, got, want)
			}
			assert.Equal(t, len(tc.wantLine), strings.Count(got, "no surviving mutants on changed lines, but"), "outstanding-work lines in %q", got)
			assert.NotContains(t, got, "all mutants on changed lines killed", "must not claim a clean sweep")
		})
	}
}

func TestReportVerdictErroredMutantsBlock(t *testing.T) {
	const (
		survivorsBlock = "FAIL surviving mutants on changed lines:"
		erroredBlock   = "FAIL mutants on changed lines the engine could not run to a verdict (ERRORED):"
	)
	lived := mutantVerdict{File: "a.go", Line: 1, Operator: "CONDITIONALS_NEGATION", Status: statusLived}
	errored := mutantVerdict{File: "b.go", Line: 2, Operator: "ARITHMETIC_BASE", Status: statusErrored}
	cases := []struct {
		name          string
		failures      []mutantVerdict
		wantSurvivors bool
	}{
		{name: "errored_only", failures: []mutantVerdict{errored}, wantSurvivors: false},
		{name: "survivors_and_errored", failures: []mutantVerdict{lived, errored}, wantSurvivors: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if code := reportVerdict(&verdictSet{failures: tc.failures}, &buf); code != 1 {
				t.Errorf("reportVerdict = %d, want 1", code)
			}
			out := buf.String()
			// The errored mutant is listed after its own header, never under the survivors'.
			if !strings.Contains(out, erroredBlock+"\n  b.go:2 ARITHMETIC_BASE\n"+erroredHint+"\n") {
				t.Errorf("missing the errored block with its hint, got: %s", out)
			}
			if got := strings.Contains(out, survivorsBlock); got != tc.wantSurvivors {
				t.Errorf("survivors block printed = %v, want %v; got: %s", got, tc.wantSurvivors, out)
			}
			if n := strings.Count(out, erroredHint); n != 1 {
				t.Errorf("stderr hint printed %d times, want 1; got: %s", n, out)
			}
		})
	}
}

func TestReportVerdictUnjudgedHintMatchesCause(t *testing.T) {
	const ceilingHint = "raise " + ceilingFloorEnv + " above it"
	erroredFailure := []mutantVerdict{{File: "a/a.go", Line: 1, Operator: "X", Status: statusErrored}}
	cases := []struct {
		name        string
		unjudged    []unjudgedPkg
		failures    []mutantVerdict
		wantCeiling bool
		wantStderr  int // times the stderr hint is printed
	}{
		{name: "timeouts_only", unjudged: []unjudgedPkg{{pkg: "./a", timedOut: 3}}, wantCeiling: true},
		{name: "errored_only", unjudged: []unjudgedPkg{{pkg: "./a", errored: 2}}, wantStderr: 1},
		{name: "both_in_one_package", unjudged: []unjudgedPkg{{pkg: "./a", timedOut: 1, errored: 1}}, wantCeiling: true, wantStderr: 1},
		{name: "both_across_packages", unjudged: []unjudgedPkg{{pkg: "./a", timedOut: 1}, {pkg: "./b", errored: 1}}, wantCeiling: true, wantStderr: 1},
		// The unjudged package's ERRORED mutants on changed lines are failures too:
		// the hint is still printed once.
		{name: "errored_package_with_errored_failures", unjudged: []unjudgedPkg{{pkg: "./a", errored: 1}}, failures: erroredFailure, wantStderr: 1},
		{name: "timeouts_package_with_errored_failures", unjudged: []unjudgedPkg{{pkg: "./a", timedOut: 1}}, failures: erroredFailure, wantCeiling: true, wantStderr: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			v := verdictSet{unjudged: tc.unjudged, failures: tc.failures, floor: 45 * time.Second}
			if code := reportVerdict(&v, &buf); code != 1 {
				t.Errorf("reportVerdict = %d, want 1", code)
			}
			out := buf.String()
			if got := strings.Contains(out, ceilingHint); got != tc.wantCeiling {
				t.Errorf("ceiling hint printed = %v, want %v; got: %s", got, tc.wantCeiling, out)
			}
			// The hint names the floor the run used, not a re-read of the environment.
			if tc.wantCeiling && !strings.Contains(out, "the ceiling is max(3 x suite, 45s)") {
				t.Errorf("ceiling hint does not name the run's floor; got: %s", out)
			}
			if got := strings.Count(out, erroredHint); got != tc.wantStderr {
				t.Errorf("stderr hint printed %d times, want %d; got: %s", got, tc.wantStderr, out)
			}
		})
	}
}

func TestPkgVerdictClassifiesTheJudgedMutants(t *testing.T) {
	cases := []struct {
		name      string
		judged    []string // statuses of the mutants on changed lines
		wantClass pkgClass
		wantLog   string
	}{
		{
			name:      "no_viable",
			judged:    []string{statusNotViable, statusNotViable},
			wantClass: pkgNoViable,
			wantLog:   "WARN ./pkg: no mutant on the changed lines compiled (2 NOT VIABLE) — nothing was decided\n",
		},
		{
			name:      "vacuous",
			judged:    []string{statusTimedOut, statusErrored, statusErrored},
			wantClass: pkgVacuous,
			wantLog:   "mutatediff: ./pkg produced 1 timed-out and 2 errored mutants and zero verdicts\n",
		},
		{
			name:      "timed_out",
			judged:    []string{statusTimedOut, statusNotCovered, statusNotViable},
			wantClass: pkgTimedOut,
			wantLog:   "WARN ./pkg: no mutant on the changed lines was decided (1 timed out)\n",
		},
		{name: "judged", judged: []string{statusKilled, statusNotViable}, wantClass: pkgJudged},
		{name: "nothing_judged", wantClass: pkgJudged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var ms []mutantVerdict
			for i, st := range tc.judged {
				ms = append(ms, mutantVerdict{File: "pkg/a.go", Line: i + 1, Status: st})
			}
			tally := tallyOf(ms)
			var buf bytes.Buffer
			class := pkgVerdict("./pkg", tally, &buf)
			if class != tc.wantClass {
				t.Errorf("class = %v, want %v", class, tc.wantClass)
			}
			if buf.String() != tc.wantLog {
				t.Errorf("log = %q, want %q", buf.String(), tc.wantLog)
			}
		})
	}
}

// TestVerdictSetRecordCachesOnlyJudgedCleanPackages is the store decision
// mutateAll makes per package: a no-viable or vacuous package is never cached,
// and is carried into the verdict instead.
func TestVerdictSetRecordCachesOnlyJudgedCleanPackages(t *testing.T) {
	warn := []mutantVerdict{{File: "a.go", Line: 1, Status: statusTimedOut}}
	fail := []mutantVerdict{{File: "a.go", Line: 1, Status: statusErrored}}
	cases := []struct {
		name         string
		failures     []mutantVerdict
		warnings     []mutantVerdict
		class        pkgClass
		wantStore    bool
		wantNoViable int
		wantTimedOut int
		wantUnjudged []unjudgedPkg
	}{
		{name: "judged_clean", class: pkgJudged, wantStore: true},
		{name: "judged_with_warning", warnings: warn, class: pkgJudged},
		{name: "judged_with_failure", failures: fail, class: pkgJudged},
		{name: "no_viable", class: pkgNoViable, wantNoViable: 1},
		{name: "every_mutant_timed_out", class: pkgTimedOut, wantTimedOut: 1},
		{name: "vacuous", class: pkgVacuous, wantUnjudged: []unjudgedPkg{{pkg: "./pkg", timedOut: 1, errored: 2}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var v verdictSet
			got := v.record("./pkg", tc.failures, tc.warnings, tc.class, reportTally{timedOut: 1, errored: 2})
			assert.Equal(t, tc.wantStore, got, "record")
			assert.Equal(t, tc.wantNoViable, v.noViablePkgs, "noViablePkgs")
			assert.Equal(t, tc.wantTimedOut, v.allTimedOutPkgs, "allTimedOutPkgs")
			assert.Equal(t, tc.wantUnjudged, v.unjudged, "unjudged")
			assert.Len(t, v.failures, len(tc.failures), "record dropped failures")
			assert.Len(t, v.warnings, len(tc.warnings), "record dropped warnings")
		})
	}
}

// TestRunBadCeilingFloorFailsBeforeAnyWork pins that a floor error stops the
// run with exit 2 before the diff is read: on a no-op diff the run would
// otherwise exit 0, so a check placed after that return would let it through.
func TestRunBadCeilingFloorFailsBeforeAnyWork(t *testing.T) {
	isolateSandbox(t)
	isolateGit(t)
	committedModule(t)
	t.Setenv(ceilingFloorEnv, "10s")
	var buf bytes.Buffer
	if got := run(t.Context(), "false", "HEAD", throttle{}, false, &buf); got != 2 {
		t.Fatalf("run = %d, want 2 for a floor below the minimum; output: %s", got, buf.String())
	}
	if buf.Len() != 0 {
		t.Errorf("run printed %q before failing, want nothing", buf.String())
	}
}

func TestRunBlankEngineFailsFast(t *testing.T) {
	isolateSandbox(t)
	isolateGit(t)
	committedModule(t)
	t.Setenv(ceilingFloorEnv, "")
	var buf bytes.Buffer
	if got := run(t.Context(), "   ", "HEAD", throttle{}, false, &buf); got != 2 {
		t.Fatalf("run = %d, want 2 for whitespace-only engine", got)
	}
}

// TestRunNoOpDiffLeavesEnvironmentAlone pins the ordering: the budget is applied
// only once there is work, so a no-op gate does not mutate the caller's GOFLAGS.
func TestRunNoOpDiffLeavesEnvironmentAlone(t *testing.T) {
	isolateSandbox(t)
	committedModule(t)
	t.Setenv(ceilingFloorEnv, "")
	t.Setenv("GOFLAGS", "-mod=mod")
	t.Setenv("GOMAXPROCS", "sentinel")
	var buf bytes.Buffer
	if got := run(t.Context(), "false", "HEAD", throttle{cpu: 4, workers: 2}, false, &buf); got != 0 {
		t.Fatalf("run = %d, want 0; output: %s", got, buf.String())
	}
	if got := os.Getenv("GOFLAGS"); got != "-mod=mod" {
		t.Errorf("GOFLAGS = %q, want it untouched by a no-op run", got)
	}
	// Both, not just GOFLAGS: applyBudget writes two variables, so asserting one
	// leaves a hoisted budget half-detectable.
	if got := os.Getenv("GOMAXPROCS"); got != "sentinel" {
		t.Errorf("GOMAXPROCS = %q, want it untouched by a no-op run", got)
	}
}

// TestMutatePackageFailsWithoutAReport: from v0.9.0 the engine writes a report
// for every run, so a zero exit without one tested nothing and must not pass.
// `true` reproduces that shape.
func TestMutatePackageFailsWithoutAReport(t *testing.T) {
	var buf bytes.Buffer
	res, err := mutatePackage(t.Context(), []string{"true"}, "./internal/testutil",
		t.TempDir(), map[string][]lineRange{}, engineFlags(defaultCeilingFloor, 1, testMergeBase), &buf)
	if err == nil || !strings.Contains(err.Error(), "no report for ./internal/testutil") {
		t.Fatalf("err = %v, want a missing-report failure", err)
	}
	if res.ran {
		t.Error("ran = true, want false when no mutants were executed")
	}
}

// TestMutatePackageSkipsAnEmptyReport pins the engine's report for a package
// with no mutants, such as a constants-only one.
func TestMutatePackageSkipsAnEmptyReport(t *testing.T) {
	t.Setenv(helperReportEnv, `{"schema_version":1,"mutants_total":0,"files":[]}`)
	var buf bytes.Buffer
	res, err := mutatePackage(t.Context(), helperEngine(t, "touch"), "./internal/testutil",
		t.TempDir(), map[string][]lineRange{}, engineFlags(defaultCeilingFloor, 1, testMergeBase), &buf)
	if err != nil {
		t.Fatalf("mutatePackage: %v", err)
	}
	if res.ran {
		t.Error("ran = true, want false when no mutants were executed")
	}
	if !strings.Contains(buf.String(), "./internal/testutil has no mutants on changed lines, skipping") {
		t.Errorf("skip not reported, output: %q", buf.String())
	}
}

// TestMutatePackageUnavailableEngineStaysFatal: a gate whose engine cannot start
// has verified nothing.
func TestMutatePackageUnavailableEngineStaysFatal(t *testing.T) {
	var buf bytes.Buffer
	missing := filepath.Join(t.TempDir(), "no-such-engine")
	res, err := mutatePackage(t.Context(), []string{missing}, "./scripts/mutatediff",
		t.TempDir(), map[string][]lineRange{}, engineFlags(defaultCeilingFloor, 1, testMergeBase), &buf)
	if err == nil {
		t.Fatal("want an error from an engine binary that does not exist")
	}
	if res.ran {
		t.Error("ran = true, want false when the engine never started")
	}
	if strings.Contains(buf.String(), "skipping") {
		t.Errorf("dead engine reported as a skip, output: %q", buf.String())
	}
}

// TestMutatePackageReportsFailureAsNotRun pins the signal the cooldown depends
// on: a package whose engine never executed mutants generated no load, so the
// caller must be able to tell it apart from a package that ran.
func TestMutatePackageReportsFailureAsNotRun(t *testing.T) {
	var buf bytes.Buffer
	// An engine that cannot run at all fails before any verdict; the point here is
	// only that the result carries a ran flag the caller can branch on.
	res, err := mutatePackage(t.Context(), []string{"false"}, "./scripts/mutatediff",
		t.TempDir(), map[string][]lineRange{}, engineFlags(defaultCeilingFloor, 1, testMergeBase), &buf)
	if err == nil {
		t.Fatal("want an error from an engine that cannot produce a report")
	}
	if res.ran {
		t.Error("ran = true, want false when the engine never executed mutants")
	}
}

func TestRunEngineJudgesNoVerdictReportOnNonZeroExit(t *testing.T) {
	for _, rep := range []string{reportOf(statusErrored), reportOf(statusSkipped, statusTimedOut)} {
		reportPath := filepath.Join(t.TempDir(), "r.json")
		if err := os.WriteFile(reportPath, []byte(rep), 0o600); err != nil {
			t.Fatal(err)
		}
		var buf bytes.Buffer
		got, err := runEngine(t.Context(), []string{"false"}, "./pkg", reportPath, nil, &buf)
		if err != nil {
			t.Fatalf("runEngine: %v", err)
		}
		if string(got) != rep {
			t.Errorf("report = %q, want %q", got, rep)
		}
		if !strings.Contains(buf.String(), "no verdict in its report") {
			t.Errorf("missing no-verdict notice, output: %q", buf.String())
		}
	}
}

func TestRunEngineNonZeroExitStaysFatal(t *testing.T) {
	cases := []struct {
		name   string
		report string // empty: no report file
	}{
		{name: "report_with_killed", report: reportOf(statusTimedOut, statusKilled)},
		{name: "report_with_lived", report: reportOf(statusLived)},
		{name: "unparsable_report", report: `{nope`},
		{name: "no_report", report: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reportPath := filepath.Join(t.TempDir(), "r.json")
			if tc.report != "" {
				if err := os.WriteFile(reportPath, []byte(tc.report), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var buf bytes.Buffer
			_, err := runEngine(t.Context(), []string{"false"}, "./pkg", reportPath, nil, &buf)
			if err == nil || !strings.Contains(err.Error(), "engine failed") {
				t.Fatalf("err = %v, want an engine failure", err)
			}
		})
	}
}

// TestRunEngineStartFailureStaysFatal: an engine that never started did not
// write the report sitting at reportPath, so a no-verdict file there must not
// turn the failure into a judged run.
func TestRunEngineStartFailureStaysFatal(t *testing.T) {
	reportPath := filepath.Join(t.TempDir(), "r.json")
	if err := os.WriteFile(reportPath, []byte(reportOf(statusTimedOut)), 0o600); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "no-such-engine")
	var buf bytes.Buffer
	if _, err := runEngine(t.Context(), []string{missing}, "./pkg", reportPath, nil, &buf); err == nil || !strings.Contains(err.Error(), "engine failed") {
		t.Fatalf("err = %v, want an engine failure for an engine that did not start", err)
	}
}

// TestEngineFlagsCarryTheFloorAndTheDiff pins that the gate's run carries the
// ceiling rule and the diff, and the worker flag only when one was asked for.
func TestEngineFlagsCarryTheFloorAndTheDiff(t *testing.T) {
	floor := 45 * time.Second
	got := engineFlags(floor, 2, testMergeBase)
	want := []string{coefficientFlag, "3", timeoutMinFlag, "45s", diffFlag, testMergeBase, workersFlag, "2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("engineFlags(45s, 2) = %v, want %v", got, want)
	}
	want = append(gremlinsTimeoutArgs(floor), diffFlag, testMergeBase)
	if got := engineFlags(floor, 0, testMergeBase); !reflect.DeepEqual(got, want) {
		t.Errorf("engineFlags(45s, 0) = %v, want exactly %v", got, want)
	}
}

// clearGremlinsEnv unsets whatever GREMLINS_* variables the developer
// exported; t.Setenv restores them after the test.
func clearGremlinsEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, value, _ := strings.Cut(kv, "="); isGremlinsEnvName(name) {
			t.Setenv(name, value)
			if err := os.Unsetenv(name); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestUnsetGremlinsEnvClearsOnlyGremlinsVariables(t *testing.T) {
	clearGremlinsEnv(t)
	set := map[string]string{
		"GREMLINS_VERSION":         "v9", // the Makefile's own knobs, not engine settings
		"GREMLINS_CMD":             "go run x",
		"GREMLINS_DIR":             "/x",
		"GREMLINS_BIN":             "/x/gremlins",
		"GREMLINS_UNLEASH_WORKERS": "4",
		"GREMLINS_UNLEASH":         "1", // a parent key would shadow every child key
		"gremlins_mutants":         "1", // read on Windows, whose names ignore case
		"GREMLINSX":                "1",
		"MY_GREMLINS_VAR":          "1",
	}
	for k, v := range set {
		t.Setenv(k, v)
	}
	var buf bytes.Buffer
	if err := unsetGremlinsEnv(&buf); err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"GREMLINS_UNLEASH_WORKERS", "GREMLINS_UNLEASH", "gremlins_mutants"} {
		if _, ok := os.LookupEnv(gone); ok {
			t.Errorf("%s survived", gone)
		}
	}
	for _, kept := range []string{"GREMLINS_VERSION", "GREMLINS_CMD", "GREMLINS_DIR", "GREMLINS_BIN", "GREMLINSX", "MY_GREMLINS_VAR"} {
		if _, ok := os.LookupEnv(kept); !ok {
			t.Errorf("%s was unset", kept)
		}
	}
	want := "mutatediff: ignoring GREMLINS_* environment variables: GREMLINS_UNLEASH, GREMLINS_UNLEASH_WORKERS, gremlins_mutants\n"
	if buf.String() != want {
		t.Errorf("notice = %q, want %q", buf.String(), want)
	}
	buf.Reset()
	if err := unsetGremlinsEnv(&buf); err != nil || buf.Len() != 0 {
		t.Errorf("with nothing to unset: err = %v, output %q, want neither", err, buf.String())
	}
}

func TestWithEngineConfigPinsTheRepositoryConfig(t *testing.T) {
	root := filepath.Join("r", "repo")
	engine := []string{"go", "run", "example.com/engine@v1"}
	got := withEngineConfig(engine, root)
	want := []string{"go", "run", "example.com/engine@v1", "--config=" + filepath.Join(root, ".gremlins.yaml")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("withEngineConfig = %v, want %v", got, want)
	}
	if len(engine) != 3 {
		t.Errorf("withEngineConfig changed its input: %v", engine)
	}
}

func TestReportPathForIsInjectiveAndContained(t *testing.T) {
	dir := filepath.Join("r", "reports")
	if reportPathFor("./a/b", dir) == reportPathFor("./a-b", dir) {
		t.Errorf("./a/b and ./a-b share %s", reportPathFor("./a/b", dir))
	}
	for _, pkg := range []string{"./a/b", "./a-b", ".", "./..", "./../x", `./..\x`, "./a/../../x"} {
		if got := reportPathFor(pkg, dir); filepath.Dir(got) != dir {
			t.Errorf("reportPathFor(%q) = %s, want a file directly inside %s", pkg, got, dir)
		}
	}
}

// TestReportVerdictOfAnIncompleteRunNeverCloses: a run that stopped early lists
// what it judged but never prints a summary line, clean or otherwise.
func TestReportVerdictOfAnIncompleteRunNeverCloses(t *testing.T) {
	for _, v := range []verdictSet{
		{incomplete: true},
		{incomplete: true, noViablePkgs: 1, warnings: []mutantVerdict{{File: "a.go", Line: 1, Status: statusTimedOut}}},
	} {
		var buf bytes.Buffer
		reportVerdict(&v, &buf)
		if strings.Contains(buf.String(), "mutatediff:") {
			t.Errorf("incomplete run printed a summary line: %q", buf.String())
		}
	}
}

// TestFakeEngineRejectsAnUnknownMode: a mistyped mode must fail, not pass a
// test as a package the engine skipped.
func TestFakeEngineRejectsAnUnknownMode(t *testing.T) {
	var buf bytes.Buffer
	_, err := runEngine(t.Context(), helperEngine(t, "no-such-mode"), "./pkg", filepath.Join(t.TempDir(), "r.json"), nil, &buf)
	if err == nil || !strings.Contains(err.Error(), "engine failed") {
		t.Errorf("err = %v, want an engine failure", err)
	}
}

// TestMutateAllRunsTheEngineOncePerPackageWithTheDiff: one engine run per
// package, narrowed to the merge-base by --diff, and no dry run.
func TestMutateAllRunsTheEngineOncePerPackageWithTheDiff(t *testing.T) {
	f := newCacheFixture(t)
	engine := helperEngine(t, "touch")
	t.Setenv(helperReportEnv, appReport(statusKilled))
	argsFile := filepath.Join(t.TempDir(), "args")
	t.Setenv(helperArgsEnv, argsFile)
	var out bytes.Buffer
	gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: f.changed, engineFlags: engineFlags(defaultCeilingFloor, 1, testMergeBase), fp: f.fp, cache: f.cache, out: &out}

	v, err := gr.mutateAll(t.Context(), []string{appPkg, "./lib"})
	require.NoError(t, err, "output: %s", out.String())
	assert.Empty(t, v.failures)
	raw, err := os.ReadFile(argsFile) // #nosec G304 -- test-owned temp path
	require.NoError(t, err)
	calls := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Len(t, calls, 2, "one engine run per package")
	for _, call := range calls {
		assert.Contains(t, call, " "+diffFlag+" "+testMergeBase+" ")
		assert.NotContains(t, call, "--dry-run")
	}
	assert.Contains(t, out.String(), "mutatediff: mutating ./app\nmutatediff: ./app has 1 mutants on changed lines\n")
	assert.Contains(t, out.String(), "mutatediff: mutating ./lib\nmutatediff: ./lib has no mutants on changed lines, skipping\n")
}

// TestMutatePackageFailsWhenTheEngineSkipsAChangedLine: SKIPPED on a changed
// line means the engine's diff and the gate's disagree; SKIPPED anywhere else is
// the narrowing working.
func TestMutatePackageFailsWhenTheEngineSkipsAChangedLine(t *testing.T) {
	changed := map[string][]lineRange{"pkg/a.go": {{Start: 1, End: 2}}}
	cases := []struct {
		name    string
		report  string
		wantErr string
	}{
		{
			name:   "skipped_on_a_changed_line",
			report: reportOf(statusSkipped, statusKilled),
			wantErr: "judge report for ./pkg: the engine skipped a mutant on a changed line (pkg/a.go:1): " +
				"a //nomutant directive suppresses it, the engine was interrupted, or its diff disagrees with the gate's (a diff.external in git config does this)",
		},
		{name: "skipped_off_the_changed_lines", report: reportOf(statusKilled, statusSkipped, statusSkipped)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			engine := helperEngine(t, "touch")
			t.Setenv(helperReportEnv, tc.report)
			var out bytes.Buffer
			res, err := mutatePackage(t.Context(), engine, "./pkg", t.TempDir(), changed, nil, &out)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				assert.False(t, res.ran)
				return
			}
			require.NoError(t, err)
			assert.True(t, res.ran)
			assert.Empty(t, res.failures)
			assert.Empty(t, res.warnings)
		})
	}
}

// TestMutateAllSkipsAPackageWithNoMutantsOnChangedLines: the engine may decide
// mutants outside the gate's lines (a survivor here), but with none on them the
// package is skipped: no verdict and no cooldown, and cached as a clean pass.
func TestMutateAllSkipsAPackageWithNoMutantsOnChangedLines(t *testing.T) {
	f := newCacheFixture(t)
	engine := helperEngine(t, "touch")
	t.Setenv(helperReportEnv, reportAt("app.go", 20, statusSkipped, statusLived, statusTimedOut))
	cooled := 0
	th := throttle{cooldown: time.Minute, sleep: func(context.Context, time.Duration) error {
		cooled++
		return nil
	}}
	var out bytes.Buffer
	gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: f.changed, th: th, fp: f.fp, cache: f.cache, out: &out}

	v, err := gr.mutateAll(t.Context(), []string{appPkg, "./lib"})
	require.NoError(t, err, "output: %s", out.String())
	assert.Contains(t, out.String(), "mutatediff: ./app has no mutants on changed lines, skipping\n")
	assert.Zero(t, cooled, "a skipped package costs no cooldown")
	assert.Equal(t, verdictSet{}, v, "a skipped package records no verdict")
	f.reload(t)
	assert.True(t, f.cache.hit(appPkg, f.key(t), f.changed), "the skip is stored as a clean pass")
}

// TestMutateAllVerdictPerPackageShape runs one package through the gate and
// its closing verdict. A package whose only decided mutants timed out warns and
// is never cached or called clean, while ERRORED still blocks.
func TestMutateAllVerdictPerPackageShape(t *testing.T) {
	const clean = "mutatediff: all mutants on changed lines killed"
	const cleanLine = clean + "\n"
	cases := []struct {
		name       string
		report     string
		wantCode   int
		wantLines  []string
		wantAbsent []string
		wantCached bool
	}{
		{
			name:       "killed",
			report:     appReport(statusKilled),
			wantLines:  []string{cleanLine},
			wantCached: true,
		},
		{
			name:   "every_mutant_timed_out",
			report: reportAt("app.go", 8, statusTimedOut, statusSkipped),
			wantLines: []string{
				"WARN TIMED OUT (indeterminate — the mutant may hang the code, or the ceiling was too tight): app/app.go:8 X",
				"WARN ./app: no mutant on the changed lines was decided (1 timed out)\n",
				"but 1 package(s) decided no mutant on the changed lines (some timed out, none was killed or survived)\n",
			},
			wantAbsent: []string{clean, "FAIL"},
		},
		{
			name:   "every_mutant_run_timed_out",
			report: reportAt("app.go", 8, statusRunTimedOut, statusSkipped),
			wantLines: []string{
				"WARN RUN TIMED OUT (indeterminate — the mutant may hang the code, or the ceiling was too tight): app/app.go:8 X",
				"WARN ./app: no mutant on the changed lines was decided (1 timed out)\n",
			},
			wantAbsent: []string{clean, "FAIL"},
		},
		{
			name:       "timed_out_off_the_changed_lines_is_not_judged",
			report:     reportAt("app.go", 8, statusNotCovered, statusTimedOut),
			wantLines:  []string{"WARN not covered: app/app.go:8 X", "mutatediff: no mutant on a changed line was run, 1 not covered\n"},
			wantAbsent: []string{"decided no mutant", "was decided (1 timed out)"},
		},
		{
			name:       "errored_in_an_excluded_path_is_not_judged",
			report:     `{"files":[{"file_name":"app.go","mutations":[{"line":5,"type":"X","status":"KILLED"}]},{"file_name":"containers/c.go","mutations":[{"line":5,"type":"X","status":"ERRORED"}]}]}`,
			wantLines:  []string{cleanLine},
			wantCached: true,
		},
		{
			name:       "killed_off_the_changed_lines_hides_no_not_viable_set",
			report:     `{"files":[{"file_name":"app.go","mutations":[{"line":5,"type":"X","status":"NOT VIABLE"},{"line":30,"type":"X","status":"KILLED"}]}]}`,
			wantLines:  []string{"WARN ./app: no mutant on the changed lines compiled (1 NOT VIABLE) — nothing was decided", "but 1 package(s) produced no viable mutant"},
			wantAbsent: []string{clean},
		},
		{
			name:       "killed_off_the_changed_lines_hides_no_timed_out_set",
			report:     `{"files":[{"file_name":"app.go","mutations":[{"line":5,"type":"X","status":"TIMED OUT"},{"line":30,"type":"X","status":"KILLED"}]}]}`,
			wantLines:  []string{"WARN ./app: no mutant on the changed lines was decided (1 timed out)\n", "but 1 package(s) decided no mutant on the changed lines (some timed out, none was killed or survived)\n"},
			wantAbsent: []string{clean},
		},
		{
			name:       "killed_and_timed_out",
			report:     appReport(statusKilled, statusTimedOut),
			wantLines:  []string{"WARN TIMED OUT", "but 1 timed out without a verdict"},
			wantAbsent: []string{clean, "decided no mutant", "was decided (1 timed out)"},
		},
		{
			name:       "errored",
			report:     appReport(statusErrored, statusTimedOut),
			wantCode:   1,
			wantLines:  []string{"FAIL the engine returned no verdict for these packages", "FAIL mutants on changed lines the engine could not run to a verdict (ERRORED):\n  app/app.go:5 X"},
			wantAbsent: []string{clean},
		},
		{
			name:      "not_covered",
			report:    appReport(statusKilled, statusNotCovered),
			wantLines: []string{"WARN not covered: app/app.go:6 X", "mutatediff: all mutants on changed lines killed, 1 not covered\n"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newCacheFixture(t)
			engine := helperEngine(t, "touch")
			t.Setenv(helperReportEnv, tc.report)
			var out bytes.Buffer
			gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: f.changed, fp: f.fp, cache: f.cache, out: &out}

			v, err := gr.mutateAll(t.Context(), []string{appPkg})
			require.NoError(t, err, "output: %s", out.String())
			assert.Equal(t, tc.wantCode, reportVerdict(&v, &out))
			for _, line := range tc.wantLines {
				assert.Contains(t, out.String(), line)
			}
			for _, line := range tc.wantAbsent {
				assert.NotContains(t, out.String(), line)
			}
			matches, globErr := filepath.Glob(filepath.Join(f.root, cacheDirName, "*.json"))
			require.NoError(t, globErr)
			assert.Equal(t, tc.wantCached, len(matches) == 1, "cache entries: %v", matches)
		})
	}
}

func TestGitViewEnvAppendsAfterTheCallersConfig(t *testing.T) {
	overridesFrom := func(first int) []string {
		pairs := [][2]string{
			{"color.diff", "false"},
			{"color.ui", "false"},
			{"diff.noprefix", "false"},
			{"diff.mnemonicPrefix", "false"},
			{"diff.srcPrefix", "a/"},
			{"diff.dstPrefix", "b/"},
			{"diff.renames", "false"},
			{"diff.interHunkContext", "0"},
			{"core.quotePath", "false"},
		}
		var kv []string
		for i, pair := range pairs {
			kv = append(kv, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", first+i, pair[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", first+i, pair[1]))
		}
		return append(kv, fmt.Sprintf("GIT_CONFIG_COUNT=%d", first+len(pairs)))
	}
	pathspecModes := []string{"GIT_LITERAL_PATHSPECS=1", "GIT_NOGLOB_PATHSPECS=1", "GIT_GLOB_PATHSPECS=1", "GIT_ICASE_PATHSPECS=1"}
	callerKeys := []string{"GIT_CONFIG_KEY_0=core.pager", "GIT_CONFIG_VALUE_0=cat", "GIT_CONFIG_KEY_1=diff.noprefix", "GIT_CONFIG_VALUE_1=true"}
	cases := []struct {
		name    string
		environ []string
		want    []string
	}{
		{
			name:    "after_the_callers_count",
			environ: slices.Concat([]string{"PATH=/bin", "GIT_CONFIG_COUNT=2"}, callerKeys, []string{"GIT_EXTERNAL_DIFF=difft", "GIT_DIFF_OPTS=-u9", "GIT_CONFIG_PARAMETERS='diff.dstprefix'='z/'"}, pathspecModes),
			want:    slices.Concat([]string{"PATH=/bin"}, callerKeys, overridesFrom(2)),
		},
		{name: "no_count", environ: []string{"PATH=/bin"}, want: slices.Concat([]string{"PATH=/bin"}, overridesFrom(0))},
		// git reads an empty count as zero and ignores the keys behind it.
		{name: "empty_count", environ: []string{"GIT_CONFIG_COUNT=", "GIT_CONFIG_KEY_0=diff.noprefix"}, want: slices.Concat([]string{"GIT_CONFIG_KEY_0=diff.noprefix"}, overridesFrom(0))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, gitViewEnv(tc.environ))
		})
	}
}

// TestGitViewEnvMatchesNamesAsTheOSDoes: git on Windows reads environment names
// case-insensitively, elsewhere it ignores a lower-case variant.
func TestGitViewEnvMatchesNamesAsTheOSDoes(t *testing.T) {
	got := gitViewEnv([]string{"git_external_diff=difft", "git_config_count=3"})
	if runtime.GOOS == "windows" {
		assert.Equal(t, "GIT_CONFIG_KEY_3=color.diff", got[0])
		assert.Equal(t, "GIT_CONFIG_COUNT=12", got[len(got)-1])
		return
	}
	assert.Equal(t, []string{"git_external_diff=difft", "git_config_count=3"}, got[:2])
	assert.Equal(t, "GIT_CONFIG_COUNT=9", got[len(got)-1])
}

// TestGitViewEnvRestoresAPlainDiff runs git itself under a hostile diff setup:
// the patch must come back with a/ and b/ prefixes, uncolored, from git's own
// diff rather than an external tool.
func TestGitViewEnvRestoresAPlainDiff(t *testing.T) {
	root, _ := committedModule(t)
	writeFile(t, root, libSource, moduleFiles()[libSource]+"\n// Triple returns n tripled.\nfunc Triple(n int) int { return n * 3 }\n")
	commitAll(t, root)
	t.Setenv("GIT_EXTERNAL_DIFF", "echo external")
	t.Setenv("GIT_DIFF_OPTS", "--unified=9")
	t.Setenv("GIT_CONFIG_PARAMETERS", "'diff.dstprefix'='z/'")
	hostile := [][2]string{
		{"diff.mnemonicPrefix", "true"},
		{"diff.noprefix", "true"},
		{"color.ui", "always"},
		{"color.diff", "always"},
		{"diff.srcPrefix", "x/"},
		{"diff.interHunkContext", "10"},
		{"core.quotePath", "true"},
	}
	t.Setenv("GIT_CONFIG_COUNT", strconv.Itoa(len(hostile)))
	for i, kv := range hostile {
		t.Setenv(fmt.Sprintf("GIT_CONFIG_KEY_%d", i), kv[0])
		t.Setenv(fmt.Sprintf("GIT_CONFIG_VALUE_%d", i), kv[1])
	}

	got, err := gitOutput(t.Context(), "diff", "HEAD~1", "HEAD")
	require.NoError(t, err)
	assert.Contains(t, got, "--- a/lib/lib.go\n+++ b/lib/lib.go\n@@ -2,3 +2,6 @@")
	assert.NotContains(t, got, "external")
	assert.NotContains(t, got, "\x1b[")
}

func TestCheckGitConfigCountAcceptsOnlyPlainNumbers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value string
		ok    bool
	}{
		{name: "empty", value: "", ok: true},
		{name: "digits", value: "2", ok: true},
		{name: "leading_zero", value: "007", ok: true},
		{name: "leading_space", value: " 1"},
		{name: "trailing_space", value: "1 "},
		{name: "plus_sign", value: "+1"},
		{name: "negative", value: "-1"},
		{name: "word", value: "x"},
		{name: "overflow", value: "99999999999999999999"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(gitConfigCount, tc.value)
			err := checkGitConfigCount()
			if tc.ok {
				require.NoError(t, err)
				return
			}
			require.EqualError(t, err, fmt.Sprintf("GIT_CONFIG_COUNT=%q is not a plain number; unset it and re-run", tc.value))
		})
	}
}

// TestRunRefusesAnAmbiguousGitConfigCount: the check comes before any git call
// or setup.
func TestRunRefusesAnAmbiguousGitConfigCount(t *testing.T) {
	isolateSandbox(t)
	isolateGit(t)
	t.Chdir(t.TempDir())
	t.Setenv(ceilingFloorEnv, "")
	t.Setenv(gitConfigCount, "+1")
	var out bytes.Buffer
	var code int
	stderr := captureStderr(t, func() { code = run(t.Context(), "false", "HEAD", throttle{}, false, &out) })
	assert.Equal(t, 2, code)
	assert.Equal(t, "mutatediff: GIT_CONFIG_COUNT=\"+1\" is not a plain number; unset it and re-run\n", stderr)
	assert.Empty(t, out.String())
}

// TestGateDiffAndTheEngineDiffAgreeOnAMovedFile: a file renamed into scope with
// one edit is wholly changed for the gate (whose *.go pathspec cannot pair the
// rename) and must be for the engine's pathspec-free diff too, or every other
// line's mutants come back SKIPPED on lines the gate judges.
func TestGateDiffAndTheEngineDiffAgreeOnAMovedFile(t *testing.T) {
	t.Setenv("GOWORK", "off")
	root, _ := committedModule(t)
	var body strings.Builder
	body.WriteString("package lib\n")
	for i := range 20 {
		fmt.Fprintf(&body, "\n// F%d returns %d.\nfunc F%d() int { return %d }\n", i, i, i, i)
	}
	writeFile(t, root, "lib/gen.go.txt", body.String())
	base := commitAll(t, root)
	git(t, root, "mv", "lib/gen.go.txt", "lib/gen.go")
	writeFile(t, root, "lib/gen.go", strings.Replace(body.String(), "return 3 }", "return 33 }", 1))
	head := commitAll(t, root)
	lines := strings.Count(body.String(), "\n")

	gate, err := gateDiff(t.Context(), base, head)
	require.NoError(t, err)
	assert.Equal(t, []lineRange{{Start: 1, End: lines + 1}}, gate["lib/gen.go"])

	engineView, err := gitOutput(t.Context(), "-C", filepath.Join(root, "lib"), "diff", "--relative", "--merge-base", base)
	require.NoError(t, err)
	engine, err := parseUnifiedDiff(engineView)
	require.NoError(t, err)
	assert.Equal(t, gate["lib/gen.go"], engine["gen.go"])
}

// TestGateDiffIgnoresTheCallersPathspecMode: under GIT_LITERAL_PATHSPECS the
// '*.go' pathspec names a file called *.go, and the diff would come back empty.
func TestGateDiffIgnoresTheCallersPathspecMode(t *testing.T) {
	root, base := committedModule(t)
	writeFile(t, root, libSource, moduleFiles()[libSource]+"\n// Triple returns n tripled.\nfunc Triple(n int) int { return n * 3 }\n")
	head := commitAll(t, root)
	t.Setenv("GIT_LITERAL_PATHSPECS", "1")

	got, err := gateDiff(t.Context(), base, head)
	require.NoError(t, err)
	assert.Equal(t, map[string][]lineRange{libSource: {{Start: 5, End: 8}}}, got)
}

// TestMutateAllJudgesASubpackageFileOnlyInItsOwnPackagesRun: the engine
// mutates ./lib's subtree too, so ./lib/sub's mutants appear in both reports;
// only ./lib/sub's run judges them.
func TestMutateAllJudgesASubpackageFileOnlyInItsOwnPackagesRun(t *testing.T) {
	// Read relative to ./lib, sub/sub.go is lib/sub/sub.go; relative to
	// ./lib/sub, sub.go is.
	report := `{"files":[{"file_name":"sub/sub.go","mutations":[{"line":1,"type":"X","status":"LIVED"}]},` +
		`{"file_name":"sub.go","mutations":[{"line":1,"type":"X","status":"LIVED"}]}]}`
	changed := map[string][]lineRange{"lib/sub/sub.go": {{Start: 1, End: 2}}}
	engine := helperEngine(t, "touch")
	t.Setenv(helperFileEnv, "")
	t.Setenv(helperReportEnv, report)
	var out bytes.Buffer
	gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: changed, out: &out}

	v, err := gr.mutateAll(t.Context(), []string{"./lib", "./lib/sub"})
	require.NoError(t, err, "output: %s", out.String())
	assert.Equal(t, []mutantVerdict{{File: "lib/sub/sub.go", Line: 1, Operator: "X", Status: statusLived}}, v.failures)
	assert.Contains(t, out.String(), "mutatediff: ./lib has no mutants on its own changed lines (1 ran for its subpackages)\n")
	assert.Contains(t, out.String(), "mutatediff: ./lib/sub has 1 mutants on changed lines\n")
}

// TestMutateAllCoolsDownAfterAParentThatRanOnlySubpackageMutants: the parent's
// engine run executed mutants, so it is no skip: it costs a cooldown and is
// cached as a clean pass. A run that executed nothing stays a skip.
func TestMutateAllCoolsDownAfterAParentThatRanOnlySubpackageMutants(t *testing.T) {
	for _, tc := range []struct {
		name       string
		subStatus  string
		wantCooled int
		wantLine   string
	}{
		{name: "subpackage_mutant_ran", subStatus: statusKilled, wantCooled: 1, wantLine: "mutatediff: ./app has no mutants on its own changed lines (1 ran for its subpackages)\n"},
		{name: "nothing_ran", subStatus: statusSkipped, wantLine: "mutatediff: ./app has no mutants on changed lines, skipping\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newCacheFixture(t)
			engine := helperEngine(t, "touch")
			t.Setenv(helperReportEnv, `{"files":[{"file_name":"sub/s.go","mutations":[{"line":1,"type":"X","status":"`+tc.subStatus+`"}]}]}`)
			cooled := 0
			th := throttle{cooldown: time.Minute, sleep: func(context.Context, time.Duration) error {
				cooled++
				return nil
			}}
			var out bytes.Buffer
			gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: f.changed, th: th, fp: f.fp, cache: f.cache, out: &out}

			v, err := gr.mutateAll(t.Context(), []string{appPkg, "./lib"})
			require.NoError(t, err, "output: %s", out.String())
			assert.Contains(t, out.String(), tc.wantLine)
			assert.Equal(t, tc.wantCooled, cooled)
			assert.Empty(t, v.failures)
			f.reload(t)
			assert.True(t, f.cache.hit(appPkg, f.key(t), f.changed), "stored as a clean pass")
		})
	}
}

// TestGateDiffKeepsNearbyEditsApartAndReadsUnusualNames runs git with a
// configured inter-hunk context, under which -U0 alone fuses edits on lines 2
// and 5 into one hunk that takes in lines the engine never tests, and over a
// non-ASCII name, which git otherwise quotes.
func TestGateDiffKeepsNearbyEditsApartAndReadsUnusualNames(t *testing.T) {
	root, _ := committedModule(t)
	const before = "package lib\n\nvar a = 1\nvar b = 2\nvar c = 3\nvar d = 4\n"
	writeFile(t, root, "lib/near.go", before)
	base := commitAll(t, root)
	writeFile(t, root, "lib/near.go", strings.NewReplacer("a = 1", "a = 10", "d = 4", "d = 40").Replace(before))
	writeFile(t, root, "lib/café.go", "package lib\n\nvar e = 5\n")
	head := commitAll(t, root)
	t.Setenv("GIT_CONFIG_COUNT", "2")
	t.Setenv("GIT_CONFIG_KEY_0", "diff.interHunkContext")
	t.Setenv("GIT_CONFIG_VALUE_0", "10")
	t.Setenv("GIT_CONFIG_KEY_1", "core.quotePath")
	t.Setenv("GIT_CONFIG_VALUE_1", "true")

	got, err := gateDiff(t.Context(), base, head)
	require.NoError(t, err)
	assert.Equal(t, map[string][]lineRange{
		"lib/near.go": {{Start: 3, End: 4}, {Start: 6, End: 7}},
		"lib/café.go": {{Start: 1, End: 4}},
	}, got)

	engineView, err := gitOutput(t.Context(), "-C", filepath.Join(root, "lib"), "diff", "--relative", "--merge-base", base)
	require.NoError(t, err)
	engine, err := parseUnifiedDiff(engineView)
	require.NoError(t, err)
	assert.Equal(t, got["lib/café.go"], engine["café.go"], "the engine's diff names the file the same way")
}
