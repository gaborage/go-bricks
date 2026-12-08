package main

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as a fake engine: with helperModeEnv set, TestMain
// runs the named mode instead of the tests. None of these names may start with
// GREMLINS_, which run unsets.
const (
	helperModeEnv   = "MUTATEDIFF_TEST_HELPER"
	helperFileEnv   = "MUTATEDIFF_TEST_FILE"
	helperReportEnv = "MUTATEDIFF_TEST_REPORT"
	// helperStubbornEnv makes the wait mode ignore SIGINT.
	helperStubbornEnv = "MUTATEDIFF_TEST_STUBBORN"
	// helperArgsEnv names a file each invocation appends its arguments to, one
	// line per invocation.
	helperArgsEnv = "MUTATEDIFF_TEST_ARGS"
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperModeEnv); mode != "" {
		os.Exit(runHelper(mode))
	}
	// A -race binary sleeps 1s before a zero exit; spare every fake engine it.
	race := strings.TrimSpace(os.Getenv("GORACE") + " atexit_sleep_ms=0")
	if err := os.Setenv("GORACE", race); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	os.Exit(runIsolated(m))
}

// runIsolated runs the tests with setupSandbox's roots under one temp base, so
// no test, mutated or not, reaches the real dedicated build cache or temp dir.
func runIsolated(m *testing.M) int {
	base, err := os.MkdirTemp("", "mutatediff-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	defer func() { _ = os.RemoveAll(base) }()
	cacheDir, tempDir := filepath.Join(base, "cache"), filepath.Join(base, "tmp")
	if err := os.Mkdir(tempDir, 0o700); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	userCacheDir = func() (string, error) { return cacheDir, nil }
	systemTempDir = func() string { return tempDir }
	return m.Run()
}

// runHelper's modes act on the file helperFileEnv names, if any:
//   - touch appends to it;
//   - chtime gives it a new modification time and leaves its content alone;
//   - wait creates it, then waits for SIGINT and marks file.sigint.
//
// touch and chtime then write the report helperReportEnv holds to the --output
// path, or no report when it holds none. An unknown mode fails, so a typo
// cannot pass a test as a skipped package.
func runHelper(mode string) int {
	if err := recordArgs(); err != nil {
		fmt.Fprintf(os.Stderr, "fake engine: %v\n", err)
		return 3
	}
	file := os.Getenv(helperFileEnv)
	var err error
	switch mode {
	case "wait":
		return awaitInterrupt(file)
	case "touch", "chtime":
		err = editFile(mode, file)
	default:
		fmt.Fprintf(os.Stderr, "fake engine: unknown mode %q\n", mode)
		return 2
	}
	if err == nil {
		err = writeReport()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake engine: %v\n", err)
		return 3
	}
	return 0
}

func editFile(mode, file string) error {
	if file == "" {
		return nil
	}
	if mode == "touch" {
		return appendLine(file, "\n// edited mid-run")
	}
	stamp := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	return os.Chtimes(file, stamp, stamp)
}

// awaitInterrupt creates file once its handler is installed, then waits up to
// a minute for SIGINT.
func awaitInterrupt(file string) int {
	interrupted := make(chan os.Signal, 1)
	if os.Getenv(helperStubbornEnv) != "" {
		signal.Ignore(os.Interrupt)
	} else {
		signal.Notify(interrupted, os.Interrupt)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		return 3
	}
	select {
	case <-interrupted:
		_ = os.WriteFile(file+".sigint", nil, 0o600)
		return 130
	case <-time.After(time.Minute):
		return 0
	}
}

func awaitFile(path string) bool {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

func appendLine(file, line string) error {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600) // #nosec G304 -- test-owned temp path
	if err != nil {
		return err
	}
	_, err = f.WriteString(line + "\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func recordArgs() error {
	file := os.Getenv(helperArgsEnv)
	if file == "" {
		return nil
	}
	return appendLine(file, strings.Join(os.Args[1:], " "))
}

func writeReport() error {
	report := os.Getenv(helperReportEnv)
	at := slices.Index(os.Args, "--output")
	if report == "" || at < 0 || at+1 >= len(os.Args) {
		return nil
	}
	return os.WriteFile(os.Args[at+1], []byte(report), 0o600)
}

// helperEngine returns engine args that re-exec this test binary in mode.
func helperEngine(t *testing.T, mode string) []string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(helperModeEnv, mode)
	return []string{exe}
}
