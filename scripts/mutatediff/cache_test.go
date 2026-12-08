package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	appPkg     = "./app"
	appSource  = "app/app.go"
	appTest    = "app/app_test.go"
	libSource  = "lib/lib.go"
	testEngine = "go run example.com/engine@v1.0.0"
)

// moduleFiles is a compilable two-package module: app depends on lib, so a
// change to lib must invalidate app's cached verdict even though app's own files
// are untouched.
func moduleFiles() map[string]string {
	return map[string]string{
		"go.mod":                 "module example.com/m\n\ngo 1.24\n",
		libSource:                "package lib\n\n// Double returns n doubled.\nfunc Double(n int) int { return n * 2 }\n",
		appSource:                "package app\n\nimport \"example.com/m/lib\"\n\n// Quad returns n quadrupled.\nfunc Quad(n int) int { return lib.Double(lib.Double(n)) }\n",
		appTest:                  "package app\n\nimport \"testing\"\n\nfunc TestQuad(t *testing.T) {\n\tif Quad(2) != 8 {\n\t\tt.Fatal(\"quad\")\n\t}\n}\n",
		"app/testdata/gold.json": "{\"want\":8}\n",
	}
}

// cacheFixture is one simulated `make mutate` invocation over a throwaway
// module. reload rebuilds the cache the way a *second* invocation would: fresh
// package graph, fresh fingerprint, same directory on disk.
type cacheFixture struct {
	root    string
	engine  string
	changed map[string][]lineRange
	fp      *fingerprinter
	cache   *resultCache
	out     *bytes.Buffer
}

func newCacheFixture(t *testing.T) *cacheFixture {
	t.Helper()
	// Deterministic module resolution: an inherited GOWORK pointing at the
	// go-bricks workspace would reject a module living in the temp directory.
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	root := writeModule(t, moduleFiles())
	t.Chdir(root)
	f := &cacheFixture{
		root:   root,
		engine: testEngine,
		changed: map[string][]lineRange{
			appSource: {{Start: 5, End: 9}},
		},
		out: &bytes.Buffer{},
	}
	f.reload(t)
	return f
}

// writeModule builds a throwaway module that is also its own git repository,
// because repoRoot asks git for the top level. The `git init` is what keeps
// TestResultCacheDisablesItselfOnAnUnlistableTree honest — without it the cache
// would be nil because the root never resolved, and that test would pass without
// reaching the `go list` seam it claims to pin — and it stops a TMPDIR nested in
// a real checkout from resolving to that checkout instead.
func writeModule(t *testing.T, files map[string]string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	isolateGit(t)
	git(t, root, "init", "-q")
	for name, body := range files {
		writeFile(t, root, name, body)
	}
	return root
}

func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o750))
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
}

func (f *cacheFixture) reload(t *testing.T) {
	t.Helper()
	f.out.Reset()
	fp, err := newFingerprinter(t.Context(), f.root, f.engine, "")
	require.NoError(t, err)
	f.fp = fp
	f.cache = newResultCache(f.root)
}

// key fingerprints ./app as the tree stands now.
func (f *cacheFixture) key(t *testing.T) string {
	t.Helper()
	now, err := f.fp.keyFor(appPkg)
	require.NoError(t, err)
	return now.key
}

// entryPath returns the single stored entry, failing loudly when the count is
// not one — a test that silently found zero entries would assert nothing.
func (f *cacheFixture) entryPath(t *testing.T) string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(f.root, cacheDirName, "*.json"))
	require.NoError(t, err)
	require.Len(t, matches, 1)
	return matches[0]
}

func TestResultCacheMissesUntilStoredThenHits(t *testing.T) {
	f := newCacheFixture(t)
	require.False(t, f.cache.hit(appPkg, f.key(t), f.changed), "an empty cache must never hit")
	f.cache.store(appPkg, f.key(t), f.changed, f.out)
	f.reload(t)
	require.True(t, f.cache.hit(appPkg, f.key(t), f.changed), "identical inputs must hit: %s", f.out.String())
}

