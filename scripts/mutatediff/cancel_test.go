package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// cancelEngine runs the wait helper as the engine through run, cancels once
// the helper is waiting, and returns run's error.
func cancelEngine(t *testing.T, file string, run func(ctx context.Context, engine []string) error) error {
	t.Helper()
	engine := helperEngine(t, "wait")
	t.Setenv(helperFileEnv, file)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	errc := make(chan error, 1)
	go func() { errc <- run(ctx, engine) }()
	require.True(t, awaitFile(file), "the fake engine never started waiting")
	cancel()
	return <-errc
}

func runEngineFor(t *testing.T) func(ctx context.Context, engine []string) error {
	return func(ctx context.Context, engine []string) error {
		_, err := runEngine(ctx, engine, "./pkg", filepath.Join(t.TempDir(), "r.json"), nil, &bytes.Buffer{})
		return err
	}
}

func mutateAppFor(t *testing.T, f *cacheFixture) func(ctx context.Context, engine []string) error {
	return func(ctx context.Context, engine []string) error {
		gr := &gateRun{engineArgs: engine, reportDir: t.TempDir(), changed: f.changed, fp: f.fp, cache: f.cache, out: &bytes.Buffer{}}
		_, err := gr.mutateAll(ctx, []string{appPkg})
		return err
	}
}

// TestRunEngineCancelInterruptsTheEngine: gremlins stops its mutant runs on
// SIGINT, so a cancel must interrupt it rather than kill it.
func TestRunEngineCancelInterruptsTheEngine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot deliver os.Interrupt to a child")
	}
	file := filepath.Join(t.TempDir(), "waiting")
	err := cancelEngine(t, file, runEngineFor(t))
	require.ErrorIs(t, err, context.Canceled)
	require.ErrorContains(t, err, "engine for ./pkg stopped")
	assert.FileExists(t, file+".sigint")
}

// TestRunEngineKillsAnEngineThatIgnoresInterrupt: an engine still running
// after the grace is killed.
func TestRunEngineKillsAnEngineThatIgnoresInterrupt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows cannot deliver os.Interrupt to a child")
	}
	grace := engineStopGrace
	engineStopGrace = 200 * time.Millisecond
	t.Cleanup(func() { engineStopGrace = grace })
	t.Setenv(helperStubbornEnv, "1")
	start := time.Now()
	err := cancelEngine(t, filepath.Join(t.TempDir(), "waiting"), runEngineFor(t))
	require.ErrorIs(t, err, context.Canceled)
	assert.Less(t, time.Since(start), 10*time.Second, "the engine outlived its grace")
}

// TestMutateAllReportsACancelAheadOfAMovedTree: a stopped engine can leave the
// tree mid-edit, so the cancellation leads and the move is only a note.
func TestMutateAllReportsACancelAheadOfAMovedTree(t *testing.T) {
	f := newCacheFixture(t)
	// The helper's file is a new .go file in ./app, so the tree moves.
	err := cancelEngine(t, filepath.Join(f.root, "app", "waiting.go"), mutateAppFor(t, f))
	require.ErrorIs(t, err, context.Canceled)
	assert.Regexp(t, `^engine for \./app stopped: context canceled; the tree may have been left changed`, err.Error())
	assert.NotContains(t, err.Error(), "changed while")
}

// TestMutateAllReportsACancelOnAnUnmovedTreeAlone: the wait file sits outside
// the package, so the stop error carries no note.
func TestMutateAllReportsACancelOnAnUnmovedTreeAlone(t *testing.T) {
	f := newCacheFixture(t)
	err := cancelEngine(t, filepath.Join(t.TempDir(), "waiting"), mutateAppFor(t, f))
	require.ErrorIs(t, err, context.Canceled)
	assert.EqualError(t, err, "engine for ./app stopped: context canceled")
}

func TestStopSignalsLeaveAnIgnoredHangupIgnored(t *testing.T) {
	for _, tc := range []struct {
		name       string
		hupIgnored bool
		want       []os.Signal
	}{
		{"hangup_trapped", false, []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}},
		{"hangup_ignored_under_nohup", true, []os.Signal{os.Interrupt, syscall.SIGTERM}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, stopSignals(tc.hupIgnored))
		})
	}
}
