package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

const fixtureReport = `{
  "go_module": "github.com/gaborage/go-bricks",
  "test_efficacy": 75,
  "mutations_coverage": 90,
  "files": [
    {
      "file_name": "injection.go",
      "mutations": [
        {"line": 27, "type": "CONDITIONALS_NEGATION", "status": "LIVED"},
        {"line": 27, "type": "ARITHMETIC_BASE", "status": "KILLED"},
        {"line": 29, "type": "CONDITIONALS_BOUNDARY", "status": "LIVED"},
        {"line": 44, "type": "CONDITIONALS_BOUNDARY", "status": "NOT COVERED"},
        {"line": 200, "type": "INCREMENT_DECREMENT", "status": "LIVED"},
        {"line": 28, "type": "INVERT_NEGATIVES", "status": "TIMED OUT"}
      ]
    },
    {
      "file_name": "other.go",
      "mutations": [
        {"line": 5, "type": "CONDITIONALS_NEGATION", "status": "LIVED"}
      ]
    }
  ]
}`

func TestJudgeAppliesVerdictPolicyOnChangedLines(t *testing.T) {
	changed := map[string][]lineRange{
		"config/injection.go": {{Start: 26, End: 29}, {Start: 44, End: 45}},
	}
	failures, warnings, err := judge([]byte(fixtureReport), "./config", changed)
	if err != nil {
		t.Fatalf("judge: %v", err)
	}
	wantFail := []mutantVerdict{
		{File: "config/injection.go", Line: 27, Operator: "CONDITIONALS_NEGATION", Status: statusLived},
	}
	wantWarn := []mutantVerdict{
		{File: "config/injection.go", Line: 44, Operator: "CONDITIONALS_BOUNDARY", Status: statusNotCovered},
		{File: "config/injection.go", Line: 28, Operator: "INVERT_NEGATIVES", Status: statusTimedOut},
	}
	if !reflect.DeepEqual(failures, wantFail) {
		t.Errorf("failures = %#v, want %#v", failures, wantFail)
	}
	if !reflect.DeepEqual(warnings, wantWarn) {
		t.Errorf("warnings = %#v, want %#v", warnings, wantWarn)
	}
}

// TestJudgeWarnsRatherThanSilentlyPassingTimedOut pins the lesson of the first
// nightly baseline: TIMED OUT does not mean "the mutant hung the code". It also
// fires whenever the engine's derived ceiling lands under the cost of building
// the mutated test binary, which silently waved whole packages through. It stays
// non-blocking (a hang the suite notices really is a kill) but must be visible.
func TestJudgeWarnsRatherThanSilentlyPassingTimedOut(t *testing.T) {
	changed := map[string][]lineRange{
		"config/injection.go": {{Start: 28, End: 29}},
	}
	failures, warnings, err := judge([]byte(fixtureReport), "./config", changed)
	if err != nil {
		t.Fatalf("judge: %v", err)
	}
	if len(failures) != 0 {
		t.Errorf("failures = %#v, want none — a timeout must not block the gate", failures)
	}
	want := []mutantVerdict{
		{File: "config/injection.go", Line: 28, Operator: "INVERT_NEGATIVES", Status: statusTimedOut},
	}
	if !reflect.DeepEqual(warnings, want) {
		t.Errorf("warnings = %#v, want %#v", warnings, want)
	}
}

// TestClassDetectsAnAllTimeoutPackage covers the state the first nightly
// baseline shipped 249 times in ./observability alone: mutants ran, every one
// timed out, and gremlins still published a score. No verdict exists, so the
// package cannot be reported as clean, and its class is not pkgJudged, which
// keeps runEngine judging the engine's non-zero "no verdict" exit.
func TestClassDetectsAnAllTimeoutPackage(t *testing.T) {
	const allTimeout = `{"files":[{"file_name":"metrics.go","mutations":[
		{"line":24,"type":"CONDITIONALS_NEGATION","status":"TIMED OUT"},
		{"line":30,"type":"CONDITIONALS_NEGATION","status":"TIMED OUT"},
		{"line":34,"type":"CONDITIONALS_NEGATION","status":"NOT COVERED"}]}]}`
	tally, err := tallyReport([]byte(allTimeout))
	if err != nil {
		t.Fatalf("tallyReport: %v", err)
	}
	if tally.timedOut != 2 || tally.class() != pkgTimedOut {
		t.Errorf("tally = %+v class %v, want 2 timed out and pkgTimedOut", tally, tally.class())
	}
}

func TestClassAcceptsAnyRealVerdict(t *testing.T) {
	cases := map[string]string{
		// One kill is enough to prove the ceiling cleared the build cost, so the
		// remaining timeouts are the engine catching real hangs.
		"one_killed_among_timeouts": `{"files":[{"file_name":"a.go","mutations":[
			{"line":1,"type":"X","status":"TIMED OUT"},{"line":2,"type":"X","status":"KILLED"}]}]}`,
		"one_lived_among_timeouts": `{"files":[{"file_name":"a.go","mutations":[
			{"line":1,"type":"X","status":"TIMED OUT"},{"line":2,"type":"X","status":"LIVED"}]}]}`,
		// No timeouts at all: an untested package is a real result, not a broken
		// measurement, and SonarCloud owns coverage.
		"all_not_covered": `{"files":[{"file_name":"a.go","mutations":[
			{"line":1,"type":"X","status":"NOT COVERED"}]}]}`,
		"no_mutants": `{"files":[]}`,
	}
	for name, rep := range cases {
		t.Run(name, func(t *testing.T) {
			tally, err := tallyReport([]byte(rep))
			if err != nil || tally.class() != pkgJudged {
				t.Errorf("class = %v (err %v), want pkgJudged", tally.class(), err)
			}
		})
	}
}