// TestResultCacheInvalidation is the gate's real contract: every input that can
// change a verdict must move the key, and every doubt must resolve to a miss.
func TestResultCacheInvalidation(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(t *testing.T, f *cacheFixture)
		wantHit bool
	}{
		{
			name:    "untouched_tree_hits",
			mutate:  func(*testing.T, *cacheFixture) {},
			wantHit: true,
		},
		{
			name: "changed_package_source_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				writeFile(t, f.root, appSource, "package app\n\nimport \"example.com/m/lib\"\n\n// Quad returns n quadrupled.\nfunc Quad(n int) int { return lib.Double(n) * 2 }\n")
			},
		},
		{
			name: "changed_package_test_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				writeFile(t, f.root, appTest, "package app\n\nimport \"testing\"\n\nfunc TestQuad(t *testing.T) {\n\tif Quad(3) != 12 {\n\t\tt.Fatal(\"quad\")\n\t}\n}\n")
			},
		},
		{
			name: "changed_dependency_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				writeFile(t, f.root, libSource, "package lib\n\n// Double returns n doubled.\nfunc Double(n int) int { return n + n }\n")
			},
		},
		{
			// A dependency that does not load leaves the package without a key.
			name: "unparsable_dependency_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				writeFile(t, f.root, libSource, "package lib\n\nthis is not go\n")
			},
		},
		{
			// The key is content-only: a fresh clone has new modification times.
			name: "retimed_source_hits",
			mutate: func(t *testing.T, f *cacheFixture) {
				stamp := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
				require.NoError(t, os.Chtimes(filepath.Join(f.root, appSource), stamp, stamp))
			},
			wantHit: true,
		},
		{
			name: "new_file_in_dependency_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				writeFile(t, f.root, "lib/helper.go", "package lib\n\n// Triple returns n tripled.\nfunc Triple(n int) int { return n * 3 }\n")
			},
		},
		{
			name: "changed_testdata_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				writeFile(t, f.root, "app/testdata/gold.json", "{\"want\":12}\n")
			},
		},
		{
			name: "changed_go_mod_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				writeFile(t, f.root, "go.mod", "module example.com/m\n\ngo 1.24\n\n// pin bumped\n")
			},
		},
		{
			// Checksums only, and rewritten by the engine's toolchain resolution:
			// keying on it would miss every package on the run after.
			name: "changed_go_work_sum_hits",
			mutate: func(t *testing.T, f *cacheFixture) {
				writeFile(t, f.root, "go.work.sum", "example.com/x v1.0.0 h1:abc=\n")
			},
			wantHit: true,
		},
		{
			name: "new_engine_config_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				writeFile(t, f.root, ".gremlins.yaml", "unleash:\n  workers: 4\n")
			},
		},
		{
			name: "changed_engine_version_misses",
			mutate: func(_ *testing.T, f *cacheFixture) {
				f.engine = "go run example.com/engine@v1.1.0"
			},
		},
		{
			name: "widened_line_range_misses",
			mutate: func(_ *testing.T, f *cacheFixture) {
				f.changed[appSource] = []lineRange{{Start: 5, End: 12}}
			},
		},
		{
			name: "narrowed_line_range_hits",
			mutate: func(_ *testing.T, f *cacheFixture) {
				f.changed[appSource] = []lineRange{{Start: 6, End: 8}}
			},
			wantHit: true,
		},
		{
			name: "newly_changed_file_in_package_misses",
			mutate: func(_ *testing.T, f *cacheFixture) {
				f.changed["app/extra.go"] = []lineRange{{Start: 1, End: 2}}
			},
		},
		{
			name: "newly_changed_file_outside_package_hits",
			mutate: func(_ *testing.T, f *cacheFixture) {
				// ./app's engine run can only judge files under app/, so a change
				// elsewhere is ./lib's problem, not a reason to re-run ./app.
				f.changed[libSource] = []lineRange{{Start: 4, End: 5}}
			},
			wantHit: true,
		},
		{
			name: "corrupt_entry_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				require.NoError(t, os.WriteFile(f.entryPath(t), []byte("{not json"), 0o600))
			},
		},
		{
			name: "truncated_entry_misses",
			mutate: func(t *testing.T, f *cacheFixture) {
				require.NoError(t, os.WriteFile(f.entryPath(t), nil, 0o600))
			},
		},
		{
			name:   "schema_mismatch_misses",
			mutate: rewriteEntry(func(e *cacheEntry) { e.Schema = cacheSchema + 1 }),
		},
		{
			name:   "key_mismatch_misses",
			mutate: rewriteEntry(func(e *cacheEntry) { e.Key = "not-the-key" }),
		},
		{
			name:   "package_mismatch_misses",
			mutate: rewriteEntry(func(e *cacheEntry) { e.Package = "./somewhere-else" }),
		},
		{
			name:   "expired_entry_misses",
			mutate: rewriteEntry(func(e *cacheEntry) { e.Stored = time.Now().Add(-cacheTTL - time.Hour) }),
		},
		{
			name:   "future_dated_entry_misses",
			mutate: rewriteEntry(func(e *cacheEntry) { e.Stored = time.Now().Add(24 * time.Hour) }),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newCacheFixture(t)
			require.False(t, f.cache.hit(appPkg, f.key(t), f.changed))
			f.cache.store(appPkg, f.key(t), f.changed, f.out)
			require.FileExists(t, f.entryPath(t))

			tt.mutate(t, f)
			f.reload(t)

			now, keyErr := f.fp.keyFor(appPkg)
			assert.Equal(t, tt.wantHit, keyErr == nil && f.cache.hit(appPkg, now.key, f.changed), "output: %s", f.out.String())
		})
	}
}

// rewriteEntry edits the stored entry in place, which is how a schema bump, a
// filename collision, or a stale clock reaches the lookup.
func rewriteEntry(edit func(*cacheEntry)) func(*testing.T, *cacheFixture) {
	return func(t *testing.T, f *cacheFixture) {
		t.Helper()
		p := f.entryPath(t)
		raw, err := os.ReadFile(p) // #nosec G304 -- test-owned temp path
		require.NoError(t, err)
		var e cacheEntry
		require.NoError(t, json.Unmarshal(raw, &e))
		edit(&e)
		updated, err := json.Marshal(e)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(p, updated, 0o600))
	}
}

