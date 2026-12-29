package server

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/labstack/echo/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/testutil"
	"github.com/gaborage/go-bricks/logger"
	obtest "github.com/gaborage/go-bricks/observability/testing"
)

// maskedPathTargets are spellings of one value under probeSkipModuleRoute that every path sink
// must render as probeSkipBase+"/REDACTED" (#2212).
var maskedPathTargets = []struct {
	name   string
	target string
}{
	{name: "plain_value", target: probeSkipBase + "/" + parityPAN},
	{name: "percent_encoded_value", target: probeSkipBase + "/%34" + parityPAN[1:]},
	{name: "encoded_slash", target: probeSkipBase + "/" + parityPAN[:8] + "%2F" + parityPAN[8:]},
	{name: "encoded_probe_spelling", target: probeSkipEncodedHlth},
}

// TestFrameworkLinesRenderTheMaskedPath is the #2212 L6p tracer bullet for the WARN and ERROR
// sinks: a PAN in a path segment, however spelled, prints <base>/REDACTED in each of the
// tenant-rejection WARN, the IP pre-guard WARN, the three forwarded-client-cert WARNs, the
// tenant-owned family's refusal ERROR and the panic-guard ERROR, and no byte run of the value
// reaches any of them.
func TestFrameworkLinesRenderTheMaskedPath(t *testing.T) {
	const masked = probeSkipBase + "/" + maskToken
	sinks := []struct {
		name  string
		level string
		emit  func(l logger.Logger, c *echo.Context)
	}{
		{name: "tenant_rejection", level: "warn", emit: func(l logger.Logger, c *echo.Context) { logTenantRejection(l, c, "empty tenant") }},
		{name: "ip_preguard", level: "warn", emit: logIPPreGuardRejection},
		{name: "fcc_missing_identity", level: "warn", emit: logForwardedClientCertRejection},
		{name: "fcc_duplicate_header", level: "warn", emit: func(l logger.Logger, c *echo.Context) {
			logForwardedClientCertDuplicateWarning(l, c, errors.New("duplicated header"))
		}},
		{name: "fcc_leaf_not_decoded", level: "warn", emit: func(l logger.Logger, c *echo.Context) {
			logForwardedClientCertLeafWarning(l, c, errors.New("bad leaf"), "leaf")
		}},
		{name: "tenant_family_refusal", level: "error", emit: func(l logger.Logger, c *echo.Context) {
			logTenantRefusal(newHandlerContext(c, nil), l, reasonDenyError)
		}},
		{name: "panic_guard", level: "error", emit: func(l logger.Logger, c *echo.Context) { reportPanic(l, c, "boom", nil) }},
	}
	for _, sink := range sinks {
		for _, tc := range maskedPathTargets {
			t.Run(sink.name+"/"+tc.name, func(t *testing.T) {
				entry := emitOneLine(t, http.MethodGet, probeSkipModuleRoute, tc.target, sink.emit)
				assert.Equal(t, sink.level, entry.level)
				assertLineValue(t, entry, "path", masked)
				for _, text := range append([]string{entry.msg}, slices.Collect(maps.Values(entry.values))...) {
					assert.NotContains(t, text, parityPAN[:8], "no PAN byte run may reach the line")
					assert.NotContains(t, text, parityPAN[8:], "no PAN byte run may reach the line")
				}
			})
		}
	}
}

// TestStartLogsOnePathRenderingLinePerEngine pins the ADR-167 startup line: each engine the
// server starts states the inbound-path rule once, naming its listener and the mask token,
// before that listener serves a request; the action type keeps it out of trace sampling.
func TestStartLogsOnePathRenderingLinePerEngine(t *testing.T) {
	tests := []struct {
		name      string
		build     func(log *testLogger) *Server
		listeners []string
	}{
		{
			name:      "application_listener_only",
			build:     func(log *testLogger) *Server { return newServer(newProbeTestConfig(""), log) },
			listeners: []string{listenerApplication},
		},
		{
			name:      "with_probe_listener",
			build:     func(log *testLogger) *Server { return newProbeTestServer(newProbeTestConfig(""), log) },
			listeners: []string{ListenerProbes, listenerApplication},
		},
		{
			name: "with_sys_listener",
			build: func(log *testLogger) *Server {
				return newServer(newProbeTestConfig(""), log, withEphemeralProbeListener(), withEphemeralSysListener())
			},
			listeners: []string{ListenerProbes, ListenerSys, listenerApplication},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := &testLogger{}
			srv := tt.build(log)
			errCh := startServer(srv)
			waitForServerReady(t, srv)
			shutdownAndDrain(t, srv, errCh)

			var lines []testLogEntry
			for _, e := range log.logEntries() {
				if strings.HasPrefix(e.msg, "[server.paths] ") {
					lines = append(lines, e)
				}
			}
			require.Len(t, lines, len(tt.listeners), "one line per engine")
			for i, listener := range tt.listeners {
				assert.Equal(t, "info", lines[i].level)
				assert.Equal(t, "action", lines[i].values["log.type"])
				assert.Equal(t,
					"[server.paths] inbound paths render from the matched route template rule=masked_route_template listener="+
						listener+" token=REDACTED unmatched=REDACTED",
					lines[i].msg)
			}
		})
	}
}

