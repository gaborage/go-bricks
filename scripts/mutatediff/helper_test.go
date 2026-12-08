package main

import (
	"fmt"
	"os"
	"slices"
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
)

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperModeEnv); mode != "" {
		os.Exit(runHelper(mode))
	}
	os.Exit(m.Run())
}

// runHelper's modes act on the file helperFileEnv names, if any:
//   - touch appends to it;
//   - chtime gives it a new modification time and leaves its content alone.
//
// Either then writes the report helperReportEnv holds to the --output path, or
// no report when it holds none. An unknown mode fails, so a typo cannot pass a
// test as a skipped package.
func runHelper(mode string) int {
	file := os.Getenv(helperFileEnv)
	var err error
	switch {
	case mode != "touch" && mode != "chtime":
		fmt.Fprintf(os.Stderr, "fake engine: unknown mode %q\n", mode)
		return 2
	case file == "":
	case mode == "touch":
		err = appendTo(file)
	default:
		stamp := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
		err = os.Chtimes(file, stamp, stamp)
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

func appendTo(file string) error {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600) // #nosec G304 -- test-owned temp path
	if err != nil {
		return err
	}
	_, err = f.WriteString("\n// edited mid-run\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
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