// TestResultCacheDisablesItselfOnAnUnlistableTree pins rule 4 at the widest
// seam: if the package graph cannot be built, there is no cache at all rather
// than a cache with silent holes in its dependency closure.
func TestResultCacheDisablesItselfOnAnUnlistableTree(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	files := moduleFiles()
	delete(files, "go.mod") // no module: `go list ./...` cannot resolve anything

	root := writeModule(t, files)
	t.Chdir(root)

	fp, err := newFingerprinter(t.Context(), root, testEngine, "")
	require.Error(t, err, "a tree go list cannot resolve must not produce a fingerprinter")
	// Attribution: the failure must come from the `go list` seam this test names,
	// not from an earlier step failing for its own reasons. The second assertion
	// is what proves go list's stderr survives into the error — without capturing
	// it the message ends at "exit status 1" and diagnoses nothing.
	assert.Contains(t, err.Error(), "go list for the package fingerprint")
	assert.Contains(t, err.Error(), "main module", "go list's own diagnostic must reach the error")
	var out bytes.Buffer
	cache := resolveCache(true, fp, &out)
	require.Nil(t, cache, "no fingerprinter must mean no cache")
	assert.False(t, cache.hit(appPkg, "key", map[string][]lineRange{}), "a disabled cache must never hit")

	// run's wrapper turns the same failure into one WARN and goes on.
	assert.Nil(t, fingerprintOrWarn(t.Context(), root, testEngine, "", &out))
	assert.Contains(t, out.String(), "WARN: cannot fingerprint the tree (go list for the package fingerprint")
	assert.Contains(t, out.String(), "edits made during the run cannot be detected")
}

// TestResultCacheRootsAtTheRepositoryTopLevel pins the path space. The changed
// -line map is built from `git diff`, whose paths are repo-root relative, so the
// root must be the git top level no matter which directory the tool ran from.
func TestResultCacheRootsAtTheRepositoryTopLevel(t *testing.T) {
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	root := writeModule(t, moduleFiles())
	t.Chdir(filepath.Join(root, "app"))

	got, err := repoRoot(t.Context())
	require.NoError(t, err)
	assert.Equal(t, root, got, "the root must be the repository top level, not the working directory")
	assert.Equal(t, filepath.Join(root, cacheDirName), newResultCache(got).dir, "one cache directory at the top level, not one per invocation directory")
}

// TestMutateAllFailsWhenThePackageMovesMidRun: the engine tests mutants in the
// live module, so an edit while it runs voids the run, with or without the
// cache — and so does a source file whose content is back where it was but
// whose modification time moved. The fake engine edits or re-times the named
// file and writes a report with one KILLED mutant on a changed line, which is
// what lets a clean run be cached.
func TestMutateAllFailsWhenThePackageMovesMidRun(t *testing.T) {
	const moved = "./app changed while it was being mutated"
	tests := []struct {
		name       string
		pkg        string
		mode       string // fake engine mode; empty means touch
		edit       string // repo-relative file the engine touches; empty touches nothing
		noCache    bool
		wantErr    bool
		wantWarn   bool
		wantCached bool
	}{
		{name: "go_file_edit_fails", pkg: appPkg, edit: appSource, wantErr: true},
		{name: "go_file_edit_fails_without_cache", pkg: appPkg, edit: appSource, noCache: true, wantErr: true},
		{name: "dependency_edit_fails", pkg: appPkg, edit: libSource, wantErr: true},
		{name: "go_mod_edit_fails", pkg: appPkg, edit: "go.mod", wantErr: true},
		// go.work.sum is not an input; the engine's own toolchain resolution writes it.
		{name: "go_work_sum_edit_passes", pkg: appPkg, edit: "go.work.sum", wantCached: true},
		{name: "untouched_tree_passes", pkg: appPkg, wantCached: true},
		{name: "go_file_retimed_fails", pkg: appPkg, mode: "chtime", edit: appSource, wantErr: true},
		{name: "go_mod_retimed_fails", pkg: appPkg, mode: "chtime", edit: "go.mod", wantErr: true},
		// testdata/ is content-only: a test may rewrite a fixture with identical bytes.
		{name: "testdata_retimed_passes", pkg: appPkg, mode: "chtime", edit: "app/testdata/gold.json", wantCached: true},
		{name: "unfingerprinted_file_edit_passes", pkg: appPkg, edit: "app/scratch.txt", wantCached: true},
		{name: "unlisted_package_warns_and_runs", pkg: "./nope", edit: appSource, wantWarn: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newCacheFixture(t)
			mode := tt.mode
			if mode == "" {
				mode = "touch"
			}
			engine := helperEngine(t, mode)
			t.Setenv(helperReportEnv, appReport(statusKilled))
			if tt.edit != "" {
				t.Setenv(helperFileEnv, filepath.Join(f.root, filepath.FromSlash(tt.edit)))
			}
			var out bytes.Buffer
			gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: f.changed, fp: f.fp, cache: f.cache, out: &out}
			if tt.noCache {
				gr.cache = nil
			}
			_, err := gr.mutateAll(t.Context(), []string{tt.pkg})
			if tt.wantErr {
				require.Error(t, err, "output: %s", out.String())
				assert.Contains(t, err.Error(), moved)
				assert.Contains(t, err.Error(), "(git status shows what moved; a test killed mid-run can leave files behind)")
			} else {
				require.NoError(t, err, "output: %s", out.String())
			}
			assert.Equal(t, tt.wantWarn, strings.Contains(out.String(), "edits made while it runs cannot be detected"), "output: %s", out.String())
			matches, globErr := filepath.Glob(filepath.Join(f.root, cacheDirName, "*.json"))
			require.NoError(t, globErr)
			assert.Equal(t, tt.wantCached, len(matches) == 1, "cache entries: %v", matches)
		})
	}
}