// scanShape is one inbound request shape; in path, {t} is the tenant segment and {v} the value.
type scanShape struct {
	name, method, path string
	header             http.Header
	status             int    // in the default configuration
	rooted             bool   // path ignores server.path.base
	warn               string // a WARN the shape's branch must emit
}

// scanTenant is a path tenant the tenant-id grammar accepts and no checker holds; the tenancy
// shapes plant it, so scanNeedles adds its halves to the shared path and query needles.
const scanTenant = "tq8mr4xbvd6hy2kc"

var scanNeedles = append(slices.Clone(testutil.ScanNeedles), scanTenant[:8], scanTenant[8:])

var scanShapes = []scanShape{
	{name: "matched_route", method: http.MethodGet, path: "/t/{t}/items/{v}", status: http.StatusOK},
	{name: "head", method: http.MethodHead, path: "/t/{t}/items/{v}", status: http.StatusMethodNotAllowed},
	{name: "wrong_method", method: http.MethodPost, path: "/t/{t}/items/{v}", status: http.StatusMethodNotAllowed},
	{name: "options", method: http.MethodOptions, path: "/t/{t}/items/{v}", status: http.StatusNoContent},
	{name: "cors_preflight", method: http.MethodOptions, path: "/t/{t}/items/{v}", status: http.StatusNoContent, header: http.Header{
		"Origin": {"https://app.example"}, "Access-Control-Request-Method": {http.MethodGet},
	}},
	{name: "wildcard", method: http.MethodGet, path: "/t/{t}/files/7/a/{v}", status: http.StatusOK},
	{name: "inline_verb", method: http.MethodPost, path: "/t/{t}/orders/{v}:cancel", status: http.StatusOK},
	{name: "group_catch_all", method: http.MethodGet, path: "/t/{t}/admin/{v}", status: http.StatusNotFound},
	{name: "root_not_found", method: http.MethodGet, path: "/nowhere/{v}", status: http.StatusNotFound, rooted: true},
	{name: "handler_panic", method: http.MethodGet, path: "/t/{t}/boom/{v}", status: http.StatusInternalServerError},
	{name: "handler_error", method: http.MethodGet, path: "/t/{t}/fail/{v}", status: http.StatusInternalServerError},
	{name: "path_param_bind_failure", method: http.MethodGet, path: "/t/{t}/typed/{v}", status: http.StatusBadRequest},
	{name: "path_param_validation_failure", method: http.MethodGet, path: "/t/{t}/valid/{v}", status: http.StatusBadRequest},
}

// Path-reading configurations add these. A tenant segment outside the tenant-id grammar fails
// resolution at the seat; a well-formed one no checker holds reaches the handler adapter's
// refusal; a composite resolver's header wins before the path is read.
var (
	malformedTenantShape = scanShape{
		name: "malformed_path_tenant", method: http.MethodGet, path: "/t/{v}/items/{v}",
		status: http.StatusBadRequest, warn: `reason="resolver error"`,
	}
	unheldTenantShape = scanShape{
		name: "unheld_path_tenant", method: http.MethodGet, path: "/t/" + scanTenant + "/items/{v}",
		status: http.StatusBadRequest, warn: `reason="unknown tenant"`,
	}
	headerWonShape = scanShape{
		name: "header_won_tenant", method: http.MethodGet, path: "/t/" + scanTenant + "/items/{v}",
		status: http.StatusOK, header: http.Header{HeaderXTenantID: {observedKnownPathTenant}},
	}
)