func TestTallyReportRejectsMalformedJSON(t *testing.T) {
	if _, err := tallyReport([]byte("{nope")); err == nil {
		t.Error("expected error for malformed JSON")
	}
}

func TestJudgeRejectsMalformedJSON(t *testing.T) {
	if _, _, err := judge([]byte("{nope"), "./config", nil); err == nil {
		t.Error("expected error for malformed JSON")
	}
}

// TestJudgePkgDirFormsEquivalent pins that judge's path-joining is agnostic to
// how pkgDir is spelled: a leading "./" is not load-bearing (path.Join cleans
// it away on its own), and the root package (".") resolves to a bare
// basename rather than a "./"-prefixed one.
func TestJudgePkgDirFormsEquivalent(t *testing.T) {
	changed := map[string][]lineRange{
		"config/injection.go": {{Start: 26, End: 29}, {Start: 44, End: 45}},
	}
	wantFail := []mutantVerdict{
		{File: "config/injection.go", Line: 27, Operator: "CONDITIONALS_NEGATION", Status: statusLived},
	}

	failuresSlash, _, err := judge([]byte(fixtureReport), "./config", changed)
	if err != nil {
		t.Fatalf("judge(./config): %v", err)
	}
	if !reflect.DeepEqual(failuresSlash, wantFail) {
		t.Errorf("failures(./config) = %#v, want %#v", failuresSlash, wantFail)
	}

	failuresBare, _, err := judge([]byte(fixtureReport), "config", changed)
	if err != nil {
		t.Fatalf("judge(config): %v", err)
	}
	if !reflect.DeepEqual(failuresBare, wantFail) {
		t.Errorf("failures(config) = %#v, want %#v", failuresBare, wantFail)
	}

	const rootFixture = `{
  "files": [
    {
      "file_name": "root.go",
      "mutations": [
        {"line": 3, "type": "CONDITIONALS_NEGATION", "status": "LIVED"}
      ]
    }
  ]
}`
	rootChanged := map[string][]lineRange{
		"root.go": {{Start: 1, End: 5}},
	}
	wantRootFail := []mutantVerdict{
		{File: "root.go", Line: 3, Operator: "CONDITIONALS_NEGATION", Status: statusLived},
	}
	failuresRoot, _, err := judge([]byte(rootFixture), ".", rootChanged)
	if err != nil {
		t.Fatalf("judge(.): %v", err)
	}
	if !reflect.DeepEqual(failuresRoot, wantRootFail) {
		t.Errorf("failures(.) = %#v, want %#v", failuresRoot, wantRootFail)
	}
}

// TestJudgeFailsClosedOnSkipped: the engine's --diff marks every mutant outside
// its own diff SKIPPED (v0.5.1 marked all 747 in ./database so, matching git
// paths against its temp workdir). One on a changed line means the engine's
// diff and the gate's disagree; if SKIPPED ever became a pass, that
// disagreement would silently empty the gate.
func TestJudgeFailsClosedOnSkipped(t *testing.T) {
	const rep = `{"files":[{"file_name":"injection.go","mutations":[{"line":27,"type":"CONDITIONALS_NEGATION","status":"SKIPPED"}]}]}`
	changed := map[string][]lineRange{"config/injection.go": {{Start: 26, End: 29}}}
	_, _, err := judge([]byte(rep), "./config", changed)
	const want = "the engine skipped a mutant on a changed line (config/injection.go:27): " +
		"a //nomutant directive suppresses it, the engine was interrupted, or its diff disagrees with the gate's (a diff.external in git config does this)"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want the diff-disagreement failure", err)
	}
}

// TestJudgeFailsClosedOnUnknownStatus: RUNNABLE only ever came from a dry run,
// which the gate no longer makes, so it is as unknown as a status from a future
// engine.
func TestJudgeFailsClosedOnUnknownStatus(t *testing.T) {
	changed := map[string][]lineRange{"pkg/a.go": {{Start: 1, End: 2}}}
	for _, tc := range []struct {
		name   string
		status string
	}{
		{name: "runnable", status: "RUNNABLE"},
		{name: "something_new", status: "SOMETHING NEW"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := judge([]byte(reportOf(tc.status)), "./pkg", changed)
			if err == nil || !strings.Contains(err.Error(), "unrecognized mutant status") {
				t.Errorf("err = %v, want an unrecognized-status failure", err)
			}
		})
	}
}

