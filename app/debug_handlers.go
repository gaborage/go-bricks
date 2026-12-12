package app

import (
	"crypto/subtle"
	"fmt"
	"net"
	"net/http"
	"runtime"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/loopbackgrant"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/server"
)

// The app-envelope keys of the debug info body below.
const (
	appNameKey    = "name"
	appEnvKey     = "environment"
	appVersionKey = "version"
)

// debugResponse represents a standard debug endpoint response
type debugResponse struct {
	Timestamp time.Time `json:"timestamp"`
	Duration  string    `json:"duration"`
	Data      any       `json:"data"`
	Error     string    `json:"error,omitempty"`
}

// goroutineInfo contains information about goroutines
type goroutineInfo struct {
	Count      int              `json:"count"`
	ByState    map[string]int   `json:"by_state"`
	ByFunction map[string]int   `json:"by_function"`
	Stacks     []goroutineStack `json:"stacks,omitempty"`
	Leaks      []potentialLeak  `json:"potential_leaks,omitempty"`
}

// goroutineStack represents a single goroutine's stack trace
type goroutineStack struct {
	ID       int      `json:"id"`
	State    string   `json:"state"`
	Function string   `json:"function"`
	Stack    []string `json:"stack"`
}

// potentialLeak represents a goroutine that might be leaked
type potentialLeak struct {
	ID       int    `json:"id"`
	Function string `json:"function"`
	Duration string `json:"duration"`
	Reason   string `json:"reason"`
}

// gcInfo contains garbage collection information
type gcInfo struct {
	Stats       debug.GCStats `json:"stats"`
	MemBefore   uint64        `json:"mem_before"`
	MemAfter    uint64        `json:"mem_after"`
	Forced      bool          `json:"forced"`
	HeapObjects uint64        `json:"heap_objects"`
	HeapSize    uint64        `json:"heap_size"`
}

// DebugHandlers manages debug endpoints
type DebugHandlers struct {
	app    *App
	config *config.DebugConfig
	logger logger.Logger
}

// NewDebugHandlers creates a new debug handlers instance
func NewDebugHandlers(app *App, cfg *config.DebugConfig, log logger.Logger) *DebugHandlers {
	return &DebugHandlers{
		app:    app,
		config: cfg,
		logger: log,
	}
}

// RegisterDebugEndpoints registers all debug endpoints if enabled. It returns an error —
// fatal at startup — when enabling them would expose the group with no access control.
func (d *DebugHandlers) RegisterDebugEndpoints(r server.RouteRegistrar) error {
	if !d.config.Enabled {
		d.logger.Info().Msg("Debug endpoints disabled")
		return nil
	}

	exposed := d.exposedEndpoints()

	// SECURITY: this group renders what /ready deliberately withholds — full probe errors
	// including database connection identity, and per-key connection-pool detail. An empty
	// debug.allowedips used to yield a pass-through middleware backed only by a startup
	// WARN, leaving the whole group reachable by any peer that can reach the port. A WARN
	// is not a control, so registration is refused instead (ADR-049); either access-control
	// key satisfies the check.
	if len(exposed) > 0 && len(d.config.AllowedIPs) == 0 && !d.bearerTokenConfigured() {
		return fmt.Errorf("debug endpoints are enabled and would expose %s at %s with NO access control: "+
			"set debug.allowedips (env DEBUG_ALLOWEDIPS) and/or debug.bearertoken (env DEBUG_BEARERTOKEN), "+
			"or set debug.enabled to false",
			strings.Join(exposed, ", "), d.config.PathPrefix)
	}

	g := r.Group(d.config.PathPrefix)

	// Parse trusted proxies once and surface any invalid entries here so the warning is
	// logged a single time at registration rather than on every middleware construction.
	// The parsed nets are threaded into both security middlewares so each derives the client
	// IP from debug.trustedproxies rather than the engine-wide extractor's own trust set.
	trustedNets, invalid := server.ParseCIDRs(d.config.TrustedProxies)
	if len(invalid) > 0 {
		d.logger.Warn().
			Int("count", len(invalid)).
			Interface("entries", invalid).
			Msg("Debug endpoint trustedproxies list contains invalid CIDR entries; proxy headers from those ranges will not be trusted")
	}

	// Each control is applied only when it is configured, and the two compose rather than
	// one short-circuiting the other: with both set a request must come from an allowlisted
	// IP AND carry the token (ipWhitelist before auth — ordering preserved via Use order).
	// The refusal above guarantees at least one of them is present.
	if len(d.config.AllowedIPs) > 0 {
		g.Use(d.ipWhitelistMiddleware(trustedNets))
	}
	if d.bearerTokenConfigured() {
		g.Use(d.authMiddleware(trustedNets))
	}

	// Register endpoints
	if d.config.Endpoints.Goroutines {
		g.Add(http.MethodGet, "/goroutines", d.handleGoroutines)
	}
	if d.config.Endpoints.GC {
		g.Add(http.MethodGet, "/gc", d.handleGC)
		g.Add(http.MethodPost, "/gc", d.handleForceGC)
	}
	if d.config.Endpoints.Health {
		g.Add(http.MethodGet, "/health-debug", d.handleHealthDebug)
	}
	if d.config.Endpoints.Info {
		g.Add(http.MethodGet, "/info", d.handleInfo)
	}

	d.logger.Info().
		Str("prefix", d.config.PathPrefix).
		Msgf("Debug endpoints registered (allowed_ips=%d, auth_enabled=%t)",
			len(d.config.AllowedIPs), d.bearerTokenConfigured())

	return nil
}