type scanBindReq struct {
	N int `param:"n"`
}

type scanValidReq struct {
	Code string `param:"code" validate:"max=4"`
}

// scanLogger keeps what WithFields binds, which testLogger drops.
type scanLogger struct {
	*testLogger
	bound []string // guarded by testLogger.mu
}

func (l *scanLogger) WithFields(fields map[string]any) logger.Logger {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, v := range fields {
		l.bound = append(l.bound, k+"="+testutil.LogValueText(v))
	}
	return l
}

func (l *scanLogger) WithContext(any) logger.Logger { return l }

func (l *scanLogger) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.entries, l.logs, l.bound = nil, nil, nil
}

func (l *scanLogger) boundFields() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.bound)
}

// newScanServer builds a server through NewWithOptions with observability on, settings on
// top, mw (when set) on the module group before any route, and the scan routes.
func newScanServer(t testing.TB, settings map[string]any, log logger.Logger, mw MiddlewareFunc) *Server {
	t.Helper()
	all := map[string]any{
		"observability.enabled": true,
		"app.name":              testServiceName,
		"app.env":               "development",
		"app.rate.limit":        observedOpenLimit,
	}
	maps.Copy(all, settings)
	cfg, err := config.LoadFromMap(all)
	require.NoError(t, err)
	srv := NewWithOptions(cfg, log, Options{TenantChecker: testutil.TenantSet{observedKnownPathTenant: {}}})
	require.NoError(t, srv.setupErr)
	g := srv.ModuleGroup()
	if mw != nil {
		g.Use(mw)
	}
	ok := func(c HandlerContext) error { return c.String(http.StatusOK, "ok") }
	g.Add(http.MethodGet, "/t/:tenant/items/:id", ok)
	g.Add(http.MethodGet, "/t/:tenant/files/:id/*", ok)
	g.Add(http.MethodPost, `/t/:tenant/orders/:id\:cancel`, ok)
	g.Add(http.MethodGet, "/t/:tenant/boom/:id", func(HandlerContext) error { panic("scan handler panic") })
	g.Add(http.MethodGet, "/t/:tenant/fail/:id", func(HandlerContext) error { return errors.New("scan handler failure") })
	g.Group("/t/:tenant/admin", func(_ HandlerContext, next func() error) error { return next() }).Add(http.MethodGet, "/status", ok)
	hr := NewHandlerRegistry(srv.cfg, WithLogger(log))
	GET(hr, g, "/t/:tenant/typed/:n", func(scanBindReq, HandlerContext) (helloResp, IAPIError) { return helloResp{}, nil })
	GET(hr, g, "/t/:tenant/valid/:code", func(scanValidReq, HandlerContext) (helloResp, IAPIError) { return helloResp{}, nil })
	require.Empty(t, srv.RouteConflicts())
	return srv
}

// scanTarget renders shape's request target under base with value v in the path and q in the
// query.
func scanTarget(shape *scanShape, base, tenant, v, q string) string {
	p := strings.NewReplacer("{t}", tenant, "{v}", v).Replace(shape.path)
	if !shape.rooted {
		p = base + p
	}
	return p + "?q=" + q
}

// scanRig is a scan server wired to every sink the scan reads: the framework logger, the
// engine's own logger and a span exporter.
type scanRig struct {
	srv     *Server
	log     *scanLogger
	echoLog *bytes.Buffer
	exp     *tracetest.InMemoryExporter
}

func newScanRig(t testing.TB, exp *tracetest.InMemoryExporter, settings map[string]any, mw MiddlewareFunc) *scanRig {
	t.Helper()
	rig := &scanRig{log: &scanLogger{testLogger: &testLogger{}}, echoLog: &bytes.Buffer{}, exp: exp}
	rig.srv = newScanServer(t, settings, rig.log, mw)
	rig.srv.echo.Logger = slog.New(slog.NewTextHandler(rig.echoLog, nil))
	return rig
}

