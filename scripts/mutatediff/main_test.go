package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestRunNoOpDiffExitsCleanWithoutEngine(t *testing.T) {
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
		{File: "messaging/client.go", Line: 91, Operator: "CONDITIONALS_BOUNDARY", Status: statusTimedOut},
	}, &buf)
	if got != 2 {
		t.Errorf("timedOut = %d, want 2", got)
	}
	out := buf.String()
	if !strings.Contains(out, "WARN timed out") || !strings.Contains(out, "indeterminate") {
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
	if code := reportVerdict(&verdictSet{}, &clean); code != 0 {
		t.Errorf("reportVerdict = %d, want 0", code)
	}
	if !strings.Contains(clean.String(), "all mutants on changed lines killed") {
		t.Errorf("want the clean-sweep line, got: %s", clean.String())
	}
	// A timeout without a vacuous package still passes, but not as a clean sweep.
	code := reportVerdict(&verdictSet{warnings: []mutantVerdict{{File: "a.go", Line: 1, Status: statusTimedOut}}}, &withTimeout)
	if code != 0 {
		t.Errorf("reportVerdict = %d, want 0 (a timeout alone must not block)", code)
	}
	if strings.Contains(withTimeout.String(), "all mutants on changed lines killed") {
		t.Errorf("must not claim a clean sweep with a timeout outstanding, got: %s", withTimeout.String())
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
			v:        verdictSet{noViable: 1},
			wantLine: []string{"but 1 package(s) produced no viable mutant"},
		},
		{
			name: "no_viable_and_timed_out",
			v:    verdictSet{noViable: 2, warnings: []mutantVerdict{{File: "a.go", Line: 1, Status: statusTimedOut}}},
			wantLine: []string{
				"but 2 package(s) produced no viable mutant",
				"but 1 timed out without a verdict",
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if code := reportVerdict(&tc.v, &buf); code != 0 {
				t.Errorf("reportVerdict = %d, want 0", code)
			}
			for _, want := range tc.wantLine {
				if !strings.Contains(buf.String(), want) {
					t.Errorf("missing %q, got: %s", want, buf.String())
				}
			}
			if strings.Contains(buf.String(), "all mutants on changed lines killed") {
				t.Errorf("must not claim a clean sweep, got: %s", buf.String())
			}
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

func TestPkgVerdictClassifiesTheWholeReport(t *testing.T) {
	cases := []struct {
		name      string
		report    string // empty: no report file
		wantClass pkgClass
		wantLog   string
	}{
		{
			name:      "no_viable",
			report:    reportOf(statusNotViable, statusNotViable),
			wantClass: pkgNoViable,
			wantLog:   "WARN ./pkg: no mutant compiled (2 NOT VIABLE) — nothing in this package was tested; check the engine output if that is unexpected\n",
		},
		{
			name:      "vacuous",
			report:    reportOf(statusTimedOut, statusErrored, statusErrored),
			wantClass: pkgVacuous,
			wantLog:   "mutatediff: ./pkg produced 1 timed-out and 2 errored mutants and zero verdicts\n",
		},
		{name: "judged", report: reportOf(statusKilled, statusNotViable), wantClass: pkgJudged},
		{name: "no_report", report: "", wantClass: pkgJudged},
		{name: "unparsable_report", report: `{nope`, wantClass: pkgJudged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.report != "" {
				if err := os.WriteFile(reportPathFor("./pkg", dir), []byte(tc.report), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			var buf bytes.Buffer
			class, _ := pkgVerdict("./pkg", dir, &buf)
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
		wantUnjudged []unjudgedPkg
	}{
		{name: "judged_clean", class: pkgJudged, wantStore: true},
		{name: "judged_with_warning", warnings: warn, class: pkgJudged},
		{name: "judged_with_failure", failures: fail, class: pkgJudged},
		{name: "no_viable", class: pkgNoViable, wantNoViable: 1},
		{name: "vacuous", class: pkgVacuous, wantUnjudged: []unjudgedPkg{{pkg: "./pkg", timedOut: 1, errored: 2}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var v verdictSet
			got := v.record("./pkg", tc.failures, tc.warnings, tc.class, reportTally{timedOut: 1, errored: 2})
			if got != tc.wantStore {
				t.Errorf("record = %v, want %v", got, tc.wantStore)
			}
			if v.noViable != tc.wantNoViable {
				t.Errorf("noViable = %d, want %d", v.noViable, tc.wantNoViable)
			}
			if !reflect.DeepEqual(v.unjudged, tc.wantUnjudged) {
				t.Errorf("unjudged = %#v, want %#v", v.unjudged, tc.wantUnjudged)
			}
			if len(v.failures) != len(tc.failures) || len(v.warnings) != len(tc.warnings) {
				t.Errorf("record dropped verdicts: failures %d/%d, warnings %d/%d",
					len(v.failures), len(tc.failures), len(v.warnings), len(tc.warnings))
			}
		})
	}
}

// TestRunBadCeilingFloorFailsBeforeAnyWork pins that a floor error stops the
// run with exit 2 before the diff is read: on a no-op diff the run would
// otherwise exit 0, so a check placed after that return would let it through.
func TestRunBadCeilingFloorFailsBeforeAnyWork(t *testing.T) {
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
	t.Setenv(ceilingFloorEnv, "")
	var buf bytes.Buffer
	if got := run(t.Context(), "   ", "HEAD", throttle{}, false, &buf); got != 2 {
		t.Fatalf("run = %d, want 2 for whitespace-only engine", got)
	}
}

// TestRunNoOpDiffLeavesEnvironmentAlone pins the ordering: the budget is applied
// only once there is work, so a no-op gate does not mutate the caller's GOFLAGS.
func TestRunNoOpDiffLeavesEnvironmentAlone(t *testing.T) {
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

// TestMutatePackageSkipsWhenEngineWritesNoDryReport pins the constants-only
// package case: gremlins exits 0 without writing a report when a package has
// no mutatable statements, and the gate must skip it rather than abort the
// whole run. `true` reproduces that shape — zero exit, no report file.
func TestMutatePackageSkipsWhenEngineWritesNoDryReport(t *testing.T) {
	var buf bytes.Buffer
	_, _, ran, err := mutatePackage(t.Context(), []string{"true"}, "./internal/testutil",
		t.TempDir(), map[string][]lineRange{}, realPassArgs(defaultCeilingFloor, 1), &buf)
	if err != nil {
		t.Fatalf("want nil error for a zero-exit engine with no report, got %v", err)
	}
	if ran {
		t.Error("ran = true, want false when no mutants were executed")
	}
	if !strings.Contains(buf.String(), "no dry-run report") {
		t.Errorf("skip reason not reported, output: %q", buf.String())
	}
}

// TestMutatePackageUnavailableEngineStaysFatal pins the boundary of the skip:
// an engine binary that does not exist fails with an error chain wrapping
// fs.ErrNotExist (ENOENT), which must NOT be mistaken for the missing-report
// zero-mutants case — a gate whose engine cannot start has verified nothing.
func TestMutatePackageUnavailableEngineStaysFatal(t *testing.T) {
	var buf bytes.Buffer
	missing := filepath.Join(t.TempDir(), "no-such-engine")
	_, _, ran, err := mutatePackage(t.Context(), []string{missing}, "./scripts/mutatediff",
		t.TempDir(), map[string][]lineRange{}, realPassArgs(defaultCeilingFloor, 1), &buf)
	if err == nil {
		t.Fatal("want an error from an engine binary that does not exist")
	}
	if ran {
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
	// only that the arity carries a ran flag the caller can branch on.
	_, _, ran, err := mutatePackage(t.Context(), []string{"false"}, "./scripts/mutatediff",
		t.TempDir(), map[string][]lineRange{}, realPassArgs(defaultCeilingFloor, 1), &buf)
	if err == nil {
		t.Fatal("want an error from an engine that cannot produce a report")
	}
	if ran {
		t.Error("ran = true, want false when the engine never executed mutants")
	}
}

func TestRunEngineJudgesNoVerdictReportOnNonZeroExit(t *testing.T) {
	rep := reportOf(statusErrored)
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
			if errors.Is(err, errMissingReport) {
				t.Errorf("non-zero exit tagged errMissingReport, which the dry run treats as a skip: %v", err)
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

// TestRealPassArgsCarriesTheFloor pins that the pass which executes mutants
// carries the ceiling rule, and the worker flag only when one was asked for.
func TestRealPassArgsCarriesTheFloor(t *testing.T) {
	floor := 45 * time.Second
	got := realPassArgs(floor, 2)
	want := []string{coefficientFlag, "3", timeoutMinFlag, "45s", workersFlag, "2"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("realPassArgs(45s, 2) = %v, want %v", got, want)
	}
	if got := realPassArgs(floor, 0); !reflect.DeepEqual(got, gremlinsTimeoutArgs(floor)) {
		t.Errorf("realPassArgs(45s, 0) = %v, want exactly %v", got, gremlinsTimeoutArgs(floor))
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
		{incomplete: true, noViable: 1, warnings: []mutantVerdict{{File: "a.go", Line: 1, Status: statusTimedOut}}},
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
	if err == nil || errors.Is(err, errMissingReport) {
		t.Errorf("err = %v, want an engine failure", err)
	}
}
