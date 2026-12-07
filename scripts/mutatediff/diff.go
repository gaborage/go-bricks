// Package main implements mutatediff, the diff-scoped mutation gate.
package main

import (
	"bufio"
	"fmt"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// lineRange is a half-open [Start, End) range of new-file line numbers. The
// json tags are load-bearing: cache.go persists these ranges, and a cached
// entry that decoded to zero values would look like "nothing was judged".
type lineRange struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,\d+)? \+(\d+)(?:,(\d+))? @@`)

// parseHunkRange reads the new-file side of a hunk header. ok=false for a
// non-hunk line, for a pure deletion (+n,0), which touches no new line, for a
// non-empty range starting at line 0, which no file has, and for a header whose
// numbers do not fit an int: the regexp only proves they are digits, so an
// out-of-range Atoi (which yields MaxInt) or a start+count past MaxInt would
// otherwise be silently turned into a wrapped, bogus range.
func parseHunkRange(line string) (lineRange, bool) {
	m := hunkRe.FindStringSubmatch(line)
	if m == nil {
		return lineRange{}, false
	}
	start, err := strconv.Atoi(m[1])
	if err != nil {
		return lineRange{}, false
	}
	count := 1
	if m[2] != "" {
		if count, err = strconv.Atoi(m[2]); err != nil {
			return lineRange{}, false
		}
	}
	// start == 0 is reachable only with a count, since the zero count is already
	// out: `@@ -1 +0 @@` means "no new lines" but its omitted count defaults to 1.
	if count == 0 || start == 0 || count > math.MaxInt-start {
		return lineRange{}, false
	}
	return lineRange{Start: start, End: start + count}, true
}

func parseUnifiedDiff(diff string) (map[string][]lineRange, error) {
	changes := map[string][]lineRange{}
	var current string
	sc := bufio.NewScanner(strings.NewReader(diff))
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "+++ b/"):
			current = strings.TrimPrefix(line, "+++ b/")
		case strings.HasPrefix(line, "+++ /dev/null"):
			current = ""
		case strings.HasPrefix(line, "@@"):
			if current == "" {
				continue
			}
			if r, ok := parseHunkRange(line); ok {
				changes[current] = append(changes[current], r)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("diff scan aborted: %w", err)
	}
	return changes, nil
}

func mutationScope(changes map[string][]lineRange) map[string][]lineRange {
	scoped := map[string][]lineRange{}
	for file, ranges := range changes {
		if !strings.HasSuffix(file, ".go") || strings.HasSuffix(file, "_test.go") {
			continue
		}
		// scripts/ is excluded: gremlins v0.5.x misverdicted this nested package
		// main, and its own unit tests are its net. testing/containers/ is excluded
		// because every file there but postgresql_config.go is //go:build
		// integration, so the default build holds almost none of the package and
		// v0.5.x could not gather its coverage. Neither exclusion has been
		// re-checked since (wiki/testing.md#mutation-gate).
		if strings.HasPrefix(file, "tools/") || strings.HasPrefix(file, "scripts/") || strings.HasPrefix(file, "testing/containers/") || strings.Contains(file, "testdata/") {
			continue
		}
		scoped[file] = ranges
	}
	return scoped
}

func packagesOf(files map[string][]lineRange) []string {
	seen := map[string]bool{}
	for file := range files {
		dir := filepath.ToSlash(filepath.Dir(file))
		if dir == "." {
			seen["."] = true
			continue
		}
		seen["./"+dir] = true
	}
	pkgs := make([]string, 0, len(seen))
	for p := range seen {
		pkgs = append(pkgs, p)
	}
	sort.Strings(pkgs)
	return pkgs
}
