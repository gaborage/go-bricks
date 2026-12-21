package testutil

import (
	"fmt"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingSkipper struct{ msg string }

func (*recordingSkipper) Helper() {}

func (r *recordingSkipper) Skip(args ...any) {
	r.msg = fmt.Sprint(args...)
}

func TestSkipOnHardwareFaultSkipsOnlyOnWindows(t *testing.T) {
	tests := []struct {
		name     string
		goos     string
		wantSkip bool
	}{
		{name: "windows", goos: "windows", wantSkip: true},
		{name: "linux", goos: "linux"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &recordingSkipper{}
			skipOnHardwareFault(rec, tt.goos)

			assert.Equal(t, tt.wantSkip, rec.msg != "")
			if tt.wantSkip {
				assert.Contains(t, rec.msg, "golang/go#81238")
			}
		})
	}
}

func TestSkipOnWindowsHardwareFaultFollowsTheHost(t *testing.T) {
	var probe *testing.T
	t.Run("probe", func(t *testing.T) {
		probe = t
		SkipOnWindowsHardwareFault(t)
	})

	require.NotNil(t, probe, "the probe subtest never ran: a -run filter must not exclude it")
	assert.Equal(t, runtime.GOOS == "windows", probe.Skipped())
}
