package main

import (
	"encoding/json"
	"fmt"
	"path"
)

// gremlinsReport mirrors the JSON written by `gremlins unleash --output`.
// Spike-verified truths (Task 1): file_name is basename-only, statuses are
// spelled with spaces ("NOT COVERED", "TIMED OUT"). Keep in sync with the
// fixture in report_test.go.
type gremlinsReport struct {
	Files []struct {
		FileName  string `json:"file_name"`
		Mutations []struct {
			Line   int    `json:"line"`
			Type   string `json:"type"`
			Status string `json:"status"`
		} `json:"mutations"`
	} `json:"files"`
}

type mutantVerdict struct {
	File     string
	Line     int
	Operator string
	Status   string
}

// Gremlins verdicts judge and its tests both key off often enough to trip
// goconst.
const (
	statusKilled     = "KILLED"
	statusLived      = "LIVED"
	statusNotCovered = "NOT COVERED"
	statusTimedOut   = "TIMED OUT"
	statusErrored    = "ERRORED"
	statusNotViable  = "NOT VIABLE"
	statusRunnable   = "RUNNABLE"
)

// changedMutants is the single selector for "mutants that land on changed
// lines". judge classifies its output and the dry-run pre-check counts it, so the
// pre-check cannot select a different set than the verdict does — the property
// the skip's soundness rests on holds by construction rather than by two walks
// agreeing. pkgDir is the package the report was generated for: gremlins emits
// paths relative to it (a bare basename for the package's own files, a slashed
// path for subpackages, which it also mutates), so the repo-relative path is
// pkgDir + file_name.
func changedMutants(reportJSON []byte, pkgDir string, changed map[string][]lineRange) ([]mutantVerdict, error) {
	var rep gremlinsReport
	if err := json.Unmarshal(reportJSON, &rep); err != nil {
		return nil, err
	}
	var out []mutantVerdict
	for _, f := range rep.Files {
		name := path.Join(pkgDir, f.FileName)
		ranges, ok := changed[name]
		if !ok {
			continue
		}
		for _, m := range f.Mutations {
			if inRanges(m.Line, ranges) {
				out = append(out, mutantVerdict{File: name, Line: m.Line, Operator: m.Type, Status: m.Status})
			}
		}
	}
	return out, nil
}

// countOnChangedLines answers "is the expensive pass worth starting?" from a
// --dry-run report. Mutants of any status count: gremlins recomputes coverage on
// the real run, so a dry NOT COVERED can come back RUNNABLE, and skipping on a
// RUNNABLE-only count would drop verdicts.
func countOnChangedLines(reportJSON []byte, pkgDir string, changed map[string][]lineRange) (int, error) {
	ms, err := changedMutants(reportJSON, pkgDir, changed)
	return len(ms), err
}

// SKIPPED is deliberately absent from every branch below, so it reaches the
// fail-closed default. The engine emits it for mutants its own `--diff <ref>`
// mode or a `//nomutant` directive filtered out, and for mutants a canceled run
// never reached. The gate uses neither `--diff` nor `//nomutant`, so a SKIPPED
// mutant on a changed line is unexpected; leave it failing closed.
//
// judge buckets the selected mutants: LIVED and ERRORED fail the gate; NOT
// COVERED warns (SonarCloud owns coverage) and so does TIMED OUT, which is
// indeterminate rather than clean — see timeout.go for why the engine reports it
// for reasons that have nothing to do with the mutant. ERRORED blocks because the
// mutant was never judged, and gremlins v0.5.1 reported the same
// signal-terminated runs as LIVED, which blocked too.
func judge(reportJSON []byte, pkgDir string, changed map[string][]lineRange) (failures, warnings []mutantVerdict, err error) {
	ms, err := changedMutants(reportJSON, pkgDir, changed)
	if err != nil {
		return nil, nil, err
	}
	for _, v := range ms {
		switch v.Status {
		case statusLived, statusErrored:
			failures = append(failures, v)
		case statusNotCovered, statusTimedOut:
			warnings = append(warnings, v)
		case statusKilled, statusNotViable, statusRunnable:
			// pass: died, didn't compile, or dry-run marker
		default:
			return nil, nil, fmt.Errorf("unrecognized mutant status %q at %s:%d — failing closed", v.Status, v.File, v.Line)
		}
	}
	return failures, warnings, nil
}

// reportTally counts a whole report's mutants by the classes class and
// noVerdict judge on. It is deliberately taken over the WHOLE report rather than
// the changed lines, and independently of the ceiling flags in timeout.go, so a
// ceiling too tight for a package is caught by observation instead of trusted
// not to happen.
type reportTally struct {
	decided   int // KILLED or LIVED
	timedOut  int
	errored   int
	notViable int
}

// pkgClass is a package's whole-report verdict.
type pkgClass int

const (
	// pkgJudged: at least one mutant was killed or survived, or none ran at all.
	pkgJudged pkgClass = iota
	// pkgVacuous: mutants timed out or errored and not one was killed or
	// survived. Nothing was tested, and it is what let the first nightly baseline
	// publish 86% efficacy over packages in which no mutant ran; the gate fails.
	pkgVacuous
	// pkgNoViable: every mutant the engine tried failed to compile. Nothing was
	// tested, but a package whose only mutants cannot compile is a legitimate
	// result; the gate warns.
	pkgNoViable
)

func (t reportTally) class() pkgClass {
	switch {
	case t.decided > 0:
		return pkgJudged
	case t.timedOut+t.errored > 0:
		return pkgVacuous
	case t.notViable > 0:
		return pkgNoViable
	default:
		return pkgJudged
	}
}

func tallyReport(reportJSON []byte) (reportTally, error) {
	var rep gremlinsReport
	if err := json.Unmarshal(reportJSON, &rep); err != nil {
		return reportTally{}, err
	}
	var t reportTally
	for _, f := range rep.Files {
		for _, m := range f.Mutations {
			switch m.Status {
			case statusKilled, statusLived:
				t.decided++
			case statusTimedOut:
				t.timedOut++
			case statusErrored:
				t.errored++
			case statusNotViable:
				t.notViable++
			}
		}
	}
	return t, nil
}

// noVerdict reports whether a report holds no KILLED or LIVED mutant and at
// least one TIMED OUT, ERRORED or NOT VIABLE one — the report shape behind
// gremlins' non-zero "no verdict" exit. An unparsable report is false.
func noVerdict(reportJSON []byte) bool {
	t, err := tallyReport(reportJSON)
	return err == nil && t.class() != pkgJudged
}

func inRanges(line int, ranges []lineRange) bool {
	for _, r := range ranges {
		if line >= r.Start && line < r.End {
			return true
		}
	}
	return false
}
