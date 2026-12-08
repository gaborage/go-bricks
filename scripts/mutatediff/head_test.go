package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// git runs git in root with a throwaway identity, no signing and no hooks, so
// the caller's own git configuration cannot fail the fixture, and without any
// inherited GIT_* variable, so a GIT_DIR exported to a hook cannot point it at
// another repository.
func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null"}, args...)
	cmd := exec.CommandContext(t.Context(), "git", full...) // #nosec G204 -- test-owned arguments
	cmd.Dir = root
	cmd.Env = slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") })
	out, err := cmd.Output()
	var stderr []byte
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		stderr = exitErr.Stderr
	}
	require.NoError(t, err, "git %v: %s", args, stderr)
	return strings.TrimSpace(string(out))
}

// isolateGit unsets every GIT_* variable for the test, so code under test that
// shells out to git reaches the fixture repository and no other.
func isolateGit(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		if name, _, _ := strings.Cut(kv, "="); strings.HasPrefix(name, "GIT_") {
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
	}
}

// isolateSandbox gives the test its own setupSandbox roots and restores every
// variable setupSandbox pins, so a run that reaches it (under a mutant) leaks
// neither GOCACHE nor the temp variables. TestMain already keeps every test off
// the real roots.
func isolateSandbox(t *testing.T) {
	t.Helper()
	cacheDir, tempDir := t.TempDir(), t.TempDir()
	prevCache, prevTemp := userCacheDir, systemTempDir
	userCacheDir = func() (string, error) { return cacheDir, nil }
	systemTempDir = func() string { return tempDir }
	t.Cleanup(func() { userCacheDir, systemTempDir = prevCache, prevTemp })
	for _, name := range append([]string{"GOCACHE"}, tempEnvVars...) {
		t.Setenv(name, os.Getenv(name))
	}
}

// commitAll commits the whole tree and returns the new HEAD.
func commitAll(t *testing.T, root string) string {
	t.Helper()
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "commit")
	return git(t, root, "rev-parse", "HEAD")
}

// committedModule is moduleFiles committed to a fresh repository, with
// ignored.go git-ignored; the working directory is its root.
func committedModule(t *testing.T) (root, head string) {
	t.Helper()
	files := moduleFiles()
	files[".gitignore"] = "ignored.go\n"
	root = writeModule(t, files)
	head = commitAll(t, root)
	t.Chdir(root)
	return root, head
}