// serve clears every sink, sends one request to the engine and returns its status and the log
// texts it wrote, each labeled with where it came from; exp then holds its spans.
func (r *scanRig) serve(method, target string, header http.Header) (status int, texts map[string][]string) {
	r.log.reset()
	r.exp.Reset()
	r.echoLog.Reset()
	rec := httptest.NewRecorder()
	r.srv.echo.ServeHTTP(rec, observedRequest(method, target, "", header))

	texts = map[string][]string{"echo logger": {r.echoLog.String()}}
	for _, e := range r.log.logEntries() {
		kind := "log line"
		if strings.Contains(e.msg, " completed in ") {
			kind = "access line"
		}
		texts[kind+" message"] = append(texts[kind+" message"], e.msg)
		for _, k := range e.fields {
			texts[kind+" field "+k] = append(texts[kind+" field "+k], k+"="+e.values[k])
		}
	}
	texts["logger fields"] = r.log.boundFields()
	return rec.Code, texts
}

func findScanNeedles(texts map[string][]string, needles []string) []string {
	hits := make([]string, 0, len(texts))
	for _, label := range slices.Sorted(maps.Keys(texts)) {
		hits = append(hits, testutil.FindNeedles(label, texts[label], needles)...)
	}
	return hits
}

// scanConfig is one server configuration the scan runs every shape through.
type scanConfig struct {
	name     string
	settings map[string]any
	base     string
	tenant   string // the tenant segment; "" puts the value there
	extra    []scanShape
	header   http.Header
	warmups  int            // plain matched requests sent first, unscanned
	status   map[string]int // per-shape status overrides; "*" overrides every shape
	moduleMW bool
	bubble   bool   // run in a synctest bubble, so the pre-guard's bucket never refills
	warn     string // a WARN the configuration's branch must emit
}

func (c *scanConfig) want(shape *scanShape) int {
	if s, ok := c.status[shape.name]; ok {
		return s
	}
	return cmp.Or(c.status["*"], shape.status)
}

type scanRequest struct{ name, target string }

// requests spells shape's value every scan way, and the matched route also carries ~1 MiB.
func (c *scanConfig) requests(shape *scanShape) []scanRequest {
	out := make([]scanRequest, 0, len(testutil.ScanSpellings)+1)
	for _, sp := range testutil.ScanSpellings {
		out = append(out, scanRequest{sp.Name, scanTarget(shape, c.base, cmp.Or(c.tenant, sp.Value), sp.Value, testutil.ScanQuery)})
	}
	if shape.name == "matched_route" {
		big := testutil.ScanHead + strings.Repeat(testutil.ScanTail, 1<<17)
		out = append(out, scanRequest{"one_mib", scanTarget(shape, c.base, cmp.Or(c.tenant, big), big, testutil.ScanQuery)})
	}
	return out
}

func countWarns(lines []testLogEntry, substr string) int {
	if substr == "" {
		return 0
	}
	n := 0
	for _, e := range lines {
		if e.level == "warn" && strings.Contains(e.msg, substr) {
			n++
		}
	}
	return n
}

func pathTenancy(resolver string) map[string]any {
	m := map[string]any{
		"multitenant.enabled":               true,
		"multitenant.resolver.type":         resolver,
		"multitenant.resolver.path.prefix":  "/t",
		"multitenant.resolver.path.segment": 2,
	}
	if resolver == config.ResolverTypeComposite {
		m["multitenant.resolver.order"] = []string{config.ResolverTypeHeader, config.ResolverTypePath}
	}
	return m
}

var scanConfigs = []scanConfig{
	{name: "default"},
	{name: "base_path", settings: map[string]any{"server.path.base": "/api"}, base: "/api"},
	// Use on the module group with no base path is engine-wide: its catch-all pair takes every
	// unmatched and wrong-method request, so those answer 404.
	{
		name: "module_group_middleware", moduleMW: true,
		status: map[string]int{"head": http.StatusNotFound, "wrong_method": http.StatusNotFound, "options": http.StatusNotFound},
	},
	// Outside the /t prefix no tenant resolves, so the root 404 becomes the seat's 400.
	{
		name: "path_tenancy", settings: pathTenancy(config.ResolverTypePath), tenant: observedKnownPathTenant,
		extra: []scanShape{malformedTenantShape, unheldTenantShape}, status: map[string]int{"root_not_found": http.StatusBadRequest},
	},
	{
		name: "composite_header_then_path", settings: pathTenancy(config.ResolverTypeComposite), tenant: observedKnownPathTenant,
		extra: []scanShape{malformedTenantShape, unheldTenantShape, headerWonShape}, status: map[string]int{"root_not_found": http.StatusBadRequest},
	},
	{
		name: "forwarded_cert_parse_only", settings: map[string]any{"server.forwardedclientcert.enabled": true},
		header: http.Header{headerClientCertSubject: {"CN=scan-client"}, headerClientCertLeaf: {"not-a-certificate"}},
		warn:   warnFCCLeaf,
	},
	{
		name:     "forwarded_cert_required",
		settings: map[string]any{"server.forwardedclientcert.enabled": true, "server.forwardedclientcert.require": true},
		status:   map[string]int{"*": http.StatusUnauthorized, "cors_preflight": http.StatusNoContent},
	},
	{
		name:     "ip_preguard_past_threshold",
		settings: map[string]any{"app.rate.ippreguard.enabled": true, "app.rate.ippreguard.threshold": 1},
		warmups:  2, bubble: true,
		status: map[string]int{"*": http.StatusTooManyRequests, "cors_preflight": http.StatusNoContent},
		warn:   warnIPPreGuard,
	},
}