// TestMutateAllSkipsTheEngineOnACacheHit is the end-to-end proof that a hit
// really replaces work: the engine here is `false`, which fails on any
// invocation, so the run can only succeed by never reaching it.
func TestMutateAllSkipsTheEngineOnACacheHit(t *testing.T) {
	f := newCacheFixture(t)
	require.False(t, f.cache.hit(appPkg, f.key(t), f.changed))
	f.cache.store(appPkg, f.key(t), f.changed, f.out)
	f.reload(t)

	var out bytes.Buffer
	gr := &gateRun{
		engineArgs:  []string{"false"},
		reportDir:   t.TempDir(),
		changed:     f.changed,
		engineFlags: engineFlags(defaultCeilingFloor, 1, testMergeBase),
		fp:          f.fp,
		cache:       f.cache,
		out:         &out,
	}
	v, err := gr.mutateAll(t.Context(), []string{appPkg})
	require.NoError(t, err, "the engine must not have been invoked; output: %s", out.String())
	assert.Contains(t, out.String(), "./app cached PASS (skipped)")
	assert.Empty(t, v.failures)
	assert.Empty(t, v.warnings)
	assert.Empty(t, v.unjudged)

	// The inverse pins that the skip is what saved it: without a cache the same
	// package reaches the failing engine.
	gr.cache = nil
	_, err = gr.mutateAll(t.Context(), []string{appPkg})
	require.Error(t, err, "an uncached package must still reach the engine")
}

func TestNilResultCacheIsInert(t *testing.T) {
	var out bytes.Buffer
	var cache *resultCache
	assert.False(t, cache.hit(appPkg, "key", map[string][]lineRange{}))
	assert.NotPanics(t, func() { cache.store(appPkg, "key", map[string][]lineRange{}, &out) })
	assert.Empty(t, out.String())
}

func TestRangesCoveredEnforcesSubsetRule(t *testing.T) {
	tests := []struct {
		name   string
		now    map[string][]lineRange
		cached map[string][]lineRange
		want   bool
	}{
		{
			name:   "exact_match_hits",
			now:    map[string][]lineRange{"a.go": {{Start: 10, End: 14}}},
			cached: map[string][]lineRange{"a.go": {{Start: 10, End: 14}}},
			want:   true,
		},
		{
			name:   "strict_subset_hits",
			now:    map[string][]lineRange{"a.go": {{Start: 11, End: 13}}},
			cached: map[string][]lineRange{"a.go": {{Start: 10, End: 14}}},
			want:   true,
		},
		{
			name:   "subset_spanning_two_cached_ranges_hits",
			now:    map[string][]lineRange{"a.go": {{Start: 10, End: 11}, {Start: 20, End: 21}}},
			cached: map[string][]lineRange{"a.go": {{Start: 10, End: 14}, {Start: 18, End: 22}}},
			want:   true,
		},
		{
			name:   "widened_line_range_misses",
			now:    map[string][]lineRange{"a.go": {{Start: 10, End: 15}}},
			cached: map[string][]lineRange{"a.go": {{Start: 10, End: 14}}},
		},
		{
			name:   "range_shifted_by_one_line_misses",
			now:    map[string][]lineRange{"a.go": {{Start: 9, End: 13}}},
			cached: map[string][]lineRange{"a.go": {{Start: 10, End: 14}}},
		},
		{
			name:   "gap_between_cached_ranges_misses",
			now:    map[string][]lineRange{"a.go": {{Start: 10, End: 20}}},
			cached: map[string][]lineRange{"a.go": {{Start: 10, End: 14}, {Start: 15, End: 20}}},
		},
		{
			name:   "unjudged_file_misses",
			now:    map[string][]lineRange{"a.go": {{Start: 10, End: 11}}, "b.go": {{Start: 1, End: 2}}},
			cached: map[string][]lineRange{"a.go": {{Start: 10, End: 14}}},
		},
		{
			name:   "extra_cached_file_still_hits",
			now:    map[string][]lineRange{"a.go": {{Start: 10, End: 11}}},
			cached: map[string][]lineRange{"a.go": {{Start: 10, End: 14}}, "b.go": {{Start: 1, End: 9}}},
			want:   true,
		},
		{
			name:   "nothing_to_judge_hits",
			now:    map[string][]lineRange{},
			cached: map[string][]lineRange{"a.go": {{Start: 10, End: 14}}},
			want:   true,
		},
		{
			name: "empty_cache_misses",
			now:  map[string][]lineRange{"a.go": {{Start: 10, End: 11}}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, rangesCovered(tt.now, tt.cached))
		})
	}
}