func TestTreeAtHeadCountsOnlyGateInputs(t *testing.T) {
	for _, tc := range []struct {
		name  string
		dirty func(t *testing.T, root string)
		want  []string
	}{
		{"clean", func(*testing.T, string) {}, nil},
		{"modified_tracked_go", func(t *testing.T, root string) { writeFile(t, root, appSource, "package app\n") }, []string{appSource}},
		{"staged_only_go", func(t *testing.T, root string) {
			writeFile(t, root, appSource, "package app\n")
			git(t, root, "add", appSource)
		}, []string{appSource}},
		{"untracked_go", func(t *testing.T, root string) { writeFile(t, root, "lib/extra.go", "package lib\n") }, []string{"lib/extra.go"}},
		{"deleted_go", func(t *testing.T, root string) { require.NoError(t, os.Remove(filepath.Join(root, "lib", "lib.go"))) }, []string{libSource}},
		{"renamed_go", func(t *testing.T, root string) { git(t, root, "mv", libSource, "lib/double.go") }, []string{"lib/double.go", libSource}},
		{"go_mod", func(t *testing.T, root string) { writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n") }, []string{"go.mod"}},
		{"testdata_file", func(t *testing.T, root string) { writeFile(t, root, "app/testdata/gold.json", "{}\n") }, []string{"app/testdata/gold.json"}},
		{"ignored_file", func(t *testing.T, root string) { writeFile(t, root, "ignored.go", "package m\n") }, nil},
		{"docs_and_work_sum", func(t *testing.T, root string) {
			writeFile(t, root, "docs.md", "# docs\n")
			writeFile(t, root, "go.work.sum", "x\n")
		}, nil},
		{"engine_config", func(t *testing.T, root string) { writeFile(t, root, engineConfigName, "unleash: {}\n") }, []string{engineConfigName}},
		{"worktree_rename_before_go_mod", func(t *testing.T, root string) {
			renameInWorktree(t, root)
			writeFile(t, root, "go.mod", "module example.com/m\n\ngo 1.25\n")
		}, []string{"go.mod"}},
		{"worktree_rename_before_go_file", func(t *testing.T, root string) {
			renameInWorktree(t, root)
			writeFile(t, root, libSource, "package lib\n")
		}, []string{libSource}},
		{"editor_lock_file", func(t *testing.T, root string) { writeFile(t, root, "lib/.#lib.go", "x") }, nil},
		{"underscore_file", func(t *testing.T, root string) { writeFile(t, root, "lib/_scratch.go", "package lib\n") }, nil},
		{"dot_directory", func(t *testing.T, root string) { writeFile(t, root, ".scratch/x.go", "package x\n") }, nil},
		{"path_with_space", func(t *testing.T, root string) { writeFile(t, root, "lib/my file.go", "package lib\n") }, []string{"lib/my file.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, _ := committedModule(t)
			tc.dirty(t, root)
			got, err := treeAtHead(t.Context(), git(t, root, "rev-parse", "HEAD"))
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestGateInputsInReadsRenameRecordsInPairs(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want []string
	}{
		{name: "short_rename_target", raw: "R  a\x00lib/lib.go\x00", want: []string{"lib/lib.go"}},
		{name: "rename_with_both_names", raw: "R  lib/new.go\x00lib/old.go\x00", want: []string{"lib/new.go", "lib/old.go"}},
		{name: "rename_missing_its_source", raw: "R  lib/new.go", want: []string{"lib/new.go"}},
		{name: "short_records_skipped", raw: "\x00?? \x00 M a.go\x00", want: []string{"a.go"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, gateInputsIn([]byte(tc.raw)))
		})
	}
}

// TestTreeAtHeadReadsHeadAfterTheStatus: a switch to another clean commit
// while the status runs must not pass as a clean tree at the old HEAD. A git
// shim on PATH moves HEAD as git status starts.
func TestTreeAtHeadReadsHeadAfterTheStatus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the git shim is a shell script")
	}
	root, oldHead := committedModule(t)
	git(t, root, "commit", "-q", "--allow-empty", "-m", "clean")
	newHead := git(t, root, "rev-parse", "HEAD")
	git(t, root, "reset", "-q", "--soft", oldHead)
	realGit, err := exec.LookPath("git")
	require.NoError(t, err)
	shimDir := t.TempDir()
	const shim = "#!/bin/sh\ncase \" $* \" in *\" status \"*) \"$MUTATEDIFF_TEST_REAL_GIT\" update-ref HEAD \"$MUTATEDIFF_TEST_MOVE_TO\" || exit 1 ;; esac\nexec \"$MUTATEDIFF_TEST_REAL_GIT\" \"$@\"\n"
	require.NoError(t, os.WriteFile(filepath.Join(shimDir, "git"), []byte(shim), 0o700)) // #nosec G306 -- the shim must be executable
	t.Setenv("MUTATEDIFF_TEST_REAL_GIT", realGit)
	t.Setenv("MUTATEDIFF_TEST_MOVE_TO", newHead)
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	moved := "HEAD moved from " + oldHead[:7] + " to " + newHead[:7] + " during the run; re-run"
	dirty, err := treeAtHead(t.Context(), oldHead)
	require.EqualError(t, err, moved)
	assert.Nil(t, dirty)

	// A moved HEAD outranks dirt in the tree.
	git(t, root, "reset", "-q", "--soft", oldHead)
	writeFile(t, root, "lib/extra.go", "package lib\n")
	dirty, err = treeAtHead(t.Context(), oldHead)
	require.EqualError(t, err, moved)
	assert.Nil(t, dirty)
}

func TestListPathsQuotesOnlyUnprintableNames(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
		want  string
	}{
		{name: "plain_names_stay_bare", paths: []string{"lib/my file.go", "lib/café.go"}, want: "lib/my file.go, lib/café.go"},
		{name: "escape_sequence", paths: []string{"lib/\x1b[2Jx.go"}, want: `"lib/\x1b[2Jx.go"`},
		{name: "newline", paths: []string{"lib/a\nb.go"}, want: `"lib/a\nb.go"`},
		{name: "invalid_utf8", paths: []string{"lib/\xffx.go"}, want: `"lib/\xffx.go"`},
		{name: "bidi_override", paths: []string{"lib/\u202ex.go"}, want: `"lib/\u202ex.go"`},
		{name: "exactly_three", paths: []string{"a.go", "b.go", "c.go"}, want: "a.go, b.go, c.go"},
		{name: "quoted_among_more", paths: []string{"a.go", "b\tc.go", "d.go", "e.go"}, want: `a.go, "b\tc.go", d.go, +1 more`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, listPaths(tc.paths))
		})
	}
}

