package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