func TestScopedRangesSelectsThePackagesOwnFiles(t *testing.T) {
	changed := map[string][]lineRange{
		"database/factory.go":     {{Start: 1, End: 2}},
		"database/types/spec.go":  {{Start: 3, End: 4}},
		"databaseutil/helper.go":  {{Start: 5, End: 6}},
		"config/injection.go":     {{Start: 7, End: 8}},
		"root.go":                 {{Start: 9, End: 10}},
		"database/types/more.go":  {{Start: 11, End: 12}},
		"databases/decoy/file.go": {{Start: 13, End: 14}},
	}
	tests := []struct {
		name string
		pkg  string
		want []string
	}{
		{
			// Neither database/types, its own package, nor databaseutil or
			// databases, which only share a prefix.
			name: "package_takes_only_its_own_directory",
			pkg:  "./database",
			want: []string{"database/factory.go"},
		},
		{
			name: "subpackage_takes_only_its_own_files",
			pkg:  "./database/types",
			want: []string{"database/types/more.go", "database/types/spec.go"},
		},
		{name: "root_package_takes_only_root_files", pkg: ".", want: []string{"root.go"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scopedRanges(tt.pkg, changed)
			files := make([]string, 0, len(got))
			for f := range got {
				files = append(files, f)
			}
			assert.ElementsMatch(t, tt.want, files)
		})
	}
}

// TestResultCacheIgnoresASubpackagesRanges: ./lib's run never judges
// lib/sub/x.go, so a new range there must not cost ./lib its cached pass, while
// one in lib/a.go must.
func TestResultCacheIgnoresASubpackagesRanges(t *testing.T) {
	f := newCacheFixture(t)
	changed := map[string][]lineRange{libSource: {{Start: 1, End: 2}}}
	f.cache.store("./lib", "k", changed, f.out)
	changed["lib/sub/x.go"] = []lineRange{{Start: 1, End: 9}}
	assert.True(t, f.cache.hit("./lib", "k", changed), "a subpackage range must not miss")
	changed["lib/a.go"] = []lineRange{{Start: 1, End: 2}}
	assert.False(t, f.cache.hit("./lib", "k", changed), "an own-file range must miss")
}

// TestHashTreeRecordsADanglingSymlinkByItsTarget: a dangling lock file under
// testdata/ cannot be opened; its target stands in for its content.
func TestHashTreeRecordsADanglingSymlinkByItsTarget(t *testing.T) {
	root := writeModule(t, map[string]string{"pkg/a.go": "package pkg\n", "pkg/testdata/golden.json": "{}\n"})
	link := filepath.Join(root, "pkg", "testdata", ".#golden.json")
	symlinkOrSkip(t, "user@host.1", link)
	first := pkgDigest(t, root)
	require.NoError(t, os.Remove(link))
	symlinkOrSkip(t, "user@host.2", link)
	assert.NotEqual(t, first, pkgDigest(t, root))
}

// Each case's single link spells the second link's record in a form that leaves
// the name, the target or both unquoted.
func TestHashTreeTellsOneDanglingLinkFromTwo(t *testing.T) {
	skipWithoutNewlineNames(t)
	tests := []struct {
		name   string
		link   string
		target string
	}{
		{name: "both_bare", link: "a", target: "missing\npkg/testdata/b -> other"},
		{name: "target_bare", link: "a", target: "missing\n\"pkg/testdata/b\" -> other"},
		{name: "name_bare", link: "a -> \"missing\"\npkg/testdata/b", target: "other"},
	}
	files := map[string]string{"pkg/a.go": "package pkg\n", "pkg/testdata/golden.json": "{}\n"}
	two := writeModule(t, files)
	require.NoError(t, os.Symlink("missing", filepath.Join(two, "pkg", "testdata", "a")))
	require.NoError(t, os.Symlink("other", filepath.Join(two, "pkg", "testdata", "b")))
	want := pkgDigest(t, two)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			one := writeModule(t, files)
			link := filepath.Join(one, "pkg", "testdata", filepath.FromSlash(tt.link))
			require.NoError(t, os.MkdirAll(filepath.Dir(link), 0o750))
			require.NoError(t, os.Symlink(tt.target, link))
			assert.NotEqual(t, want, pkgDigest(t, one))
		})
	}
}

// The single file's path spells, in the unquoted form, the record of a first
// file and the start of a second one.
func TestHashTreeTellsOneFileFromTwo(t *testing.T) {
	skipWithoutNewlineNames(t)
	const first, second = "one\n", "two\n"
	two := writeModule(t, map[string]string{"pkg/a.go": "package pkg\n", "pkg/testdata/x": first, "pkg/testdata/y": second})
	one := writeModule(t, map[string]string{"pkg/a.go": "package pkg\n"})
	forged := filepath.Join(one, "pkg", "testdata", fmt.Sprintf("x %x\npkg", sha256.Sum256([]byte(first))), "testdata")
	require.NoError(t, os.MkdirAll(forged, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(forged, "y"), []byte(second), 0o600))
	assert.NotEqual(t, pkgDigest(t, two), pkgDigest(t, one))
}