// TestVerdictLinesQuoteUnprintableNames: report and package names reach the
// terminal through displayPath too.
func TestVerdictLinesQuoteUnprintableNames(t *testing.T) {
	const name = "lib/\u202ex.go"
	for _, tc := range []struct {
		name  string
		print func(out *bytes.Buffer)
		want  string
	}{
		{name: "survivor", print: func(out *bytes.Buffer) {
			reportFailures([]mutantVerdict{{File: name, Line: 3, Operator: "X", Status: statusLived}}, false, out)
		}, want: "  \"lib/\\u202ex.go\":3 X\n"},
		{name: "not_covered", print: func(out *bytes.Buffer) {
			reportWarnings([]mutantVerdict{{File: name, Line: 3, Operator: "X", Status: statusNotCovered}}, out)
		}, want: "WARN not covered: \"lib/\\u202ex.go\":3 X\n"},
		{name: "package", print: func(out *bytes.Buffer) {
			pkgVerdict("./\u202elib", reportTally{timedOut: 1}, out)
		}, want: "WARN \"./\\u202elib\": no mutant on the changed lines was decided (1 TIMED OUT)\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			tc.print(&out)
			assert.Contains(t, out.String(), tc.want)
		})
	}
	_, _, err := classify([]mutantVerdict{{File: name, Line: 3, Status: statusSkipped}})
	require.ErrorContains(t, err, `("lib/\u202ex.go":3)`)
}

// renameInWorktree leaves " R a.md\x00CHANGELOG.md" in the porcelain output: a
// rename in the second status column, whose source starts with C.
func renameInWorktree(t *testing.T, root string) {
	t.Helper()
	writeFile(t, root, "CHANGELOG.md", "# changes\n")
	commitAll(t, root)
	require.NoError(t, os.Rename(filepath.Join(root, "CHANGELOG.md"), filepath.Join(root, "a.md")))
	git(t, root, "add", "-N", "a.md")
}

// TestTreeAtHeadKeepsGitsReason: a failed git status reports why, not only its
// exit status.
func TestTreeAtHeadKeepsGitsReason(t *testing.T) {
	root, head := committedModule(t)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".git", "index"), []byte("not an index"), 0o600))
	_, err := treeAtHead(t.Context(), head)
	require.ErrorContains(t, err, "git status: exit status 128: ")
	assert.Contains(t, strings.ToLower(err.Error()), "index")
}

func TestRequireTreeAtHeadNamesTheDirtyPaths(t *testing.T) {
	root, head := committedModule(t)
	for _, name := range []string{"a.go", "b.go", "c.go", "d.go", "e.go"} {
		writeFile(t, root, name, "package m\n")
	}
	err := requireTreeAtHead(t.Context(), head)
	require.EqualError(t, err, "the working tree differs from HEAD (a.go, b.go, c.go, +2 more): the engine tests the tree while the gate judges HEAD's changed lines; commit, git stash -u or remove them, then re-run")

	require.NoError(t, os.Remove(filepath.Join(root, "a.go")))
	git(t, root, "clean", "-qf")
	require.NoError(t, requireTreeAtHead(t.Context(), head))
}

// captureStderr returns what fn wrote to os.Stderr, where fail prints.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	require.NoError(t, err)
	saved := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = saved }()
	got := make(chan []byte, 1)
	go func() {
		b, _ := io.ReadAll(r)
		got <- b
	}()
	fn()
	require.NoError(t, w.Close())
	return string(<-got)
}

const refusal = "mutatediff: the working tree differs from HEAD (lib/extra.go): the engine tests the tree while the gate judges HEAD's changed lines; commit, git stash -u or remove them, then re-run\n"

// TestRunRefusesATreeThatIsNotAtHead: the engine never starts on a dirty tree,
// and the refusal comes before any setup.
func TestRunRefusesATreeThatIsNotAtHead(t *testing.T) {
	isolateSandbox(t)
	t.Setenv(ceilingFloorEnv, "")
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	root, base := committedModule(t)
	writeFile(t, root, appSource, moduleFiles()[appSource]+"\n// Twice is n doubled.\nfunc Twice(n int) int { return n * 2 }\n")
	commitAll(t, root)
	writeFile(t, root, "lib/extra.go", "package lib\n")
	marker := filepath.Join(t.TempDir(), "engine-ran")
	t.Setenv(helperFileEnv, marker)
	engine := strings.Join(helperEngine(t, "touch"), " ")

	var out bytes.Buffer
	var code int
	stderr := captureStderr(t, func() { code = run(t.Context(), engine, base, throttle{}, false, &out) })
	assert.Equal(t, 2, code)
	assert.Equal(t, refusal, stderr)
	assert.NoFileExists(t, marker)
	assert.Empty(t, out.String(), "the refusal must come before any setup")
}