// TestJudgeErroredBlocks: an ERRORED mutant was never judged, and unlike TIMED
// OUT there is no reading in which the suite caught it.
func TestJudgeErroredBlocks(t *testing.T) {
	const rep = `{"files":[{"file_name":"injection.go","mutations":[{"line":27,"type":"CONDITIONALS_NEGATION","status":"ERRORED"}]}]}`
	changed := map[string][]lineRange{"config/injection.go": {{Start: 26, End: 29}}}
	failures, warnings, err := judge([]byte(rep), "./config", changed)
	if err != nil {
		t.Fatalf("judge: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %#v, want none — ERRORED blocks", warnings)
	}
	want := []mutantVerdict{
		{File: "config/injection.go", Line: 27, Operator: "CONDITIONALS_NEGATION", Status: statusErrored},
	}
	if !reflect.DeepEqual(failures, want) {
		t.Errorf("failures = %#v, want %#v", failures, want)
	}
}

// judge is changedMutants then classify over a raw report.
func judge(reportJSON []byte, pkgDir string, changed map[string][]lineRange) (failures, warnings []mutantVerdict, err error) {
	rep, err := parseReport(reportJSON)
	if err != nil {
		return nil, nil, err
	}
	return classify(changedMutants(rep, pkgDir, changed))
}

// reportOf builds a one-file report with one mutant per status, on lines 1..n.
func reportOf(statuses ...string) string {
	return reportAt("a.go", 1, statuses...)
}

// reportAt builds a one-file report with one mutant per status, on consecutive
// lines from first.
func reportAt(file string, first int, statuses ...string) string {
	ms := make([]string, len(statuses))
	for i, st := range statuses {
		ms[i] = fmt.Sprintf(`{"line":%d,"type":"X","status":%q}`, first+i, st)
	}
	return `{"files":[{"file_name":` + fmt.Sprintf("%q", file) + `,"mutations":[` + strings.Join(ms, ",") + `]}]}`
}

// appReport puts its mutants on the cache fixture's changed lines of app/app.go.
func appReport(statuses ...string) string {
	return reportAt("app.go", 5, statuses...)
}

func TestTallyReportCountsEachStatus(t *testing.T) {
	got, err := tallyReport([]byte(reportOf(statusKilled, statusLived, statusTimedOut, statusRunTimedOut, statusErrored, statusErrored,
		statusNotViable, statusNotViable, statusNotViable, statusNotCovered, statusSkipped, statusSkipped)))
	if err != nil {
		t.Fatalf("tallyReport: %v", err)
	}
	want := reportTally{decided: 2, timedOut: 2, errored: 2, notViable: 3}
	if got != want {
		t.Errorf("tally = %+v, want %+v", got, want)
	}
}

func TestReportTallyClass(t *testing.T) {
	cases := []struct {
		name  string
		tally reportTally
		want  pkgClass
	}{
		{name: "all_timed_out", tally: reportTally{timedOut: 2}, want: pkgTimedOut},
		{name: "timed_out_and_not_viable", tally: reportTally{timedOut: 1, notViable: 3}, want: pkgTimedOut},
		{name: "timed_out_and_errored", tally: reportTally{timedOut: 3, errored: 1}, want: pkgVacuous},
		{name: "all_errored", tally: reportTally{errored: 2}, want: pkgVacuous},
		{name: "timed_out_errored_and_not_viable", tally: reportTally{timedOut: 1, errored: 1, notViable: 4}, want: pkgVacuous},
		{name: "all_not_viable", tally: reportTally{notViable: 3}, want: pkgNoViable},
		{name: "one_decided_among_errored", tally: reportTally{decided: 1, errored: 5}, want: pkgJudged},
		{name: "one_decided_among_not_viable", tally: reportTally{decided: 1, notViable: 5}, want: pkgJudged},
		{name: "decided_only", tally: reportTally{decided: 3}, want: pkgJudged},
		{name: "nothing_ran", tally: reportTally{}, want: pkgJudged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.tally.class(); got != tc.want {
				t.Errorf("class = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNoVerdictMatchesOnlyVerdictlessReports(t *testing.T) {
	cases := []struct {
		name   string
		report string
		want   bool
	}{
		{name: "all_timed_out", report: reportOf(statusTimedOut), want: true},
		{name: "all_run_timed_out", report: reportOf(statusRunTimedOut), want: true},
		{name: "all_errored", report: reportOf(statusErrored), want: true},
		{name: "all_not_viable", report: reportOf(statusNotViable), want: true},
		{name: "killed_present", report: reportOf(statusTimedOut, statusKilled), want: false},
		{name: "lived_present", report: reportOf(statusErrored, statusLived), want: false},
		{name: "only_not_covered", report: reportOf(statusNotCovered), want: false},
		{name: "all_skipped", report: reportOf(statusSkipped, statusSkipped), want: false},
		{name: "timed_out_among_skipped", report: reportOf(statusSkipped, statusTimedOut), want: true},
		{name: "empty_report", report: `{"files":[]}`, want: false},
		{name: "unparsable_report", report: `{nope`, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := noVerdict([]byte(tc.report)); got != tc.want {
				t.Errorf("noVerdict = %v, want %v", got, tc.want)
			}
		})
	}
}
