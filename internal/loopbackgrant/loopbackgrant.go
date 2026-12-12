// Package loopbackgrant judges access decisions that rest on a loopback address (ADR-187).
package loopbackgrant

import (
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/gaborage/go-bricks/logger"
)

// warnInterval bounds how often one Guard reports a refusal: the line tells an operator
// behind a proxy why they got a 403, and one a minute does that without letting a caller
// write the log.
const warnInterval = time.Minute

// relayMarkers are the request headers that signal a request passed through a proxy. A
// marker is never believed, only counted against a loopback grant, so a caller who writes
// one can only refuse their own request.
var relayMarkers = [...]string{
	"Forwarded",
	"X-Forwarded-For",
	"X-Real-IP",
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
	"Via",
}

// Guard refuses a loopback grant to a request that carries a relay marker. It is a
// heuristic, not a boundary: a proxy that adds no marker is not seen.
type Guard struct {
	log     logger.Logger
	surface string
	now     func() time.Time

	mu       sync.Mutex
	warnedAt time.Time
}

// NewGuard returns a Guard that reports its refusals to log under surface. A nil log
// keeps the refusals and drops the lines.
func NewGuard(log logger.Logger, surface string) *Guard {
	return &Guard{log: log, surface: surface, now: time.Now}
}

// Refuses reports whether r must be denied although the allowlist granted it: the granted
// address is a loopback one and r carries a relay marker. granted is the
// address the allowlist judged, not the raw peer, so a trusted proxy naming a non-loopback
// client is left alone.
func (g *Guard) Refuses(r *http.Request, granted net.IP) bool {
	if !granted.IsLoopback() {
		return false
	}
	marker := relayMarker(r.Header)
	if marker == "" {
		return false
	}
	g.warn(marker, granted)
	return true
}

// relayMarker returns the first relay marker h carries, or "". Presence counts, whatever
// the value.
func relayMarker(h http.Header) string {
	for _, name := range relayMarkers {
		if len(h.Values(name)) > 0 {
			return name
		}
	}
	return ""
}

// warn names the marker, never its value: the name comes from the fixed list above and the
// value is whatever the caller wrote.
func (g *Guard) warn(marker string, granted net.IP) {
	if g.log == nil {
		return
	}
	now := g.now()
	g.mu.Lock()
	// A zero warnedAt needs no case of its own: Sub saturates, so the first refusal is due.
	due := now.Sub(g.warnedAt) >= warnInterval
	if due {
		g.warnedAt = now
	}
	g.mu.Unlock()
	if !due {
		return
	}
	g.log.Warn().
		Str("surface", g.surface).
		Str("relay_marker", marker).
		Str("client_ip", granted.String()).
		Msg("Loopback grant refused: request carries a relay marker")
}