// runScanConfig serves every shape and spelling, plus a ~1 MiB value, through a server built
// for cfg, and fails on any needle any sink received.
func runScanConfig(t *testing.T, cfg *scanConfig) {
	tp := obtest.InstallTestTraceProvider(t)
	mp := obtest.InstallTestMeterProvider(t)
	mwCalls := 0
	var mw MiddlewareFunc
	if cfg.moduleMW {
		mw = func(_ HandlerContext, next func() error) error { mwCalls++; return next() }
	}
	rig := newScanRig(t, tp.Exporter, cfg.settings, mw)

	shapes := slices.Concat(scanShapes, cfg.extra)
	for range cfg.warmups {
		rig.serve(http.MethodGet, cfg.base+"/t/x/items/y", nil)
	}
	warns, logged := 0, 0
	for i := range shapes {
		shape := &shapes[i]
		for _, r := range cfg.requests(shape) {
			header := http.Header{}
			maps.Copy(header, shape.header)
			maps.Copy(header, cfg.header)
			status, texts := rig.serve(shape.method, r.target, header)
			logged += len(texts["access line message"]) + len(texts["log line message"])
			entries := rig.log.logEntries()
			warns += countWarns(entries, cfg.warn)
			if shape.warn != "" {
				assert.Equal(t, 1, countWarns(entries, shape.warn), "%s/%s missed its WARN", shape.name, r.name)
			}
			assert.Equal(t, cfg.want(shape), status, "%s/%s answered off its branch", shape.name, r.name)
			assert.Empty(t, findScanNeedles(texts, scanNeedles), "%s/%s: a request value reached a sink", shape.name, r.name)
			spans := tp.Exporter.GetSpans()
			assert.NotEmpty(t, spans, "%s/%s produced no span", shape.name, r.name)
			for j := range spans {
				obtest.AssertNoSpanMarkers(t, &spans[j], scanNeedles...)
			}
		}
	}
	require.Positive(t, logged, "no log line was recorded")
	rm := mp.Collect(t)
	points, err := testutil.MetricPointTexts(&rm)
	require.NoError(t, err)
	require.NotEmpty(t, points, "no metric data point was recorded")
	assert.Empty(t, testutil.FindNeedles("metric", points, scanNeedles))
	if cfg.moduleMW {
		assert.Positive(t, mwCalls, "the module-group middleware never ran")
	}
	if cfg.warn != "" {
		assert.Positive(t, warns, "the configuration's WARN never fired")
	}
}

// TestRequestShapesKeepValuesOutOfEverySink is #2551's scan: through a server NewWithOptions
// builds with observability on, every request shape in every value spelling, in each
// configuration, leaves no byte run of the path or query value in any log line (message and
// every field), span (name, attributes, status, events) or metric data point. The needles are
// the request's own bytes, never the masking function's output.
func TestRequestShapesKeepValuesOutOfEverySink(t *testing.T) {
	DefaultRouteRegistry.Clear()
	t.Cleanup(DefaultRouteRegistry.Clear)
	for i := range scanConfigs {
		cfg := &scanConfigs[i]
		t.Run(cfg.name, func(t *testing.T) {
			if cfg.bubble {
				synctest.Test(t, func(t *testing.T) { runScanConfig(t, cfg) })
				return
			}
			runScanConfig(t, cfg)
		})
	}
}

