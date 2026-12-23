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
	// statusRunTimedOut is a mutant whose tests started and outran their timeout;
	// statusTimedOut also covers a build that never ended.
	statusRunTimedOut = "RUN TIMED OUT"
	statusErrored     = "ERRORED"
	statusNotViable   = "NOT VIABLE"
	statusSkipped     = "SKIPPED"
)

func parseReport(reportJSON []byte) (gremlinsReport, error) {
	var rep gremlinsReport
	err := json.Unmarshal(reportJSON, &rep)
	return rep, err
}

// changedMutants selects the mutants that land on changed lines, every status
// included. pkgDir is the package the report was generated for: gremlins emits
// paths relative to it (a bare basename for the package's own files, a slashed
// path for subpackages, which it also mutates), so the repo-relative path is
// pkgDir + file_name. A changed file is judged only by its own directory's
// package, whose run the gate also makes, so no mutant is judged twice.
func changedMutants(rep gremlinsReport, pkgDir string, changed map[string][]lineRange) []mutantVerdict {
	var out []mutantVerdict
	own := pkgDirOf(pkgDir)
	for _, f := range rep.Files {
		name := path.Join(pkgDir, f.FileName)
		ranges, ok := changed[name]
		if !ok || path.Dir(name) != own {
			continue
		}
		for _, m := range f.Mutations {
			if inRanges(m.Line, ranges) {
				out = append(out, mutantVerdict{File: name, Line: m.Line, Operator: m.Type, Status: m.Status})
			}
		}
	}
	return out
}

// classify buckets the selected mutants: LIVED and ERRORED fail the gate; NOT
// COVERED warns (SonarCloud owns coverage) and so do both timeouts, which are
// indeterminate rather than clean — see timeout.go for why the engine reports it
// for reasons that have nothing to do with the mutant. ERRORED blocks because the
// mutant was never judged, and gremlins v0.5.1 reported the same
// signal-terminated runs as LIVED, which blocked too.
//
// The engine runs with `--diff <merge-base>` and marks every mutant outside its
// own diff SKIPPED, and so do a `//nomutant` directive and an interrupted run. A
// SKIPPED mutant on one of the gate's changed lines is any of these, and the run
// fails rather than pass a line nothing tested. Any other status fails closed.
func classify(ms []mutantVerdict) (failures, warnings []mutantVerdict, err error) {
	for _, v := range ms {
		switch v.Status {
		case statusLived, statusErrored:
			failures = append(failures, v)
		case statusNotCovered, statusTimedOut, statusRunTimedOut:
			warnings = append(warnings, v)
		case statusKilled, statusNotViable:
			// pass: died or didn't compile
		case statusSkipped:
			return nil, nil, fmt.Errorf("the engine skipped a mutant on a changed line (%s:%d): "+
				"a //nomutant directive suppresses it, the engine was interrupted, or its diff disagrees with the gate's (a diff.external in git config does this)", displayPath(v.File), v.Line)
		default:
			return nil, nil, fmt.Errorf("unrecognized mutant status %q at %s:%d — failing closed", v.Status, displayPath(v.File), v.Line)
		}
	}
	return failures, warnings, nil
}

// reportTally counts mutants by the classes class and noVerdict judge on. The
// gate's package class is taken over the mutants it judges, not the whole
// report: under --diff the engine also runs mutants on paths the gate excludes.
// noVerdict reads the whole report, the shape behind the engine's exit status.
// A judged set with no KILLED or LIVED mutant fails when one ERRORED; when at
// least one timed out, or none compiled, the package warns, is never cached,
// and the run never ends on the clean-sweep line.
type reportTally struct {
	decided   int // KILLED or LIVED
	timedOut  int
	errored   int
	notViable int
}

// pkgClass is the verdict over a set of mutants: the gate's judged ones, or the
// whole report for noVerdict.
type pkgClass int

const (
	// pkgJudged: at least one mutant was killed or survived, or none ran at all.
	pkgJudged pkgClass = iota
	// pkgVacuous: mutants errored, others maybe timed out, and not one was killed
	// or survived. Nothing was tested; the gate fails.
	pkgVacuous
	// pkgNoViable: every mutant in the set failed to compile. Nothing was
	// tested, but a package whose only mutants cannot compile is a legitimate
	// result; the gate warns.
	pkgNoViable
	// pkgTimedOut: no mutant in the set was decided (killed or survived), none
	// errored, and at least one timed out. The engine runs only the diff's mutants, so this is often a single
	// indeterminate mutant rather than a ceiling too tight for the package; the
	// gate warns, never caches it and never calls the run clean.
	pkgTimedOut
)

func (t reportTally) class() pkgClass {
	switch {
	case t.decided > 0:
		return pkgJudged
	case t.errored > 0:
		return pkgVacuous
	case t.timedOut > 0:
		return pkgTimedOut
	case t.notViable > 0:
		return pkgNoViable
	default:
		return pkgJudged
	}
}

func tallyReport(reportJSON []byte) (reportTally, error) {
	rep, err := parseReport(reportJSON)
	if err != nil {
		return reportTally{}, err
	}
	return rep.tally(), nil
}

func (rep gremlinsReport) tally() reportTally {
	var t reportTally
	for _, f := range rep.Files {
		for _, m := range f.Mutations {
			t = t.with(m.Status)
		}
	}
	return t
}

// subpackageRuns counts the mutants pkg's run executed in its subpackages'
// files, which changedMutants leaves to those packages. SKIPPED and NOT COVERED
// mutants never ran a test.
func subpackageRuns(rep gremlinsReport, pkgDir string) int {
	own, n := pkgDirOf(pkgDir), 0
	for _, f := range rep.Files {
		if path.Dir(path.Join(pkgDir, f.FileName)) == own {
			continue
		}
		for _, m := range f.Mutations {
			if m.Status != statusSkipped && m.Status != statusNotCovered {
				n++
			}
		}
	}
	return n
}

// tallyOf is the tally of the mutants the gate judges.
func tallyOf(ms []mutantVerdict) reportTally {
	var t reportTally
	for _, m := range ms {
		t = t.with(m.Status)
	}
	return t
}

func (t reportTally) with(status string) reportTally {
	switch status {
	case statusKilled, statusLived:
		t.decided++
	case statusTimedOut, statusRunTimedOut:
		t.timedOut++
	case statusErrored:
		t.errored++
	case statusNotViable:
		t.notViable++
	}
	return t
}

// noVerdict reports whether a report holds no KILLED or LIVED mutant and at
// least one timed out, ERRORED or NOT VIABLE one — the report shape behind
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
