package main

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

// shardReport carries the per-package gremlins fields the merge aggregates.
// Unknown fields are ignored; files entries pass through verbatim (the
// baseline loop has already prefixed file_name with the package dir), but they
// must also decode as the engine's file/mutation shape: a shard whose entries
// do not is skipped as unparsable. The engine has no top-level TIMED OUT or
// ERRORED counter, so tally counts them from the mutations.
type shardReport struct {
	MutantsTotal      *int              `json:"mutants_total"`
	MutantsKilled     int               `json:"mutants_killed"`
	MutantsLived      int               `json:"mutants_lived"`
	MutantsNotCovered int               `json:"mutants_not_covered"`
	MutantsNotViable  int               `json:"mutants_not_viable"`
	Files             []json.RawMessage `json:"files"`
	tally             reportTally
}

type mergedReport struct {
	MutantsKilled        int               `json:"mutants_killed"`
	MutantsLived         int               `json:"mutants_lived"`
	MutantsNotCovered    int               `json:"mutants_not_covered"`
	MutantsNotViable     int               `json:"mutants_not_viable"`
	MutantsTimedOut      int               `json:"mutants_timed_out"`
	MutantsErrored       int               `json:"mutants_errored"`
	ShardsWithoutVerdict int               `json:"shards_without_verdict"`
	ShardsSkipped        int               `json:"shards_skipped"`
	TestEfficacy         float64           `json:"test_efficacy"`
	MutationsCoverage    float64           `json:"mutations_coverage"`
	Files                []json.RawMessage `json:"files"`
}

// readShard loads and validates one shard; ok=false means skip (already
// warned). Identity keys on mutants_total — the baseline loop's jq rewrite
// normalizes files to [] on any parseable JSON, so files proves nothing.
// Counter sanity: non-negative, and killed, lived and not viable together
// cannot exceed the total, which gremlins computes as their sum; NOT COVERED,
// TIMED OUT and ERRORED are counted outside the total.
func readShard(p string, out io.Writer) (shardReport, bool) {
	var s shardReport
	data, err := os.ReadFile(p) // #nosec G304 -- paths come from a glob over the loop's own report dir
	if err != nil {
		fmt.Fprintf(out, "WARN: skipping unreadable shard %s: %v\n", p, err)
		return s, false
	}
	if err = json.Unmarshal(data, &s); err != nil {
		fmt.Fprintf(out, "WARN: skipping unparsable shard %s: %v\n", p, err)
		return s, false
	}
	if s.MutantsTotal == nil {
		fmt.Fprintf(out, "WARN: skipping %s: JSON but not a gremlins report\n", p)
		return s, false
	}
	if *s.MutantsTotal < 0 || s.MutantsKilled < 0 || s.MutantsLived < 0 || s.MutantsNotCovered < 0 ||
		s.MutantsNotViable < 0 {
		fmt.Fprintf(out, "WARN: skipping %s: counters violate gremlins invariants\n", p)
		return s, false
	}
	// Checked subtraction instead of summing — a sum of near-MaxInt counters
	// wraps negative and would sneak past a plain comparison. NOT COVERED is
	// deliberately absent: gremlins counts it OUTSIDE mutants_total (real
	// capture: total=356 with killed=330, lived=26, not_covered=42) — including
	// it here silently rejected 49 of 54 shards in the first production merge.
	remaining := *s.MutantsTotal
	for _, c := range []int{s.MutantsKilled, s.MutantsLived, s.MutantsNotViable} {
		if c > remaining {
			fmt.Fprintf(out, "WARN: skipping %s: counters violate gremlins invariants\n", p)
			return s, false
		}
		remaining -= c
	}
	if s.tally, err = tallyReport(data); err != nil {
		fmt.Fprintf(out, "WARN: skipping unparsable shard %s: %v\n", p, err)
		return s, false
	}
	return s, true
}