// skipWithoutNewlineNames skips where a file name cannot hold a newline.
func skipWithoutNewlineNames(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a file name cannot hold a newline on Windows")
	}
}

func TestPkgDirOfNormalizesEngineArguments(t *testing.T) {
	tests := []struct {
		name string
		pkg  string
		want string
	}{
		{name: "dot_stays_dot", pkg: ".", want: "."},
		{name: "dot_slash_prefix_stripped", pkg: "./config", want: "config"},
		{name: "nested_package", pkg: "./database/types", want: "database/types"},
		{name: "trailing_slash_stripped", pkg: "./config/", want: "config"},
		{name: "bare_dot_slash_is_root", pkg: "./", want: "."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, pkgDirOf(tt.pkg))
		})
	}
}

func testGraph() *packageGraph {
	return &packageGraph{
		dirOf: map[string]string{
			"example.com/m/app":     "app",
			"example.com/m/app/sub": "app/sub",
			"example.com/m/lib":     "lib",
			"example.com/m/unused":  "unused",
			"fmt":                   "",
		},
		depsOf: map[string][]string{
			"example.com/m/app":     {"example.com/m/lib", "fmt"},
			"example.com/m/app/sub": {"fmt"},
			"example.com/m/lib":     {"fmt"},
			"example.com/m/unused":  {"fmt"},
		},
		inDir: map[string][]string{
			"app":     {"example.com/m/app"},
			"app/sub": {"example.com/m/app/sub"},
			"lib":     {"example.com/m/lib"},
			"unused":  {"example.com/m/unused"},
		},
		dirs: []string{"app", "app/sub", "lib", "unused"},
	}
}

func TestClosureDirsCoversSubtreeAndFirstPartyDeps(t *testing.T) {
	tests := []struct {
		name string
		pkg  string
		want []string
	}{
		{
			name: "subtree_plus_dependencies",
			pkg:  "app",
			// app/sub because the engine mutates the whole subtree it is pointed
			// at; lib because app's behavior changes when lib does. Stdlib and
			// unrelated first-party packages stay out.
			want: []string{"app", "app/sub", "lib"},
		},
		{name: "leaf_package", pkg: "lib", want: []string{"lib"}},
		{name: "root_covers_the_module", pkg: ".", want: []string{"app", "app/sub", "lib", "unused"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := testGraph().closureDirs(tt.pkg)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestClosureDirsFailsClosedOnAnIncompleteGraph(t *testing.T) {
	t.Run("unlisted_dependency", func(t *testing.T) {
		g := testGraph()
		g.depsOf["example.com/m/app"] = []string{"example.com/m/vanished"}
		_, err := g.closureDirs("app")
		require.ErrorContains(t, err, "missing from the package listing")
	})
	t.Run("unknown_package_directory", func(t *testing.T) {
		_, err := testGraph().closureDirs("nowhere")
		require.ErrorContains(t, err, "no Go package listed")
	})
}

// TestCacheDirIsGitIgnored guards the one thing a reviewer cannot see in a diff:
// the allowlist .gitignore ignores this path today only because nothing
// un-ignores it, and an added allowlist entry would start committing the cache.
func TestCacheDirIsGitIgnored(t *testing.T) {
	isolateGit(t)
	repoRootDir := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(repoRootDir, ".gitignore")); err != nil {
		t.Skip("not running inside the repository checkout")
	}
	cmd := exec.CommandContext(t.Context(), "git", "check-ignore", "-q", cacheDirName+"/deadbeef.json")
	cmd.Dir = repoRootDir
	err := cmd.Run()
	require.NoError(t, err, "%s/ must be git-ignored; `git check-ignore` said otherwise", cacheDirName)
}

func TestHashPackageDirDistinguishesContentAndLayout(t *testing.T) {
	root := writeModule(t, map[string]string{
		"pkg/a.go":                 "package pkg\n",
		"pkg/a_test.go":            "package pkg\n",
		"pkg/testdata/golden.json": "{}\n",
		"pkg/notes.txt":            "ignored\n",
	})
	digest := func(t *testing.T) string {
		t.Helper()
		var b strings.Builder
		require.NoError(t, hashPackageDir(&b, nil, root, "pkg"))
		return b.String()
	}

	base := digest(t)

	writeFile(t, root, "pkg/notes.txt", "still ignored, differently\n")
	assert.Equal(t, base, digest(t), "a non-Go, non-testdata file must not invalidate")

	writeFile(t, root, "pkg/a_test.go", "package pkg\n\n// touched\n")
	afterTest := digest(t)
	assert.NotEqual(t, base, afterTest, "a test file decides whether a mutant dies")

	writeFile(t, root, "pkg/testdata/golden.json", "{\"v\":1}\n")
	assert.NotEqual(t, afterTest, digest(t), "a golden file decides outcomes like source does")
}

// pkgDigest is hashPackageDir's digest of root/pkg, failing the test on error.
func pkgDigest(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	require.NoError(t, hashPackageDir(&b, nil, root, "pkg"))
	return b.String()
}

// symlinkOrSkip creates link -> target, skipping where symlinks are unavailable.
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symlink here: %v", err)
	}
}

// TestHashPackageDirRecordsADanglingSymlinkByItsTarget: an editor's lock file
// is often a dangling symlink, which cannot be opened.
func TestHashPackageDirRecordsADanglingSymlinkByItsTarget(t *testing.T) {
	root := writeModule(t, map[string]string{"pkg/a.go": "package pkg\n"})
	link := filepath.Join(root, "pkg", ".#a.go")
	symlinkOrSkip(t, "user@host.1", link)
	first := pkgDigest(t, root)
	require.NoError(t, os.Remove(link))
	symlinkOrSkip(t, "user@host.2", link)
	assert.NotEqual(t, first, pkgDigest(t, root))
}

// TestHashPackageDirHashesUnderscoreFiles: a test can read or embed a file the
// Go tool does not compile.
func TestHashPackageDirHashesUnderscoreFiles(t *testing.T) {
	root := writeModule(t, map[string]string{"pkg/a.go": "package pkg\n", "pkg/_fixture.go": "package pkg\n"})
	first := pkgDigest(t, root)
	writeFile(t, root, "pkg/_fixture.go", "package pkg\n\n// edited\n")
	assert.NotEqual(t, first, pkgDigest(t, root))
}

// TestHashPackageDirReadsThroughALiveTestdataSymlink: the content a fixture
// link points at decides outcomes, not the link.
func TestHashPackageDirReadsThroughALiveTestdataSymlink(t *testing.T) {
	root := writeModule(t, map[string]string{"pkg/a.go": "package pkg\n", "golden.json": "{}\n"})
	require.NoError(t, os.MkdirAll(filepath.Join(root, "pkg", "testdata"), 0o750))
	symlinkOrSkip(t, filepath.Join(root, "golden.json"), filepath.Join(root, "pkg", "testdata", "golden.json"))
	first := pkgDigest(t, root)
	writeFile(t, root, "golden.json", "{\"v\":1}\n")
	assert.NotEqual(t, first, pkgDigest(t, root))
}

// TestHashEntryRecordsALiveSymlinkByItsTargetsType: a link to a device is
// recorded as one, never opened.
func TestHashEntryRecordsALiveSymlinkByItsTargetsType(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("os.DevNull is not a file on Windows")
	}
	link := filepath.Join(t.TempDir(), "null")
	symlinkOrSkip(t, os.DevNull, link)
	var b strings.Builder
	require.NoError(t, hashEntry(&b, nil, link, fs.ModeSymlink, "pkg/null"))
	fields := strings.Fields(b.String())
	require.GreaterOrEqual(t, len(fields), 2, "got %q", b.String())
	assert.Equal(t, []string{`"pkg/null"`, "irregular"}, fields[:2])
}

