//go:build !windows

package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHashTreeDoesNotOpenAFIFO: opening a FIFO under testdata/ would block the
// fingerprint until a writer appears.
func TestHashTreeDoesNotOpenAFIFO(t *testing.T) {
	root := writeModule(t, map[string]string{"pkg/a.go": "package pkg\n", "pkg/testdata/golden.json": "{}\n"})
	if err := syscall.Mkfifo(filepath.Join(root, "pkg", "testdata", "pipe"), 0o600); err != nil {
		t.Skipf("cannot create a FIFO here: %v", err)
	}
	done := make(chan string, 1)
	go func() {
		var b strings.Builder
		if err := hashPackageDir(&b, nil, root, "pkg"); err != nil {
			done <- "error: " + err.Error()
			return
		}
		done <- b.String()
	}()
	select {
	case got := <-done:
		require.NotContains(t, got, "error: ")
		assert.Contains(t, got, "\"pkg/testdata/pipe\" irregular p---------\n")
	case <-time.After(10 * time.Second):
		t.Fatal("hashPackageDir blocked on a FIFO")
	}
}