// TestRequestShapeScanReadsTheAccessLine is the scan's positive control: a value a consumer
// handler writes into its own error text is reported, in the access line's error field.
func TestRequestShapeScanReadsTheAccessLine(t *testing.T) {
	DefaultRouteRegistry.Clear()
	t.Cleanup(DefaultRouteRegistry.Clear)
	tp := obtest.InstallTestTraceProvider(t)
	rig := newScanRig(t, tp.Exporter, nil, nil)
	rig.srv.ModuleGroup().Add(http.MethodGet, "/echo/:id", func(c HandlerContext) error {
		return errors.New("consumer saw " + c.Param("id"))
	})

	status, texts := rig.serve(http.MethodGet, "/echo/"+testutil.ScanHead+testutil.ScanTail, nil)

	require.Equal(t, http.StatusInternalServerError, status)
	assert.Contains(t, findScanNeedles(texts, scanNeedles), "access line field error: "+testutil.ScanTail)
}

// fuzzWindow is the shortest generated byte run the fuzz target looks for in a sink.
const fuzzWindow = 8

// FuzzRequestValueReachesNoSink plants a generated value in the path and query of each scan
// shape on a default server and fails when any run of fuzzWindow generated bytes, raw or
// escaped, reaches a log line or a span. A run that the sinks print for a neutral value too
// (framework text such as the mask token) cannot be judged and is skipped.
func FuzzRequestValueReachesNoSink(f *testing.F) {
	for i := range scanShapes {
		f.Add(uint8(i), testutil.ScanHead+testutil.ScanTail)
	}
	f.Add(scanShapeIndex("matched_route"), testutil.ScanHead+"/"+testutil.ScanTail+"?#%")
	f.Add(scanShapeIndex("wildcard"), testutil.ScanHead+"\u00fc\u20ac"+testutil.ScanTail)
	f.Add(scanShapeIndex("inline_verb"), testutil.ScanHead+":cancel"+testutil.ScanTail)
	f.Add(scanShapeIndex("group_catch_all"), " "+testutil.ScanHead+"%2F"+testutil.ScanTail+" ")

	DefaultRouteRegistry.Clear()
	f.Cleanup(DefaultRouteRegistry.Clear)
	exp := installTestTracerProvider(f)
	rig := newScanRig(f, exp, nil, nil)

	var vocab strings.Builder
	for i := range scanShapes {
		shape := &scanShapes[i]
		_, texts := rig.serve(shape.method, scanTarget(shape, "", "x", "a", "a"), shape.header)
		for _, lines := range texts {
			vocab.WriteString(strings.Join(lines, "\n") + "\n")
		}
		fmt.Fprintf(&vocab, "%+v\n", exp.GetSpans()) // a superset of every span's text
	}
	framework := vocab.String()

	f.Fuzz(func(t *testing.T, shapeIdx uint8, value string) {
		shape := &scanShapes[int(shapeIdx)%len(scanShapes)]
		target := scanTarget(shape, "", "x", url.PathEscape(value), url.QueryEscape(value))
		if _, err := url.ParseRequestURI(target); err != nil {
			t.Skip()
		}
		_, texts := rig.serve(shape.method, target, shape.header)
		windows := fuzzWindows(framework, value)
		assert.Empty(t, findScanNeedles(texts, windows), "%s: generated bytes reached a sink", shape.name)
		spans := exp.GetSpans()
		for i := range spans {
			obtest.AssertNoSpanMarkers(t, &spans[i], windows...)
		}
	})
}

// fuzzWindows returns every distinct fuzzWindow-byte run of value, raw and escaped, that
// framework does not already print.
func fuzzWindows(framework, value string) []string {
	seen := map[string]bool{}
	var windows []string
	for _, s := range []string{value, url.PathEscape(value), url.QueryEscape(value)} {
		for i := 0; i+fuzzWindow <= len(s); i++ {
			if w := s[i : i+fuzzWindow]; !seen[w] && !strings.Contains(framework, w) {
				seen[w] = true
				windows = append(windows, w)
			}
		}
	}
	return windows
}

func scanShapeIndex(name string) uint8 {
	i := slices.IndexFunc(scanShapes, func(s scanShape) bool { return s.name == name })
	if i < 0 {
		panic("no scan shape " + name)
	}
	return uint8(i)
}