// TestHashEntryFailsOnASymlinkLoop: a link that cannot be resolved for any
// reason but a missing target is an error, not a record.
func TestHashEntryFailsOnASymlinkLoop(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	symlinkOrSkip(t, b, a)
	symlinkOrSkip(t, a, b)
	var h strings.Builder
	require.Error(t, hashEntry(&h, nil, a, fs.ModeSymlink, "pkg/a"))
	assert.Empty(t, h.String())
}

func TestUnopenableNamesOnlyTypesAnOpenCanBlockOn(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode fs.FileMode
		want bool
	}{
		{name: "named_pipe", mode: fs.ModeNamedPipe, want: true},
		{name: "socket", mode: fs.ModeSocket, want: true},
		{name: "device", mode: fs.ModeDevice, want: true},
		{name: "char_device", mode: fs.ModeDevice | fs.ModeCharDevice, want: true},
		{name: "regular", mode: 0},
		{name: "irregular", mode: fs.ModeIrregular},
		{name: "directory", mode: fs.ModeDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, unopenable(tc.mode))
		})
	}
}

func TestHashPackageDirRefusesATestdataSymlink(t *testing.T) {
	root := writeModule(t, map[string]string{"pkg/a.go": "package pkg\n", "fixtures/golden.json": "{}\n"})
	symlinkOrSkip(t, filepath.Join(root, "fixtures"), filepath.Join(root, "pkg", "testdata"))
	var b strings.Builder
	require.EqualError(t, hashPackageDir(&b, nil, root, "pkg"), "pkg: testdata is a symlink")
}

func TestHashOptionalFileRecordsAbsenceWithoutAStamp(t *testing.T) {
	var b strings.Builder
	require.NoError(t, hashOptionalFile(&b, nil, filepath.Join(t.TempDir(), "go.work"), "go.work"))
	assert.Equal(t, "\"go.work\" absent\n", b.String())
}