// TestRunRefusesADirtyTreeWithNothingCommitted: edits that are all still
// uncommitted would otherwise pass as "no mutatable changes".
func TestRunRefusesADirtyTreeWithNothingCommitted(t *testing.T) {
	isolateSandbox(t)
	t.Setenv(ceilingFloorEnv, "")
	root, head := committedModule(t)
	writeFile(t, root, "lib/extra.go", "package lib\n")
	var out bytes.Buffer
	var code int
	stderr := captureStderr(t, func() { code = run(t.Context(), "false", head, throttle{}, false, &out) })
	assert.Equal(t, 2, code)
	assert.Equal(t, refusal, stderr)
	assert.Empty(t, out.String())
}

// TestRunRefusesABaseThatLooksLikeAnOption: git merge-base would read it as a
// flag (--independent prints HEAD), leaving an empty scope that exits 0.
func TestRunRefusesABaseThatLooksLikeAnOption(t *testing.T) {
	isolateSandbox(t)
	t.Setenv(ceilingFloorEnv, "")
	root, _ := committedModule(t)
	writeFile(t, root, appSource, moduleFiles()[appSource]+"\n// Twice is n doubled.\nfunc Twice(n int) int { return n * 2 }\n")
	commitAll(t, root)
	var out bytes.Buffer
	var code int
	stderr := captureStderr(t, func() { code = run(t.Context(), "false", "--independent", throttle{}, false, &out) })
	assert.Equal(t, 2, code)
	assert.Equal(t, "mutatediff: -base \"--independent\" looks like an option, not a ref\n", stderr)
	assert.Empty(t, out.String())
}

// TestMutateAllStopsBeforeAPackageOnceTheTreeLeavesHead: an edit to ./app made
// while ./lib runs stops the run before ./app, with ./lib's verdict kept.
func TestMutateAllStopsBeforeAPackageOnceTheTreeLeavesHead(t *testing.T) {
	f := newCacheFixture(t)
	head := commitAll(t, f.root)
	engine := helperEngine(t, "touch")
	t.Setenv(helperReportEnv, reportOf(statusLived))
	t.Setenv(helperFileEnv, filepath.Join(f.root, "app", "extra.go"))
	changed := map[string][]lineRange{"lib/a.go": {{Start: 1, End: 2}}, "app/a.go": {{Start: 1, End: 2}}}
	gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: changed, fp: f.fp, cache: f.cache, head: head, out: &bytes.Buffer{}}

	v, err := gr.mutateAll(t.Context(), []string{"./lib", appPkg})
	require.EqualError(t, err, "the working tree stopped matching HEAD before ./app was mutated (app/extra.go); re-run")
	require.Len(t, v.failures, 1)
	assert.Equal(t, "lib/a.go", v.failures[0].File)
}

func TestMutateAllStopsOnceHeadMoves(t *testing.T) {
	f := newCacheFixture(t)
	head := commitAll(t, f.root)
	gr := &gateRun{engineArgs: helperEngine(t, "no-such-mode"), reportDir: t.TempDir(), changed: f.changed, fp: f.fp, cache: f.cache, head: strings.Repeat("0", 40), out: &bytes.Buffer{}}

	_, err := gr.mutateAll(t.Context(), []string{appPkg})
	require.EqualError(t, err, "HEAD moved from 0000000 to "+head[:7]+" during the run; re-run")
}

// TestMutateAllChecksTheTreeAfterTheLastPackage: an edit outside the last
// package, made while it runs, still voids the run.
func TestMutateAllChecksTheTreeAfterTheLastPackage(t *testing.T) {
	f := newCacheFixture(t)
	head := commitAll(t, f.root)
	engine := helperEngine(t, "touch")
	t.Setenv(helperReportEnv, reportOf(statusKilled))
	t.Setenv(helperFileEnv, filepath.Join(f.root, "other", "x.go"))
	require.NoError(t, os.MkdirAll(filepath.Join(f.root, "other"), 0o750))
	gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: f.changed, fp: f.fp, cache: f.cache, head: head, out: &bytes.Buffer{}}

	_, err := gr.mutateAll(t.Context(), []string{appPkg})
	require.EqualError(t, err, "the working tree stopped matching HEAD after the last package was mutated (other/x.go); re-run")
}
