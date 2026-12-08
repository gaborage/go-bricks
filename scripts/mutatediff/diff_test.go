package main

import (
	"math"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

const sampleDiff = `diff --git a/config/injection.go b/config/injection.go
index 1111111..2222222 100644
--- a/config/injection.go
+++ b/config/injection.go
@@ -25,0 +26,3 @@ func (c *Config) InjectInto(target any) error {
+	a := 1
+	b := 2
+	_ = a + b
@@ -40 +44 @@ func x() {
-	old := 1
+	new := 1
diff --git a/gone.go b/gone.go
deleted file mode 100644
--- a/gone.go
+++ /dev/null
@@ -1,2 +0,0 @@
-gone
-too
diff --git a/config/new_file.go b/config/new_file.go
new file mode 100644
--- /dev/null
+++ b/config/new_file.go
@@ -0,0 +1,2 @@
+package config
+var z = 3
`

func TestParseUnifiedDiffExtractsNewFileRanges(t *testing.T) {
	got, err := parseUnifiedDiff(sampleDiff)
	if err != nil {
		t.Fatalf("parseUnifiedDiff: %v", err)
	}
	want := map[string][]lineRange{
		"config/injection.go": {{Start: 26, End: 29}, {Start: 44, End: 45}},
		"config/new_file.go":  {{Start: 1, End: 3}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseUnifiedDiff = %#v, want %#v", got, want)
	}
}

func TestParseUnifiedDiffSkipsPureDeletionHunks(t *testing.T) {
	diff := "--- a/f.go\n+++ b/f.go\n@@ -10,2 +9,0 @@\n-x\n-y\n"
	got, err := parseUnifiedDiff(diff)
	if err != nil {
		t.Fatalf("parseUnifiedDiff: %v", err)
	}
	if len(got["f.go"]) != 0 {
		t.Errorf("pure deletion produced ranges: %#v", got)
	}
}

func TestMutationScopeFiltersNonTargets(t *testing.T) {
	in := map[string][]lineRange{
		"config/injection.go":            {{Start: 1, End: 2}},
		"config/injection_test.go":       {{Start: 1, End: 2}},
		"tools/migration/main.go":        {{Start: 1, End: 2}},
		"database/testdata/fixture.go":   {{Start: 1, End: 2}},
		"testdata/x.go":                  {{Start: 1, End: 2}},
		"internal/foo/mytestdata/gen.go": {{Start: 1, End: 2}},
		"wiki/testing.md":                {{Start: 1, End: 2}},
		"scripts/mutatediff/diff.go":     {{Start: 1, End: 2}},
		"testing/containers/rabbitmq.go": {{Start: 1, End: 2}},
		"testing/mocks/registry.go":      {{Start: 1, End: 2}},
	}
	got := mutationScope(in)
	want := map[string][]lineRange{
		"config/injection.go":            {{Start: 1, End: 2}},
		"internal/foo/mytestdata/gen.go": {{Start: 1, End: 2}},
		"scripts/mutatediff/diff.go":     {{Start: 1, End: 2}},
		"testing/mocks/registry.go":      {{Start: 1, End: 2}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("mutationScope = %#v, want %#v", got, want)
	}
}

func TestPackagesOfDedupesAndSorts(t *testing.T) {
	got := packagesOf(map[string][]lineRange{
		"database/query_builder.go": nil,
		"database/factory.go":       nil,
		"config/injection.go":       nil,
		"main.go":                   nil,
	})
	want := []string{".", "./config", "./database"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("packagesOf = %#v, want %#v", got, want)
	}
}

func TestParseUnifiedDiffErrorsOnScanFailure(t *testing.T) {
	if _, err := parseUnifiedDiff(strings.Repeat("x", 2<<20)); err == nil {
		t.Error("expected error for an oversized diff line")
	}
}

func TestParseHunkRangePinsNewSideBoundaries(t *testing.T) {
	tests := []struct {
		name   string
		line   string
		want   lineRange
		wantOK bool
	}{
		{"multi_line_hunk", "@@ -25,0 +26,3 @@ func x() {", lineRange{Start: 26, End: 29}, true},
		{"count_omitted_means_one", "@@ -40 +44 @@", lineRange{Start: 44, End: 45}, true},
		{"explicit_count_one", "@@ -40,1 +44,1 @@", lineRange{Start: 44, End: 45}, true},
		{"new_file_from_line_one", "@@ -0,0 +1,2 @@", lineRange{Start: 1, End: 3}, true},
		{"pure_deletion", "@@ -10,2 +9,0 @@", lineRange{}, false},
		{"empty_new_side_with_omitted_count", "@@ -1 +0 @@", lineRange{}, false},
		{"empty_new_side_with_explicit_zero_count", "@@ -1 +0,0 @@", lineRange{}, false},
		{"not_a_hunk_header", "@@ nonsense", lineRange{}, false},
		{"trailing_junk_before_at", "x@@ -1 +1 @@", lineRange{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseHunkRange(tt.line)
			if ok != tt.wantOK {
				t.Fatalf("parseHunkRange(%q) ok = %v, want %v", tt.line, ok, tt.wantOK)
			}
			if got != tt.want {
				t.Errorf("parseHunkRange(%q) = %+v, want %+v", tt.line, got, tt.want)
			}
		})
	}
}

// End is exclusive, so a 3-line hunk starting at 26 must cover exactly 26..28.
func TestParseHunkRangeEndIsExclusive(t *testing.T) {
	got, ok := parseHunkRange("@@ -25,0 +26,3 @@")
	if !ok {
		t.Fatal("parseHunkRange rejected a valid hunk")
	}
	if got.Start != 26 {
		t.Errorf("first line = %d, want 26", got.Start)
	}
	if got.End-1 != 28 {
		t.Errorf("last line = %d, want 28", got.End-1)
	}
	if got.End-got.Start != 3 {
		t.Errorf("span = %d, want 3", got.End-got.Start)
	}
}

func TestParseHunkRangeRejectsUnrepresentableHeaders(t *testing.T) {
	const tooBig = "99999999999999999999999" // parses to MaxInt with ErrRange
	maxInt := strconv.Itoa(math.MaxInt)
	tests := []struct {
		name string
		line string
	}{
		{"count_out_of_int_range", "@@ -1,1 +1," + tooBig + " @@"},
		{"count_out_of_int_range_at_line_zero", "@@ -1,1 +0," + tooBig + " @@"},
		{"start_out_of_int_range", "@@ -1,1 +" + tooBig + ",1 @@"},
		{"start_plus_count_overflows", "@@ -1,1 +" + maxInt + ",2 @@"},
		{"implicit_count_overflows_at_max_start", "@@ -1,1 +" + maxInt + " @@"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := parseHunkRange(tt.line)
			if ok {
				t.Errorf("parseHunkRange(%q) = %#v, true; want ok=false", tt.line, got)
			}
			if got != (lineRange{}) {
				t.Errorf("parseHunkRange(%q) range = %#v, want zero value", tt.line, got)
			}
		})
	}
}

func TestParseHunkRangeAcceptsTheLargestRepresentableHeader(t *testing.T) {
	line := "@@ -1,1 +" + strconv.Itoa(math.MaxInt-1) + ",1 @@"
	got, ok := parseHunkRange(line)
	if !ok {
		t.Fatalf("parseHunkRange(%q) = _, false; want ok=true", line)
	}
	want := lineRange{Start: math.MaxInt - 1, End: math.MaxInt}
	if got != want {
		t.Errorf("parseHunkRange(%q) = %#v, want %#v", line, got, want)
	}
}

// TestParseUnifiedDiffHandlesUnrepresentableHunks: a count that does not fit
// an int leaves the body length unknown, so the parse fails closed; a range
// that overflows only on start+count is skipped once its body is consumed.
func TestParseUnifiedDiffHandlesUnrepresentableHunks(t *testing.T) {
	_, err := parseUnifiedDiff("--- a/f.go\n+++ b/f.go\n@@ -1,1 +0,99999999999999999999999 @@\n+x\n")
	if err == nil || !strings.Contains(err.Error(), "unreadable hunk header") {
		t.Errorf("err = %v, want an unreadable-hunk failure", err)
	}
	diff := "--- a/f.go\n+++ b/f.go\n" +
		"@@ -9,0 +" + strconv.Itoa(math.MaxInt) + ",2 @@\n+y\n+z\n" +
		"@@ -20,0 +21,2 @@\n+ok1\n+ok2\n"
	got, err := parseUnifiedDiff(diff)
	if err != nil {
		t.Fatalf("parseUnifiedDiff: %v", err)
	}
	want := map[string][]lineRange{"f.go": {{Start: 21, End: 23}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseUnifiedDiff = %#v, want %#v", got, want)
	}
}

// TestParseUnifiedDiffFailsClosedOnAnUnreadableHeader: a header it cannot read
// would leave every hunk unjudged.
func TestParseUnifiedDiffFailsClosedOnAnUnreadableHeader(t *testing.T) {
	cases := []struct {
		name    string
		diff    string
		wantErr string
	}{
		{
			name:    "unknown_prefix",
			diff:    "diff --git old/a/x.go new/b/x.go\n--- old/a/x.go\n+++ new/b/x.go\n@@ -1 +1 @@\n-a\n+b\n",
			wantErr: `unrecognized diff header "+++ new/b/x.go": want +++ b/<path> or +++ /dev/null`,
		},
		{
			name:    "quoted_name",
			diff:    "--- \"a/x\\ty.go\"\n+++ \"b/x\\ty.go\"\n@@ -1 +1 @@\n-a\n+b\n",
			wantErr: `diff header "+++ \"b/x\\ty.go\"": the file name has characters the gate cannot read (a tab, quote, backslash or newline); rename the file`,
		},
		{name: "body_shorter_than_its_header", diff: "--- a/x.go\n+++ b/x.go\n@@ -1,2 +1 @@\n-a\n+b\n", wantErr: "the diff ends inside a hunk"},
		{name: "removed_line_with_no_old_side", diff: "--- a/x.go\n+++ b/x.go\n@@ -0,0 +1 @@\n-x\n+y\n", wantErr: `hunk body line "-x" does not match its header's counts`},
		{name: "added_line_with_no_new_side", diff: "--- a/x.go\n+++ b/x.go\n@@ -1 +0,0 @@\n+y\n-x\n", wantErr: `hunk body line "+y" does not match its header's counts`},
		{name: "context_line_with_no_old_side", diff: "--- a/x.go\n+++ b/x.go\n@@ -0,0 +1 @@\n x\n", wantErr: `hunk body line " x" does not match its header's counts`},
		{name: "context_line_with_no_new_side", diff: "--- a/x.go\n+++ b/x.go\n@@ -1 +0,0 @@\n x\n", wantErr: `hunk body line " x" does not match its header's counts`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseUnifiedDiff(tc.diff)
			if err == nil || err.Error() != tc.wantErr {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

// TestParseUnifiedDiffConsumesHunkBodiesByCount: body lines that look like
// headers stay body, a no-newline marker counts against neither side, and a
// file with several hunks hands over cleanly to the next file.
func TestParseUnifiedDiffConsumesHunkBodiesByCount(t *testing.T) {
	const diff = "diff --git a/q.go b/q.go\n--- a/q.go\n+++ b/q.go\n" +
		"@@ -3 +3 @@\n--- old sql comment\n+++ counter\n" +
		"@@ -9,0 +10,2 @@\n+x\n+y\n\\ No newline at end of file\n" +
		"@@ -20,2 +21,0 @@\n-gone\n-gone\n" +
		"diff --git a/r.go b/r.go\n--- a/r.go\n+++ b/r.go\n@@ -1 +1 @@\n-a\n\\ No newline at end of file\n+b\n\\ No newline at end of file\n"
	got, err := parseUnifiedDiff(diff)
	if err != nil {
		t.Fatalf("parseUnifiedDiff: %v", err)
	}
	want := map[string][]lineRange{
		"q.go": {{Start: 3, End: 4}, {Start: 10, End: 12}},
		"r.go": {{Start: 1, End: 2}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseUnifiedDiff = %#v, want %#v", got, want)
	}
}

// TestParseUnifiedDiffDropsTheTabAfterANameWithASpace: git ends such a header
// with a TAB, which would otherwise keep the name from ending in .go.
func TestParseUnifiedDiffDropsTheTabAfterANameWithASpace(t *testing.T) {
	got, err := parseUnifiedDiff("--- a/my file.go\t\n+++ b/my file.go\t\n@@ -1 +1 @@\n-a\n+b\n")
	if err != nil || !reflect.DeepEqual(got, map[string][]lineRange{"my file.go": {{Start: 1, End: 2}}}) {
		t.Errorf("parseUnifiedDiff = %#v, %v; want my file.go line 1", got, err)
	}
}
