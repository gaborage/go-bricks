package loopbackgrant

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/gaborage/go-bricks/logger"
)

// warnRecorder is a logger.Logger that records WARN lines. Only the methods the Guard calls
// are implemented; any other call panics on the nil embedded interface, which is the point.
type warnRecorder struct {
	logger.Logger
	lines []*warnLine
}

type warnLine struct {
	logger.LogEvent
	str map[string]string
	msg string
}

func (r *warnRecorder) Warn() logger.LogEvent {
	line := &warnLine{str: map[string]string{}}
	r.lines = append(r.lines, line)
	return line
}

func (l *warnLine) Str(key, value string) logger.LogEvent {
	l.str[key] = value
	return l
}

func (l *warnLine) Msg(msg string) { l.msg = msg }

func requestWith(headers map[string]string) *http.Request {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/_sys/job", http.NoBody)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req
}

func TestGuardRefusesWithoutALogger(t *testing.T) {
	guard := NewGuard(nil, "test")
	assert.True(t, guard.Refuses(requestWith(map[string]string{"Via": "1.1 relay"}), net.ParseIP("127.0.0.1")))
}

func TestGuardRefuses(t *testing.T) {
	tests := []struct {
		name    string
		granted string
		headers map[string]string
		want    bool
	}{
		{"forwarded", "127.0.0.1", map[string]string{"Forwarded": "for=203.0.113.7"}, true},
		{"x_forwarded_for", "127.0.0.1", map[string]string{"X-Forwarded-For": "203.0.113.7"}, true},
		{"x_real_ip", "127.0.0.1", map[string]string{"X-Real-IP": "203.0.113.7"}, true},
		{"x_forwarded_host", "127.0.0.1", map[string]string{"X-Forwarded-Host": "example.test"}, true},
		{"x_forwarded_proto", "127.0.0.1", map[string]string{"X-Forwarded-Proto": "https"}, true},
		{"via", "127.0.0.1", map[string]string{"Via": "1.1 relay"}, true},
		{"marker_with_empty_value", "127.0.0.1", map[string]string{"Via": ""}, true},
		{"marker_on_ipv6_localhost", "::1", map[string]string{"Via": "1.1 relay"}, true},
		{"marker_on_written_loopback_range", "127.0.0.6", map[string]string{"Via": "1.1 relay"}, true},
		{"loopback_without_marker", "127.0.0.1", nil, false},
		{"loopback_with_unlisted_headers", "127.0.0.1", map[string]string{"X-Request-Id": "abc", "X-Forwarded-Port": "443"}, false},
		{"non_loopback_with_marker", "10.0.0.1", map[string]string{"X-Forwarded-For": "203.0.113.7"}, false},
		{"non_loopback_ipv6_with_marker", "::6", map[string]string{"Via": "1.1 relay"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := &warnRecorder{}
			guard := NewGuard(rec, "test")
			assert.Equal(t, tt.want, guard.Refuses(requestWith(tt.headers), net.ParseIP(tt.granted)))
			if tt.want {
				assert.Len(t, rec.lines, 1, "a refusal is reported")
			} else {
				assert.Empty(t, rec.lines, "a grant that stands is not reported")
			}
		})
	}
}

func TestGuardRefusesNamesTheFirstListedMarker(t *testing.T) {
	rec := &warnRecorder{}
	guard := NewGuard(rec, "scheduler")

	req := requestWith(map[string]string{"Via": "1.1 caller-written", "X-Forwarded-For": "203.0.113.7"})
	require.True(t, guard.Refuses(req, net.ParseIP("127.0.0.6")))

	require.Len(t, rec.lines, 1)
	line := rec.lines[0]
	assert.Equal(t, "Loopback grant refused: request carries a relay marker", line.msg)
	assert.Equal(t, map[string]string{
		"surface":      "scheduler",
		"relay_marker": "X-Forwarded-For",
		"client_ip":    "127.0.0.6",
	}, line.str, "the line carries the marker's name and never a header value")
}

func TestGuardWarnsAtMostOncePerInterval(t *testing.T) {
	rec := &warnRecorder{}
	guard := NewGuard(rec, "scheduler")
	start := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	clock := start
	guard.now = func() time.Time { return clock }

	refuse := func() {
		t.Helper()
		require.True(t, guard.Refuses(requestWith(map[string]string{"Via": "1.1 relay"}), net.ParseIP("127.0.0.1")))
	}

	refuse()
	require.Len(t, rec.lines, 1, "the first refusal warns")

	clock = start.Add(warnInterval - time.Nanosecond)
	refuse()
	require.Len(t, rec.lines, 1, "a refusal inside the interval stays quiet and is still refused")

	clock = start.Add(warnInterval)
	refuse()
	require.Len(t, rec.lines, 2, "a refusal at the interval warns again")

	clock = start.Add(2*warnInterval - time.Nanosecond)
	refuse()
	require.Len(t, rec.lines, 2, "the interval restarts from the last line, not from the first")
}
