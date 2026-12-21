package testutil

import (
	"runtime"
	"testing"
)

const windowsHardwareFaultSkip = "skipped on Windows: recovering a hardware fault (nil-pointer dereference) " +
	"can crash the Go runtime there with \"exception dispatched below goroutine stack bottom\" (golang/go#81238)"

type skipper interface {
	Helper()
	Skip(args ...any)
}

// SkipOnWindowsHardwareFault skips a test, or one table case, that recovers a real
// hardware fault. On Windows hosts with AMX enabled the OS writes an exception frame
// larger than the runtime reserves below the goroutine stack, so the whole test
// binary dies (golang/go#81238). Linux and macOS keep running the test.
//
// Remove it once the pinned Go toolchain contains the fix for golang/go#81238 (the
// 1.27 backport is golang/go#82978).
func SkipOnWindowsHardwareFault(t testing.TB) {
	t.Helper()
	skipOnHardwareFault(t, runtime.GOOS)
}

func skipOnHardwareFault(t skipper, goos string) {
	t.Helper()
	if goos == "windows" {
		t.Skip(windowsHardwareFaultSkip)
	}
}