// accumulateShards folds every shard except absOut into merged, in the order
// given. The error names the first shard whose counters would wrap the
// aggregate; merged is then left partially folded and must not be written.
func accumulateShards(merged *mergedReport, paths []string, absOut string, out io.Writer) (readable, skipped int, err error) {
	for _, p := range paths {
		if abs, absErr := filepath.Abs(p); absErr == nil && abs == absOut {
			continue // never slurp our own output on a re-run
		}
		s, ok := readShard(p, out)
		if !ok {
			skipped++
			continue
		}
		counters := []struct {
			sum *int
			add int
		}{
			{&merged.MutantsKilled, s.MutantsKilled},
			{&merged.MutantsLived, s.MutantsLived},
			{&merged.MutantsNotCovered, s.MutantsNotCovered},
			{&merged.MutantsNotViable, s.MutantsNotViable},
			{&merged.MutantsTimedOut, s.tally.timedOut},
			{&merged.MutantsErrored, s.tally.errored},
		}
		for _, c := range counters {
			if *c.sum > math.MaxInt-c.add {
				return readable, skipped, fmt.Errorf(
					"aggregate counters would overflow at %s — refusing to write a corrupt report", p)
			}
		}
		readable++
		if s.tally.class() != pkgJudged {
			merged.ShardsWithoutVerdict++
		}
		for _, c := range counters {
			*c.sum += c.add
		}
		merged.Files = append(merged.Files, s.Files...)
	}
	return readable, skipped, nil
}

// setRates derives the two percentages from the folded counters. Efficacy is
// over verdicted mutants only; coverage is over every mutant seen. The
// denominators are summed in float64: accumulateShards bounds each counter, but
// nothing bounds their sum, and an int sum of near-MaxInt counters wraps
// negative — which reads as "nothing seen" and silently zeroes the rate.
// float64 has no failure mode to report here, so it is preferred over
// extending the checked arithmetic into this write-only helper.
func setRates(merged *mergedReport) {
	killed := float64(merged.MutantsKilled)
	lived := float64(merged.MutantsLived)
	notCovered := float64(merged.MutantsNotCovered)
	if verdicted := killed + lived; verdicted > 0 {
		merged.TestEfficacy = killed * 100 / verdicted
	}
	if seen := killed + lived + notCovered; seen > 0 {
		merged.MutationsCoverage = (killed + lived) * 100 / seen
	}
}

// mergeShards aggregates every *.json shard in dir into a single report at
// outPath. An unparsable shard is skipped with a WARN (the baseline is
// advisory; one bad shard must not erase the rest). Zero readable shards is
// an error — writing an empty report would silently pass downstream guards.
func mergeShards(dir, outPath string, out io.Writer) int {
	paths, err := filepath.Glob(filepath.Join(dir, "*.json")) // Glob returns lexicographic order
	if err != nil {
		return fail("%v", err)
	}

	absOut, err := filepath.Abs(outPath)
	if err != nil {
		return fail("%v", err)
	}

	var merged mergedReport
	merged.Files = []json.RawMessage{}
	readable, skipped, err := accumulateShards(&merged, paths, absOut, out)
	if err != nil {
		return fail("%v", err)
	}
	if readable == 0 {
		return fail("no readable shards in %s — refusing to write an empty report", dir)
	}
	merged.ShardsSkipped = skipped
	setRates(&merged)

	encoded, err := json.Marshal(merged)
	if err != nil {
		return fail("%v", err)
	}
	if err := os.WriteFile(outPath, encoded, 0o600); err != nil {
		return fail("%v", err)
	}
	fmt.Fprintf(out, "baseline: killed=%d lived=%d not_covered=%d not_viable=%d timed_out=%d errored=%d efficacy=%.0f%% "+
		"(from %d shards, %d skipped, %d without a verdict)\n",
		merged.MutantsKilled, merged.MutantsLived, merged.MutantsNotCovered, merged.MutantsNotViable,
		merged.MutantsTimedOut, merged.MutantsErrored,
		math.Floor(merged.TestEfficacy), readable, merged.ShardsSkipped, merged.ShardsWithoutVerdict)
	return 0
}
