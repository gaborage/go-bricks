// Package main implements mutatediff, the diff-scoped mutation gate.
package main

import (
	"bufio"
	"errors"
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

var hunkRe = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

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
	start, err := strconv.Atoi(m[2])
	if err != nil {
		return lineRange{}, false
	}
	count, ok := hunkCount(m[3])
	if !ok {
		return lineRange{}, false
	}
	// start == 0 is reachable only with a count, since the zero count is already
	// out: `@@ -1 +0 @@` means "no new lines" but its omitted count defaults to 1.
	if count == 0 || start == 0 || count > math.MaxInt-start {
		return lineRange{}, false
	}
	return lineRange{Start: start, End: start + count}, true
}

// hunkCount reads a hunk header's line count; an omitted one is 1.
func hunkCount(s string) (int, bool) {
	if s == "" {
		return 1, true
	}
	n, err := strconv.Atoi(s)
	return n, err == nil
}

// hunkBody is the number of old-side and new-side lines a hunk header
// promises; ok=false for a non-hunk line or a count that does not fit an int.
func hunkBody(line string) (oldLines, newLines int, ok bool) {
	m := hunkRe.FindStringSubmatch(line)
	if m == nil {
		return 0, 0, false
	}
	oldLines, oldOK := hunkCount(m[1])
	newLines, newOK := hunkCount(m[3])
	return oldLines, newLines, oldOK && newOK
}

// parseUnifiedDiff reads the new-file ranges of every hunk. Each hunk's body is
// consumed by the counts in its header, so a body line is never read as a
// header; anything it cannot read fails closed rather than leave hunks unjudged.
func parseUnifiedDiff(diff string) (map[string][]lineRange, error) {
	p := diffParser{changes: map[string][]lineRange{}}
	sc := bufio.NewScanner(strings.NewReader(diff))
	sc.Buffer(make([]byte, 1024*1024), 1024*1024)
	for sc.Scan() {
		if err := p.read(sc.Text()); err != nil {
			return nil, err
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("diff scan aborted: %w", err)
	}
	if p.oldLeft > 0 || p.newLeft > 0 {
		return nil, errors.New("the diff ends inside a hunk")
	}
	return p.changes, nil
}

// diffParser is parseUnifiedDiff's state: the file being read and how many
// body lines of the current hunk are still to come on each side.
type diffParser struct {
	changes          map[string][]lineRange
	current          string
	oldLeft, newLeft int
}

func (p *diffParser) read(line string) error {
	if p.oldLeft > 0 || p.newLeft > 0 {
		return p.consume(line)
	}
	switch {
	case strings.HasPrefix(line, "+++ "):
		path, err := headerPath(line)
		p.current = path
		return err
	case strings.HasPrefix(line, "@@"):
		var ok bool
		if p.oldLeft, p.newLeft, ok = hunkBody(line); !ok {
			return fmt.Errorf("unreadable hunk header %q", line)
		}
		if r, ok := parseHunkRange(line); ok && p.current != "" {
			p.changes[p.current] = append(p.changes[p.current], r)
		}
	}
	return nil
}

// consume counts one hunk body line against what its header promised. A
// "\ No newline at end of file" marker counts against neither side.
func (p *diffParser) consume(line string) error {
	switch {
	case strings.HasPrefix(line, "\\"):
	case strings.HasPrefix(line, "-") && p.oldLeft > 0:
		p.oldLeft--
	case strings.HasPrefix(line, "+") && p.newLeft > 0:
		p.newLeft--
	case strings.HasPrefix(line, " ") && p.oldLeft > 0 && p.newLeft > 0:
		p.oldLeft--
		p.newLeft--
	default:
		return fmt.Errorf("hunk body line %q does not match its header's counts", line)
	}
	return nil
}

// headerPath reads a "+++ " file header: the new path, or "" for a deletion.
func headerPath(line string) (string, error) {
	// git ends the header of a name holding a space with a TAB.
	name := strings.TrimSuffix(strings.TrimPrefix(line, "+++ "), "\t")
	switch {
	case name == "/dev/null":
		return "", nil
	case strings.HasPrefix(name, `"`):
		return "", fmt.Errorf("diff header %q: the file name has characters the gate cannot read (a tab, quote, backslash or newline); rename the file", line)
	case strings.HasPrefix(name, "b/"):
		return strings.TrimPrefix(name, "b/"), nil
	}
	// Any other prefix would leave every hunk unread and the gate judging
	// nothing, so it fails closed.
	return "", fmt.Errorf("unrecognized diff header %q: want +++ b/<path> or +++ /dev/null", line)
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