// TestCheckUnmovedTellsAMoveFromAFailedFingerprint: a key that differs means
// the tree moved; a key that cannot be computed after the run is reported as
// that, with its cause.
func TestCheckUnmovedTellsAMoveFromAFailedFingerprint(t *testing.T) {
	f := newCacheFixture(t)
	gr := &gateRun{fp: f.fp, out: &bytes.Buffer{}}
	now, err := f.fp.keyFor(appPkg)
	require.NoError(t, err)
	require.NoError(t, gr.checkUnmoved(appPkg, now))
	require.NoError(t, gr.checkUnmoved(appPkg, snapshot{}), "an unkeyed package is unchecked")

	for _, stale := range []snapshot{{key: "stale", stamp: now.stamp}, {key: now.key, stamp: "stale"}} {
		err = gr.checkUnmoved(appPkg, stale)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "./app changed while it was being mutated")
	}

	require.NoError(t, os.RemoveAll(filepath.Join(f.root, "lib")))
	err = gr.checkUnmoved(appPkg, now)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "could not re-fingerprint ./app after its run: read lib:")
	assert.Contains(t, err.Error(), "its verdicts cannot be trusted; re-run")
	assert.NotContains(t, err.Error(), "changed while it was being mutated")
}

// TestFingerprinterSurvivesAnUnrelatedBrokenPackage: a test file that does not
// parse costs its own package the fingerprint, not every package in the run.
func TestFingerprinterSurvivesAnUnrelatedBrokenPackage(t *testing.T) {
	f := newCacheFixture(t)
	writeFile(t, f.root, "bad/bad.go", "package bad\n\n// B returns one.\nfunc B() int { return 1 }\n")
	writeFile(t, f.root, "bad/bad_test.go", "package bad\n\nthis is not go\n")
	f.reload(t)

	_, err := f.fp.keyFor(appPkg)
	require.NoError(t, err, "a healthy package keeps its key")
	_, err = f.fp.keyFor("./bad")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not load")
}

// TestMutateAllNamesAMovedTreeWhenTheEngineFails: an edit that breaks the engine
// is diagnosed as the edit, with the engine's error attached; an engine failure
// on a tree that did not move is returned unchanged. The engine fails because
// the report directory it must write to does not exist.
func TestMutateAllNamesAMovedTreeWhenTheEngineFails(t *testing.T) {
	for _, edit := range []string{appSource, ""} {
		t.Run(fmt.Sprintf("edit_%t", edit != ""), func(t *testing.T) {
			f := newCacheFixture(t)
			engine := helperEngine(t, "touch")
			t.Setenv(helperReportEnv, reportOf(statusLived))
			if edit != "" {
				t.Setenv(helperFileEnv, filepath.Join(f.root, filepath.FromSlash(edit)))
			}
			gr := &gateRun{engineArgs: engine, reportDir: filepath.Join(t.TempDir(), "missing"), changed: f.changed, fp: f.fp, cache: f.cache, out: &bytes.Buffer{}}
			_, err := gr.mutateAll(t.Context(), []string{appPkg})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "engine failed for ./app")
			assert.Equal(t, edit != "", strings.Contains(err.Error(), "./app changed while it was being mutated"), "err: %v", err)
			assert.Equal(t, edit != "", strings.Contains(err.Error(), "; the engine also failed: "), "err: %v", err)
		})
	}
}

// TestMutateAllReturnsTheVerdictsJudgedBeforeAMove: ./lib is judged (one
// survivor) and ./app then moves, so the run fails — but with ./lib's survivor,
// which run prints before the fatal message, and without a closing line.
func TestMutateAllReturnsTheVerdictsJudgedBeforeAMove(t *testing.T) {
	f := newCacheFixture(t)
	engine := helperEngine(t, "touch")
	t.Setenv(helperReportEnv, reportOf(statusLived))
	t.Setenv(helperFileEnv, filepath.Join(f.root, filepath.FromSlash(appSource)))
	changed := map[string][]lineRange{"lib/a.go": {{Start: 1, End: 2}}}
	gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: changed, fp: f.fp, cache: f.cache, out: &bytes.Buffer{}}

	v, err := gr.mutateAll(t.Context(), []string{"./lib", appPkg})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "./app changed while it was being mutated")
	require.Len(t, v.failures, 1)
	assert.Equal(t, "lib/a.go", v.failures[0].File)

	var out bytes.Buffer
	v.incomplete = true
	reportVerdict(&v, &out)
	assert.Contains(t, out.String(), "FAIL surviving mutants on changed lines:\n  lib/a.go:1 X\n")
	matches, globErr := filepath.Glob(filepath.Join(f.root, cacheDirName, "*.json"))
	require.NoError(t, globErr)
	assert.Empty(t, matches)
}

func TestLoadErrorPrefersTheOwnErrorThenTheFirstDependencyError(t *testing.T) {
	for _, tc := range []struct {
		name string
		pkg  listedPackage
		want string
	}{
		{name: "own_error", pkg: listedPackage{Error: &listedError{Err: "own"}, DepsErrors: []*listedError{{Err: "dep"}}}, want: "own"},
		{name: "first_dependency_error", pkg: listedPackage{DepsErrors: []*listedError{{Err: "dep"}, {Err: "later"}}}, want: "dep"},
		{name: "nil_then_real_dependency_error", pkg: listedPackage{DepsErrors: []*listedError{nil, {Err: "later"}}}, want: "later"},
		{name: "none", pkg: listedPackage{}, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.pkg.loadError())
		})
	}
}