// bearerTokenConfigured reports whether debug.bearertoken carries an actual credential.
// SECURITY: a whitespace-only value is not one. strings.Cut splits `Authorization: Bearer  `
// into scheme "Bearer" and token " ", which ConstantTimeCompare matches against a " " config
// value — so such a token would authenticate any caller that guesses its length in spaces.
// Trimming here keeps it from satisfying the access-control gate, wiring authMiddleware, or
// being reported as auth_enabled.
func (d *DebugHandlers) bearerTokenConfigured() bool {
	return strings.TrimSpace(d.config.BearerToken) != ""
}

// exposedEndpoints names, in registration order, the debug endpoints the current config
// enables. An empty result means the group would carry no routes at all.
func (d *DebugHandlers) exposedEndpoints() []string {
	var exposed []string
	if d.config.Endpoints.Goroutines {
		exposed = append(exposed, "goroutine dumps")
	}
	if d.config.Endpoints.GC {
		exposed = append(exposed, "GC endpoints")
	}
	if d.config.Endpoints.Health {
		exposed = append(exposed, "enhanced health")
	}
	if d.config.Endpoints.Info {
		exposed = append(exposed, "build info")
	}
	return exposed
}

// IPWhitelist manages a list of allowed IP networks for access control
type IPWhitelist struct {
	networks []*net.IPNet
	logger   logger.Logger
}

// NewIPWhitelist creates a new IP whitelist from a list of IP strings
func NewIPWhitelist(ips []string, log logger.Logger) *IPWhitelist {
	whitelist := &IPWhitelist{
		networks: make([]*net.IPNet, 0, len(ips)),
		logger:   log,
	}

	for _, ipStr := range ips {
		if network := whitelist.parseIPNetwork(ipStr); network != nil {
			whitelist.networks = append(whitelist.networks, network)
		}
	}

	return whitelist
}

// Contains checks if the given IP is allowed by this whitelist
func (w *IPWhitelist) Contains(ip net.IP) bool {
	for _, network := range w.networks {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

// parseIPNetwork parses and validates a single IP network string
func (w *IPWhitelist) parseIPNetwork(ipStr string) *net.IPNet {
	cleanIP := w.cleanIPString(ipStr)
	if cleanIP == "" {
		return nil
	}

	cidrIP := w.normalizeToCIDR(cleanIP)
	_, network, err := net.ParseCIDR(cidrIP)
	if err != nil {
		w.logger.Warn().Str("ip", ipStr).Err(err).Msg("Invalid IP in whitelist")
		return nil
	}

	return network
}

// cleanIPString removes whitespace and quotes from IP string
func (w *IPWhitelist) cleanIPString(ipStr string) string {
	cleanIP := strings.TrimSpace(ipStr)
	cleanIP = strings.Trim(cleanIP, "\"'")
	return cleanIP
}

// normalizeToCIDR converts single IPs to CIDR notation
func (w *IPWhitelist) normalizeToCIDR(ipStr string) string {
	if strings.Contains(ipStr, "/") {
		return ipStr
	}

	if strings.Contains(ipStr, ":") {
		return ipStr + "/128" // IPv6
	}
	return ipStr + "/32" // IPv4
}

// ipWhitelistMiddleware restricts access to allowed IPs. The trusted-proxy nets are parsed
// once by RegisterDebugEndpoints and threaded in so client-IP derivation is spoof-resistant.
// RegisterDebugEndpoints applies it only when the allowlist is non-empty; an empty allowlist
// yields a whitelist that matches nothing, so the failure mode is deny-all rather than the
// pass-through it used to be.
func (d *DebugHandlers) ipWhitelistMiddleware(trustedNets []*net.IPNet) server.MiddlewareFunc {
	whitelist := NewIPWhitelist(d.config.AllowedIPs, d.logger)
	return d.createIPCheckHandler(whitelist, trustedNets)
}

// createIPCheckHandler creates the middleware handler with IP validation.
// This middleware sees a raw *http.Request (c.Request()), outside echo's IPExtractor seam,
// so server.ClientIP is the derivation available here — and the right one: the allowlist is
// an access-control decision, so it keys on debug.trustedproxies, which defaults to empty
// (config/config.go) and therefore trusts no proxy and uses the immediate peer, whereas the
// engine's extractor trusts loopback, link-local and RFC1918 peers by default — correct for
// throttling, too permissive for an allowlist an operator must opt into.
func (d *DebugHandlers) createIPCheckHandler(whitelist *IPWhitelist, trustedNets []*net.IPNet) server.MiddlewareFunc {
	guard := loopbackgrant.NewGuard(d.logger, "debug")

	return func(c server.HandlerContext, next func() error) error {
		clientIP := server.ClientIP(c.Request(), trustedNets)
		ip := net.ParseIP(clientIP)
		if ip == nil {
			return d.handleAccessDenied(clientIP, "invalid IP")
		}
		if !whitelist.Contains(ip) {
			return d.handleAccessDenied(clientIP, "IP not whitelisted")
		}

		// The guard writes its own rate-limited line, so this refusal skips
		// handleAccessDenied and answers with the same body.
		if guard.Refuses(c.Request(), ip) {
			return server.NewForbiddenError("Access denied")
		}

		return next()
	}
}

// handleAccessDenied logs the denial and returns a forbidden error
func (d *DebugHandlers) handleAccessDenied(clientIP, reason string) error {
	d.logger.Warn().Str("client_ip", clientIP).Msgf("Debug endpoint access denied: %s", reason)
	return server.NewForbiddenError("Access denied")
}

// authMiddleware provides bearer token authentication. The trusted-proxy nets are threaded
// in so the invalid-token denial log records the same client IP the allowlist judges —
// server.ClientIP over the raw request, keyed on debug.trustedproxies.
func (d *DebugHandlers) authMiddleware(trustedNets []*net.IPNet) server.MiddlewareFunc {
	return func(c server.HandlerContext, next func() error) error {
		// SECURITY: defense-in-depth against a caller that registers this unconditionally.
		// RegisterDebugEndpoints wires it only when BearerToken carries a credential, but
		// with an empty or whitespace-only one `Authorization: Bearer ` would authenticate —
		// strings.Cut yields the same blank token and ConstantTimeCompare returns 1.
		if !d.bearerTokenConfigured() {
			return server.NewUnauthorizedError("Bearer token required")
		}

		authHeader := c.RequestHeader("Authorization")
		// The Authorization scheme is case-insensitive per RFC 7235; match it with EqualFold.
		scheme, token, ok := strings.Cut(authHeader, " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") {
			return server.NewUnauthorizedError("Bearer token required")
		}
		if subtle.ConstantTimeCompare([]byte(token), []byte(d.config.BearerToken)) != 1 {
			d.logger.Warn().Str("client_ip", server.ClientIP(c.Request(), trustedNets)).Msg("Debug endpoint access denied: invalid token")
			return server.NewUnauthorizedError("Invalid token")
		}

		return next()
	}
}

// newDebugResponse creates a standardized debug response
func (d *DebugHandlers) newDebugResponse(start time.Time, data any, err error) *debugResponse {
	resp := &debugResponse{
		Timestamp: start,
		Duration:  time.Since(start).String(),
		Data:      data,
	}
	if err != nil {
		resp.Error = err.Error()
	}
	return resp
}

// handleInfo returns basic system information
func (d *DebugHandlers) handleInfo(c server.HandlerContext) error {
	start := time.Now()

	info := map[string]any{
		"goroutines": runtime.NumGoroutine(),
		"go_version": runtime.Version(),
		"go_os":      runtime.GOOS,
		"go_arch":    runtime.GOARCH,
		"num_cpu":    runtime.NumCPU(),
		"debug_config": map[string]any{
			"enabled":      d.config.Enabled,
			"path_prefix":  d.config.PathPrefix,
			"auth_enabled": d.bearerTokenConfigured(),
			"allowed_ips":  len(d.config.AllowedIPs),
		},
	}

	// Add app-specific info if available
	if d.app.cfg != nil {
		info["app"] = map[string]any{
			appNameKey:    d.app.cfg.App.Name,
			appEnvKey:     d.app.cfg.App.Env,
			appVersionKey: d.app.cfg.App.Version,
		}
	}

	resp := d.newDebugResponse(start, info, nil)
	return c.JSON(http.StatusOK, resp)
}
