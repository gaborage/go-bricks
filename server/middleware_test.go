package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	semconv "go.opentelemetry.io/otel/semconv/v1.45.0"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
	obtest "github.com/gaborage/go-bricks/observability/testing"
)

const (
	preSetupMarker  = "pre-setup"
	postSetupMarker = "post-setup"

	// Test probe endpoint paths
	testHealthPath = "/health"
	testReadyPath  = "/ready"

	defaultTenantHeader = "X-Tenant-ID"
	testDomain          = "example.com"
)

func TestSetupMiddlewares(t *testing.T) {
	tests := []struct {
		name   string
		config *config.Config
	}{
		{
			name: "standard_middleware_setup",
			config: &config.Config{
				App: config.AppConfig{
					Rate: config.RateConfig{
						Limit: 100,
						IPPreGuard: config.IPPreGuardConfig{
							Enabled:   true,
							Threshold: 1000,
						},
					},
				},
				Server: config.ServerConfig{
					Timeout: config.TimeoutConfig{
						Middleware: 30 * time.Second,
					},
				},
			},
		},
		{
			name: "zero_rate_limit_disabled",
			config: &config.Config{
				App: config.AppConfig{
					Rate: config.RateConfig{
						Limit: 0,
						IPPreGuard: config.IPPreGuardConfig{
							Enabled:   false,
							Threshold: 0,
						},
					},
				},
				Server: config.ServerConfig{
					Timeout: config.TimeoutConfig{
						Middleware: 30 * time.Second,
					},
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEngine()
			log := logger.New("disabled", false)

			// Setup middlewares
			setupMiddlewares(e, log, tt.config, true, testHealthPath, testReadyPath, seatInputs{})

			// Create test handler
			e.GET("/test", func(c *echo.Context) error {
				return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
			})

			// Test request
			req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
			rec := httptest.NewRecorder()

			e.ServeHTTP(rec, req)

			// Verify security headers are set
			assert.Equal(t, "1; mode=block", rec.Header().Get(HeaderXXSSProtection))
			assert.Equal(t, "nosniff", rec.Header().Get(HeaderXContentTypeOptions))
			assert.Equal(t, "SAMEORIGIN", rec.Header().Get(HeaderXFrameOptions))
			assert.Equal(t, "default-src 'self'", rec.Header().Get("Content-Security-Policy"))

			// HSTS header might not be set for HTTP in test environment
			hstsHeader := rec.Header().Get("Strict-Transport-Security")
			if hstsHeader != "" {
				assert.Contains(t, hstsHeader, "max-age=3600")
			}

			// Verify request ID is set
			assert.NotEmpty(t, rec.Header().Get(echo.HeaderXRequestID))

			// Timing header is opt-in (server.responsetime.enabled); the test
			// configs leave it at the zero-value default (disabled), so the
			// X-Response-Time header must be absent.
			assert.Empty(t, rec.Header().Get(HeaderXResponseTime))

			// Response should be successful
			assert.Equal(t, http.StatusOK, rec.Code)
		})
	}
}

// TestSetupMiddlewaresResponseTimeHeader verifies the X-Response-Time header is
// opt-in: absent under the default (disabled) config and present once
// server.responsetime.enabled is true.
func TestSetupMiddlewaresResponseTimeHeader(t *testing.T) {
	newCfg := func(enabled bool) *config.Config {
		return &config.Config{
			App: config.AppConfig{Rate: config.RateConfig{Limit: 100}},
			Server: config.ServerConfig{
				Timeout:      config.TimeoutConfig{Middleware: 30 * time.Second},
				ResponseTime: config.ResponseTimeConfig{Enabled: enabled},
			},
		}
	}

	t.Run("disabled_by_default_omits_header", func(t *testing.T) {
		e := newEngine()
		log := logger.New("disabled", false)
		setupMiddlewares(e, log, newCfg(false), true, testHealthPath, testReadyPath, seatInputs{})
		e.GET("/test", func(c *echo.Context) error {
			return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
		})

		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Get(HeaderXResponseTime),
			"X-Response-Time must be absent when server.responsetime.enabled is false")
	})

	t.Run("enabled_sets_header", func(t *testing.T) {
		e := newEngine()
		log := logger.New("disabled", false)
		setupMiddlewares(e, log, newCfg(true), true, testHealthPath, testReadyPath, seatInputs{})
		e.GET("/test", func(c *echo.Context) error {
			return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
		})

		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.NotEmpty(t, rec.Header().Get(HeaderXResponseTime),
			"X-Response-Time must be present when server.responsetime.enabled is true")
	})
}

func TestBuildTenantResolver(t *testing.T) {
	t.Run("header resolver wraps validation", func(t *testing.T) {
		cfg := &config.Config{Multitenant: config.MultitenantConfig{Resolver: config.ResolverConfig{Type: "header"}}}

		resolver, err := buildTenantResolver(cfg)
		require.NoError(t, err)
		require.IsType(t, &multitenant.ValidatingResolver{}, resolver)
		vr := resolver.(*multitenant.ValidatingResolver)
		assert.Equal(t, multitenant.DefaultTenantIDPattern(), vr.TenantRegex)
		require.IsType(t, &multitenant.HeaderResolver{}, vr.Resolver)
		hr := vr.Resolver.(*multitenant.HeaderResolver)
		assert.Equal(t, defaultTenantHeader, hr.HeaderName)
	})

	t.Run("subdomain resolver wraps validation", func(t *testing.T) {
		cfg := &config.Config{Multitenant: config.MultitenantConfig{Resolver: config.ResolverConfig{Type: "subdomain", Domain: testDomain}}}

		resolver, err := buildTenantResolver(cfg)
		require.NoError(t, err)
		require.IsType(t, &multitenant.ValidatingResolver{}, resolver)
		vr := resolver.(*multitenant.ValidatingResolver)
		assert.Equal(t, multitenant.DefaultTenantIDPattern(), vr.TenantRegex)
		require.IsType(t, &multitenant.SubdomainResolver{}, vr.Resolver)
		sr := vr.Resolver.(*multitenant.SubdomainResolver)
		assert.Equal(t, testDomain, sr.RootDomain)
	})

	t.Run("subdomain resolver builds from the normalized domain", func(t *testing.T) {
		cfg := &config.Config{Multitenant: config.MultitenantConfig{Resolver: config.ResolverConfig{Type: "subdomain", Domain: " ." + testDomain + " "}}}

		resolver, err := buildTenantResolver(cfg)
		require.NoError(t, err)
		vr := resolver.(*multitenant.ValidatingResolver)
		assert.Equal(t, testDomain, vr.Resolver.(*multitenant.SubdomainResolver).RootDomain)
		assert.Equal(t, " ."+testDomain+" ", cfg.Multitenant.Resolver.Domain, "the server's config is not normalized in place")
	})

	t.Run("composite resolver builds header and subdomain", func(t *testing.T) {
		cfg := &config.Config{Multitenant: config.MultitenantConfig{Resolver: config.ResolverConfig{
			Type: "composite", Header: defaultTenantHeader, Domain: testDomain,
			Order: []string{config.ResolverTypeSubdomain, config.ResolverTypeHeader},
		}}}

		resolver, err := buildTenantResolver(cfg)
		require.NoError(t, err)
		require.IsType(t, &multitenant.CompositeResolver{}, resolver)
		cr := resolver.(*multitenant.CompositeResolver)
		assert.Equal(t, multitenant.DefaultTenantIDPattern(), cr.TenantRegex)
		assert.Len(t, cr.Resolvers, 2)

		hasHeader := false
		hasSubdomain := false
		for _, r := range cr.Resolvers {
			switch typed := r.(type) {
			case *multitenant.HeaderResolver:
				hasHeader = true
				assert.Equal(t, defaultTenantHeader, typed.HeaderName)
			case *multitenant.SubdomainResolver:
				hasSubdomain = true
				assert.Equal(t, testDomain, typed.RootDomain)
			}
		}
		assert.True(t, hasHeader)
		assert.True(t, hasSubdomain)
	})
}

// unbuildableResolvers are resolver configs config.Validate refuses, each with the field the
// refusal names; a server that never ran Validate must refuse them too.
var unbuildableResolvers = []struct {
	name     string
	resolver config.ResolverConfig
	field    string
}{
	{name: "path_segment_zero", resolver: config.ResolverConfig{Type: config.ResolverTypePath}, field: "multitenant.resolver.path.segment"},
	{name: "subdomain_empty_domain", resolver: config.ResolverConfig{Type: config.ResolverTypeSubdomain}, field: "multitenant.resolver.domain"},
	{name: "subdomain_whitespace_domain", resolver: config.ResolverConfig{Type: config.ResolverTypeSubdomain, Domain: "  "}, field: "multitenant.resolver.domain"},
	{name: "unknown_type", resolver: config.ResolverConfig{Type: "bogus"}, field: "multitenant.resolver.type"},
	{name: "case_variant_type", resolver: config.ResolverConfig{Type: "Header"}, field: "multitenant.resolver.type"},
	{name: "composite_empty_order", resolver: config.ResolverConfig{Type: config.ResolverTypeComposite}, field: "multitenant.resolver.order"},
	{name: "composite_unbuildable_order", resolver: config.ResolverConfig{Type: config.ResolverTypeComposite, Order: []string{config.ResolverTypeSubdomain}}, field: "multitenant.resolver.domain"},
}

// TestSetupMiddlewaresRefusesAnUnbuildableTenantResolver pins the direct path: under
// multitenant.enabled an unbuildable resolver config is returned as an error naming the field
// and nothing is mounted, where a composite order fell back to config.DefaultResolverOrder()
// and any other type skipped the tenant seat.
func TestSetupMiddlewaresRefusesAnUnbuildableTenantResolver(t *testing.T) {
	for _, tt := range unbuildableResolvers {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{Multitenant: config.MultitenantConfig{Enabled: true, Resolver: tt.resolver}}
			e := newEngine()
			seat, err := setupMiddlewares(e, logger.New("disabled", false), cfg, false, testHealthPath, testReadyPath, seatInputs{})

			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.field)
			assert.False(t, seat.seated)
			e.GET("/test", func(c *echo.Context) error { return c.NoContent(http.StatusOK) })
			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody))
			assert.Empty(t, rec.Header().Get(echo.HeaderXRequestID), "no middleware is mounted")
		})
	}
}

// TestBuildCompositeResolverOrder pins the security fix: a spoofable X-Tenant-ID header
// cannot override a network-bound subdomain or path match on the recommended order, and an
// operator can still opt back into header-first explicitly.
func TestBuildCompositeResolverOrder(t *testing.T) {
	tests := []struct {
		name           string
		order          []string
		domain         string
		pathSegment    int
		expectedTypes  []any
		expectedTenant string
	}{
		{
			name:           "recommended_order_resolves_subdomain_over_spoofed_header",
			order:          []string{config.ResolverTypeSubdomain, config.ResolverTypeHeader},
			domain:         testDomain,
			expectedTypes:  []any{&multitenant.SubdomainResolver{}, &multitenant.HeaderResolver{}},
			expectedTenant: "a",
		},
		{
			name:           "recommended_order_resolves_path_over_spoofed_header",
			order:          []string{config.ResolverTypePath, config.ResolverTypeHeader},
			pathSegment:    1,
			expectedTypes:  []any{&multitenant.PathResolver{}, &multitenant.HeaderResolver{}},
			expectedTenant: "a",
		},
		{
			name:           "configured_header_first_order_is_honored",
			order:          []string{config.ResolverTypeHeader, config.ResolverTypeSubdomain},
			domain:         testDomain,
			expectedTypes:  []any{&multitenant.HeaderResolver{}, &multitenant.SubdomainResolver{}},
			expectedTenant: "b",
		},
		{
			name:           "configured_header_before_path_is_honored",
			order:          []string{config.ResolverTypeHeader, config.ResolverTypePath},
			pathSegment:    1,
			expectedTypes:  []any{&multitenant.HeaderResolver{}, &multitenant.PathResolver{}},
			expectedTenant: "b",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := &config.Config{Multitenant: config.MultitenantConfig{Resolver: config.ResolverConfig{
				Type:   config.ResolverTypeComposite,
				Header: defaultTenantHeader,
				Domain: tt.domain,
				Path:   config.PathResolverConfig{Segment: tt.pathSegment},
				Order:  tt.order,
			}}}

			resolver, err := buildTenantResolver(cfg)
			require.NoError(t, err)
			require.IsType(t, &multitenant.CompositeResolver{}, resolver)
			cr := resolver.(*multitenant.CompositeResolver)
			require.Len(t, cr.Resolvers, len(tt.expectedTypes))
			for i, want := range tt.expectedTypes {
				assert.IsType(t, want, cr.Resolvers[i])
			}

			// One request carrying tenant "a" on every network-bound source and a
			// conflicting tenant "b" on the spoofable header.
			ctx := context.Background()
			req := httptest.NewRequestWithContext(ctx, http.MethodGet, "/a/orders", http.NoBody)
			req.Host = "a." + testDomain
			req.Header.Set(defaultTenantHeader, "b")

			tenantID, err := cr.ResolveTenant(ctx, req)
			require.NoError(t, err)
			assert.Equal(t, tt.expectedTenant, tenantID)
		})
	}
}

// TestBuildCompositeResolverWiresEveryOrderEntry guards the silent-skip class:
// every name config accepts in resolver.order must actually build a sub-resolver
// here. A new entry added to config without a case below would otherwise pass
// validation and then never resolve a tenant.
func TestBuildCompositeResolverWiresEveryOrderEntry(t *testing.T) {
	order := config.DefaultResolverOrder()
	cfg := &config.Config{Multitenant: config.MultitenantConfig{Resolver: config.ResolverConfig{
		Type:   config.ResolverTypeComposite,
		Header: defaultTenantHeader,
		Domain: testDomain,
		Path:   config.PathResolverConfig{Segment: 1},
		Order:  order,
	}}}

	resolver, err := buildTenantResolver(cfg)
	require.NoError(t, err, "every entry config.DefaultResolverOrder() accepts must build a sub-resolver")
	require.IsType(t, &multitenant.CompositeResolver{}, resolver)
}

// TestBuildAdmittedResolverRefusesAnUnbuiltName pins that a type or order entry no case
// builds, as one config might admit later, is an error, never a resolver of another kind.
func TestBuildAdmittedResolverRefusesAnUnbuiltName(t *testing.T) {
	for _, resolverCfg := range []config.ResolverConfig{
		{Type: "future"},
		{Type: config.ResolverTypeComposite, Order: []string{config.ResolverTypeHeader, "future"}},
	} {
		resolver, err := buildAdmittedResolver(&resolverCfg, nil)
		require.ErrorContains(t, err, `no tenant resolver for "future"`)
		assert.Nil(t, resolver)
	}
}

func TestMiddlewareOrder(t *testing.T) {
	e := newEngine()
	log := logger.New("disabled", false)
	cfg := &config.Config{
		App: config.AppConfig{Rate: config.RateConfig{Limit: 100}},
		Server: config.ServerConfig{
			Timeout: config.TimeoutConfig{
				Middleware: 30 * time.Second,
			},
		},
	}

	var middlewareOrder []string

	// Add tracking middleware to verify order
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			middlewareOrder = append(middlewareOrder, preSetupMarker)
			return next(c)
		}
	})

	setupMiddlewares(e, log, cfg, true, testHealthPath, testReadyPath, seatInputs{})

	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			middlewareOrder = append(middlewareOrder, postSetupMarker)
			return next(c)
		}
	})

	e.GET("/test", func(c *echo.Context) error {
		middlewareOrder = append(middlewareOrder, "handler")
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	assert.NotEmpty(t, rec.Header().Get(echo.HeaderXRequestID))

	// Verify middleware executed in correct order
	assert.Contains(t, middlewareOrder, preSetupMarker)
	assert.Contains(t, middlewareOrder, postSetupMarker)
	assert.Contains(t, middlewareOrder, "handler")

	// Verify pre-setup comes before post-setup
	preIndex := -1
	postIndex := -1
	handlerIndex := -1

	for i, mw := range middlewareOrder {
		switch mw {
		case preSetupMarker:
			preIndex = i
		case postSetupMarker:
			postIndex = i
		case "handler":
			handlerIndex = i
		}
	}

	assert.Less(t, preIndex, postIndex, "pre-setup should come before post-setup")
	assert.Less(t, postIndex, handlerIndex, "post-setup should come before handler")
}

func TestMiddlewareBodyLimit(t *testing.T) {
	e := newEngine()
	log := logger.New("disabled", false)
	cfg := &config.Config{
		App: config.AppConfig{Rate: config.RateConfig{Limit: 100}},
		Server: config.ServerConfig{
			Timeout: config.TimeoutConfig{
				Middleware: 30 * time.Second,
			},
		},
	}

	setupMiddlewares(e, log, cfg, true, testHealthPath, testReadyPath, seatInputs{})

	e.POST("/test", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})

	t.Run("body_within_limit", func(t *testing.T) {
		body := strings.NewReader(`{"data": "small payload"}`)
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test", body)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("body_exceeds_limit", func(t *testing.T) {
		// Create a payload larger than 10MB
		largePayload := strings.Repeat("x", 11*1024*1024) // 11MB
		body := strings.NewReader(largePayload)
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test", body)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		e.ServeHTTP(rec, req)

		// Should be rejected due to body size limit
		assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
	})
}

func TestMiddlewareBodyLimitFromConfig(t *testing.T) {
	log := logger.New("disabled", false)

	buildEngine := func(limit int64) *echo.Echo {
		e := newEngine()
		cfg := &config.Config{
			App: config.AppConfig{Rate: config.RateConfig{Limit: 100}},
			Server: config.ServerConfig{
				Timeout:   config.TimeoutConfig{Middleware: 30 * time.Second},
				BodyLimit: limit,
			},
		}
		setupMiddlewares(e, log, cfg, true, testHealthPath, testReadyPath, seatInputs{})
		e.POST("/test", func(c *echo.Context) error {
			return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
		})
		return e
	}

	post := func(e *echo.Echo, size int) int {
		body := strings.NewReader(strings.Repeat("x", size))
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test", body)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec.Code
	}

	t.Run("configured_limit_is_enforced", func(t *testing.T) {
		e := buildEngine(1024) // 1 KB
		assert.Equal(t, http.StatusOK, post(e, 512))
		assert.Equal(t, http.StatusRequestEntityTooLarge, post(e, 2048))
	})

	t.Run("non_positive_limit_falls_back_to_default", func(t *testing.T) {
		// This pins the BACKSTOP, not the default's owner: config.normalizeServer fills a
		// zero and refuses a negative, so neither value reaches here on a validated path.
		// What is tested is the construction paths trustedProxyOptions names, which never
		// run Validate — for those, a 0 or -1 must still resolve to the shared 10 MB cap.
		// Handing echo BodyLimit(0) would not uncap the server, it would 413 every request
		// with a body (echo compares ContentLength > LimitBytes), so the guard is what
		// keeps an unvalidated config serving at all. Pin the boundary tightly against
		// DefaultBodyLimitBytes: a body just under it passes, one just over it is rejected.
		underDefault := int(config.DefaultBodyLimitBytes) - 1024
		overDefault := int(config.DefaultBodyLimitBytes) + 1024
		for _, limit := range []int64{0, -1} {
			e := buildEngine(limit)
			assert.Equal(t, http.StatusOK, post(e, underDefault),
				"limit %d must fall back to the 10 MB default (accepts an under-default body)", limit)
			assert.Equal(t, http.StatusRequestEntityTooLarge, post(e, overDefault),
				"limit %d must fall back to the 10 MB default (rejects an over-default body)", limit)
		}
	})
}

func TestGzipMiddleware(t *testing.T) {
	e := newEngine()
	log := logger.New("disabled", false)
	cfg := &config.Config{
		App: config.AppConfig{Rate: config.RateConfig{Limit: 100}},
		Server: config.ServerConfig{
			Timeout: config.TimeoutConfig{
				Middleware: 30 * time.Second,
			},
		},
	}

	setupMiddlewares(e, log, cfg, true, testHealthPath, testReadyPath, seatInputs{})

	// Create handler that returns large response
	largeResponse := strings.Repeat("This is a test response that should be compressed. ", 100)
	e.GET("/test", func(c *echo.Context) error {
		return c.String(http.StatusOK, largeResponse)
	})

	t.Run("gzip_compression_enabled", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()

		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"))
		assert.Contains(t, rec.Header().Values(echo.HeaderVary), "Accept-Encoding")

		// Compressed response should be smaller than original
		assert.Less(t, len(rec.Body.Bytes()), len(largeResponse))
	})

	t.Run("no_compression_when_not_requested", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
		// No Accept-Encoding header
		rec := httptest.NewRecorder()

		e.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Get("Content-Encoding"))

		// Uncompressed response should match original length
		assert.Len(t, rec.Body.String(), len(largeResponse))
	})
}

// TestGzipMiddlewareMinLength verifies the server.gzip.minlength wiring: responses
// smaller than the configured threshold are sent uncompressed, larger ones gzipped.
func TestGzipMiddlewareMinLength(t *testing.T) {
	e := newEngine()
	log := logger.New("disabled", false)
	cfg := &config.Config{
		App: config.AppConfig{Rate: config.RateConfig{Limit: 100}},
		Server: config.ServerConfig{
			Timeout: config.TimeoutConfig{Middleware: 30 * time.Second},
			Gzip:    config.GzipConfig{MinLength: 2048},
		},
	}
	setupMiddlewares(e, log, cfg, true, testHealthPath, testReadyPath, seatInputs{})

	e.GET("/small", func(c *echo.Context) error { return c.String(http.StatusOK, "tiny") })
	e.GET("/large", func(c *echo.Context) error {
		return c.String(http.StatusOK, strings.Repeat("compress me please. ", 200)) // ~4000 bytes
	})

	t.Run("below_minlength_not_compressed", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/small", http.NoBody)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Get("Content-Encoding"),
			"responses below server.gzip.minlength must not be compressed")
	})

	t.Run("above_minlength_compressed", func(t *testing.T) {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/large", http.NoBody)
		req.Header.Set("Accept-Encoding", "gzip")
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		assert.Equal(t, http.StatusOK, rec.Code)
		assert.Equal(t, "gzip", rec.Header().Get("Content-Encoding"),
			"responses above server.gzip.minlength must be compressed")
	})
}

func TestRecoveryMiddleware(t *testing.T) {
	e := newEngine()
	log := logger.New("debug", false) // Enable logging to capture panic logs
	cfg := &config.Config{
		App: config.AppConfig{Rate: config.RateConfig{Limit: 100}},
		Server: config.ServerConfig{
			Timeout: config.TimeoutConfig{
				Middleware: 30 * time.Second,
			},
		},
	}

	setupMiddlewares(e, log, cfg, true, testHealthPath, testReadyPath, seatInputs{})

	// Handler that panics
	e.GET("/panic", func(_ *echo.Context) error {
		panic("test panic")
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/panic", http.NoBody)
	rec := httptest.NewRecorder()

	// This should not crash the server
	e.ServeHTTP(rec, req)

	// Should return 500 Internal Server Error
	assert.Equal(t, http.StatusInternalServerError, rec.Code)

	// Should have request ID in response
	assert.NotEmpty(t, rec.Header().Get(echo.HeaderXRequestID))
}

func TestSecurityHeaders(t *testing.T) {
	e := newEngine()
	log := logger.New("disabled", false)
	cfg := &config.Config{
		App: config.AppConfig{Rate: config.RateConfig{Limit: 100}},
		Server: config.ServerConfig{
			Timeout: config.TimeoutConfig{
				Middleware: 30 * time.Second,
			},
		},
	}

	setupMiddlewares(e, log, cfg, true, testHealthPath, testReadyPath, seatInputs{})

	e.GET("/test", func(c *echo.Context) error {
		return c.JSON(http.StatusOK, map[string]string{"status": "ok"})
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", http.NoBody)
	rec := httptest.NewRecorder()

	e.ServeHTTP(rec, req)

	// Test all security headers
	securityHeaders := map[string]string{
		"X-XSS-Protection":        "1; mode=block",
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "SAMEORIGIN",
		"Content-Security-Policy": "default-src 'self'",
	}

	for header, expectedValue := range securityHeaders {
		assert.Equal(t, expectedValue, rec.Header().Get(header),
			"Security header %s should be set correctly", header)
	}

	// HSTS header should contain max-age (note: HSTS may not be set for HTTP in test)
	hstsHeader := rec.Header().Get("Strict-Transport-Security")
	if hstsHeader != "" {
		assert.Contains(t, hstsHeader, "max-age=3600")
	}
}

// forwardedCertRequireWarnNeedle is the distinguishing fragment of the startup
// WARN that setupIdentityMiddlewares emits when require implies registration.
const forwardedCertRequireWarnNeedle = "forwardedclientcert.require=true with enabled=false"

// newForwardedCertCfg builds a minimal setupMiddlewares config carrying the
// given forwarded-client-cert posture.
func newForwardedCertCfg(enabled, requireIdentity bool) *config.Config {
	return &config.Config{
		App: config.AppConfig{Rate: config.RateConfig{Limit: 100}},
		Server: config.ServerConfig{
			Timeout:             config.TimeoutConfig{Middleware: 30 * time.Second},
			ForwardedClientCert: config.ForwardedClientCertConfig{Enabled: enabled, Require: requireIdentity},
		},
	}
}

// forwardedCertProbe drives one request through e and reports the status code
// plus whether the middleware exposed an identity on the request context.
func forwardedCertProbe(e *echo.Echo, path string, withCertHeaders bool) (code int, sawIdentity bool) {
	e.GET(path, func(c *echo.Context) error {
		_, sawIdentity = ForwardedClientCertFromContext(c.Request().Context())
		return c.String(http.StatusOK, "ok")
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, http.NoBody)
	if withCertHeaders {
		req.Header.Set(headerClientCertSubject, testForwardedCertSubject)
		req.Header.Set(headerClientCertSerialNumber, testForwardedCertSerial)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec.Code, sawIdentity
}

// TestForwardedClientCertRequireWithoutEnabledFailsClosed is the regression pin
// for the app.NewWithConfig bypass: that path never calls config.Validate, so a
// programmatic config with Require set and Enabled left false used to register
// no middleware at all and serve every request unauthenticated. Require now
// implies registration, so the request is rejected.
func TestForwardedClientCertRequireWithoutEnabledFailsClosed(t *testing.T) {
	t.Run("unauthenticated_request_is_rejected", func(t *testing.T) {
		e := newTenantTestEcho()
		setupMiddlewares(e, &capturingLogger{}, newForwardedCertCfg(false, true), true, testHealthPath, testReadyPath, seatInputs{})

		code, sawIdentity := forwardedCertProbe(e, "/check", false)

		assert.Equal(t, http.StatusUnauthorized, code,
			"require=true must fail closed even though enabled was left false")
		assert.False(t, sawIdentity, "the handler must never run for a rejected request")
	})

	// The probe skipper is passed through unchanged in the require-implied case:
	// ALB health checks present no client certificate, so requiring identity must
	// never take the target group down.
	t.Run("health_probe_still_bypasses", func(t *testing.T) {
		e := newTenantTestEcho()
		setupMiddlewares(e, &capturingLogger{}, newForwardedCertCfg(false, true), true, testHealthPath, testReadyPath, seatInputs{})

		code, _ := forwardedCertProbe(e, testHealthPath, false)

		assert.Equal(t, http.StatusOK, code, "health probes must stay exempt when require implies registration")
	})

	t.Run("ready_probe_still_bypasses", func(t *testing.T) {
		e := newTenantTestEcho()
		setupMiddlewares(e, &capturingLogger{}, newForwardedCertCfg(false, true), true, testHealthPath, testReadyPath, seatInputs{})

		code, _ := forwardedCertProbe(e, testReadyPath, false)

		assert.Equal(t, http.StatusOK, code, "ready probes must stay exempt when require implies registration")
	})
}

// TestForwardedClientCertDisabledStaysDisabled pins the all-zero posture: the
// middleware must remain unwired, so the accessor reports absent even when a
// caller sends the headers.
func TestForwardedClientCertDisabledStaysDisabled(t *testing.T) {
	capturer := &capturingLogger{}
	e := newTenantTestEcho()
	setupMiddlewares(e, capturer, newForwardedCertCfg(false, false), true, testHealthPath, testReadyPath, seatInputs{})
	assert.NotContains(t, strings.Join(capturer.warns, "\n"), forwardedCertRequireWarnNeedle,
		"the all-zero posture must not warn")

	code, sawIdentity := forwardedCertProbe(e, "/check", true)

	assert.Equal(t, http.StatusOK, code)
	assert.False(t, sawIdentity, "neither flag set — the middleware must never be registered")
}

// TestForwardedClientCertEnabledWithoutRequireStillRegisters guards the widened
// condition against collapsing to require-only: enabled alone must keep wiring
// the parse-and-expose middleware.
func TestForwardedClientCertEnabledWithoutRequireStillRegisters(t *testing.T) {
	e := newTenantTestEcho()
	setupMiddlewares(e, &capturingLogger{}, newForwardedCertCfg(true, false), true, testHealthPath, testReadyPath, seatInputs{})

	code, sawIdentity := forwardedCertProbe(e, "/check", true)

	assert.Equal(t, http.StatusOK, code, "require=false never rejects")
	assert.True(t, sawIdentity, "enabled=true alone must still register the middleware")
}

// TestForwardedClientCertRequireImpliedWarn pins the startup WARN to exactly the
// incoherent combination — a coherent require+enabled config must stay silent.
func TestForwardedClientCertRequireImpliedWarn(t *testing.T) {
	tests := []struct {
		name     string
		enabled  bool
		wantWarn bool
	}{
		{name: "require_without_enabled_warns", enabled: false, wantWarn: true},
		{name: "require_with_enabled_is_silent", enabled: true, wantWarn: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			capturer := &capturingLogger{}
			setupMiddlewares(newTenantTestEcho(), capturer, newForwardedCertCfg(tc.enabled, true),
				true, testHealthPath, testReadyPath, seatInputs{})

			joined := strings.Join(capturer.warns, "\n")
			if tc.wantWarn {
				assert.Contains(t, joined, forwardedCertRequireWarnNeedle)
				assert.Contains(t, joined, "Set enabled=true explicitly.",
					"the WARN must name the remedy, not just the symptom")
			} else {
				assert.NotContains(t, joined, forwardedCertRequireWarnNeedle,
					"a coherent require+enabled config must not warn")
			}
		})
	}
}

// testHeaderResolver validates header resolver properties

// TestRecoveredPanicNeverReachesTheSpan pins ADR-081 on the HTTP lane. The OTel
// middleware is OUTER to Recover, so it reads the error Recover produces and puts
// it in the span status description — off-platform, on every panicking request,
// in production posture. Echo builds that error with its own `fmt.Errorf("%v", r)`,
// or uses the panic value verbatim when it is already an error, so both shapes
// must be covered: testing only panic("string") would pass while missing the
// panic(fmt.Errorf(...)) case entirely.
func TestRecoveredPanicNeverReachesTheSpan(t *testing.T) {
	tests := []struct {
		name     string
		panicVal any
		wantType string
	}{
		{name: "bare_string", panicVal: recoverProbeSecret, wantType: "string"},
		// fmt.Errorf WITHOUT %w yields *errors.errorString; the point of the case is
		// that Echo adopts an error panic verbatim and renders nothing, so the value
		// would walk through untouched without a first-party %T.
		{name: "plain_error", panicVal: fmt.Errorf("boom: %s", recoverProbeSecret), wantType: "*errors.errorString"},
		{name: "wrapped_error", panicVal: fmt.Errorf("boom: %w", errors.New(recoverProbeSecret)), wantType: "*fmt.wrapError"},
		// The decisive case: a consumer's own error type. Anything that reads the
		// type off Echo's WRAPPED error reports *errors.errorString here and loses
		// the only diagnostic ADR-081 trades the value for.
		{name: "domain_error", panicVal: &probeDomainError{}, wantType: "*server.probeDomainError"},
		{name: "struct_value", panicVal: struct{ Token string }{recoverProbeSecret}, wantType: "struct { Token string }"},
		{name: "map_value", panicVal: map[string]string{"token": recoverProbeSecret}, wantType: "map[string]string"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exporter := tracetest.NewInMemoryExporter()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))

			// Restore the process-wide provider: the OTel middleware caches the
			// provider at SETUP time, so a provider left installed outlives this
			// test and silently changes what every later test in the binary records.
			prevTP := otel.GetTracerProvider()
			// no Shutdown: the first-installed provider is otel's permanent delegate (internal/global/state.go sync.Once, #1093)
			t.Cleanup(func() { otel.SetTracerProvider(prevTP) })
			otel.SetTracerProvider(tp)

			cfg := &config.Config{}
			cfg.App.Name = "panic-span"
			cfg.App.Env = "production"

			e := newEngine()
			setupMiddlewares(e, logger.New("disabled", true), cfg, true, "/health", "/ready", seatInputs{})
			e.GET("/boom", func(*echo.Context) error { panic(tt.panicVal) })

			rec := httptest.NewRecorder()
			e.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/boom", http.NoBody))
			require.NoError(t, tp.ForceFlush(t.Context()))

			spans := exporter.GetSpans()
			require.NotEmpty(t, spans, "the OTel middleware must have produced a span")
			for _, s := range spans {
				// SECURITY: panic value - recoverProbeSecret is a synthetic constant
				// declared in this file, so printing it on failure discloses nothing.
				// NotContains is deliberate: the container is what a maintainer needs to
				// see, and panic_guard_test.go asserts the same absence the same way.
				assert.NotContains(t, s.Status.Description, recoverProbeSecret,
					"span status description discloses the panic value")
				assert.Contains(t, s.Status.Description, tt.wantType,
					"span status description should name the panic value's TYPE")
				for _, ev := range s.Events {
					for _, attr := range ev.Attributes {
						// SECURITY: panic value - see above; the constant is synthetic,
						// so NotContains may render the attribute.
						assert.NotContainsf(t, attr.Value.String(), recoverProbeSecret,
							"span event attribute %q discloses the panic value", attr.Key)
					}
				}
			}
			assert.Equal(t, http.StatusInternalServerError, rec.Code)
		})
	}
}

// recoverProbeSecret stands in for anything sensitive a handler might panic with.
const recoverProbeSecret = "not-a-real-secret-5512"

// probeDomainError stands in for a consumer's own error type.
type probeDomainError struct{}

func (*probeDomainError) Error() string { return "domain failure: " + recoverProbeSecret }

// TestSanitizePanicValuePreservesTheAbortContract pins net/http's sentinel: it
// must reach the server untouched, exactly as Echo's own Recover re-panics it.
// Sanitizing it would swallow a connection abort into a 500.
func TestSanitizePanicValuePreservesTheAbortContract(t *testing.T) {
	mw := sanitizePanicValue()
	h := mw(func(*echo.Context) error { panic(http.ErrAbortHandler) })

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = h(nil)
	}()

	assert.Equal(t, http.ErrAbortHandler, recovered,
		"the abort sentinel must propagate unchanged, not become a panicTypeError")
}

// TestSanitizePanicValueStillYieldsAPanicStackError pins the dependency the HTTP
// error handler has on Echo's shape: server.New does errors.As(&*PanicStackError)
// to emit its structured "Panic recovered" line with the stack. Sanitizing must
// not break that, or the panic log silently stops.
func TestSanitizePanicValueStillYieldsAPanicStackError(t *testing.T) {
	e := newEngine()
	cfg := &config.Config{}
	cfg.App.Name = "panic-shape"
	setupMiddlewares(e, logger.New("disabled", true), cfg, false, "/health", "/ready", seatInputs{})

	var seen error
	e.HTTPErrorHandler = func(_ *echo.Context, err error) { seen = err }
	e.GET("/boom", func(*echo.Context) error { panic(recoverProbeSecret) })
	e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/boom", http.NoBody))

	var pse *middleware.PanicStackError
	require.ErrorAs(t, seen, &pse, "server.New's errors.As branch must still match")
	assert.NotEmpty(t, pse.Stack, "the stack must survive — it identifies the panic site")
	// SECURITY: panic value - see the span assertions above; the constant is
	// synthetic, so NotContains may render the error.
	assert.NotContains(t, seen.Error(), recoverProbeSecret,
		"the rendered error discloses the panic value")
	assert.Contains(t, seen.Error(), "panic (type: string)")

	// Pins the ONE assumption this design makes about Echo: that Recover adopts an
	// error panic verbatim (`tmpErr, ok := r.(error)`) instead of rendering it. If a
	// future Echo renders instead, Unwrap stops being our type and every panic
	// collapses to *errors.errorString — the exact degradation this design exists to
	// avoid — while the message text above still reads correctly. Assert the TYPE, or
	// the regression is silent.
	var typed *panicTypeError
	assert.ErrorAs(t, pse.Unwrap(), &typed,
		"Echo must adopt the sanitized error verbatim; if it renders it instead, the true panic type is lost")
}

// TestSanitizePanicValueKeepsTheOriginalFrameInTheStack pins diagnostics, not
// secrecy. Re-panicking means Echo's runtime.Stack runs at ITS recover point,
// after unwinding began — if the original frames were lost the stack would name
// only the sanitizer, and a test that merely checks the secret is absent would
// pass while the panic site had become unfindable.
func TestSanitizePanicValueKeepsTheOriginalFrameInTheStack(t *testing.T) {
	e := newEngine()
	cfg := &config.Config{}
	cfg.App.Name = "panic-stack"
	setupMiddlewares(e, logger.New("disabled", true), cfg, false, "/health", "/ready", seatInputs{})

	var seen error
	e.HTTPErrorHandler = func(_ *echo.Context, err error) { seen = err }
	e.GET("/boom", theOriginalPanickingHandler)
	e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/boom", http.NoBody))

	var pse *middleware.PanicStackError
	require.ErrorAs(t, seen, &pse)
	assert.Contains(t, string(pse.Stack), "theOriginalPanickingHandler",
		"the stack must still name the function that panicked, not just the sanitizer")
	// SECURITY: panic value - see the span assertions above; the constant is
	// synthetic, so NotContains may render the stack.
	assert.NotContains(t, string(pse.Stack), recoverProbeSecret,
		"the stack discloses the panic value")
}

// theOriginalPanickingHandler is named distinctly so its frame is unambiguous.
func theOriginalPanickingHandler(*echo.Context) error { panic(recoverProbeSecret) }

// TestSanitizePanicValueRefusesAWrappedAbortSentinel pins the bypass gate's
// WIDTH, not its correctness. The abort branch re-panics the value unsanitized,
// so anything that satisfies it escapes the type-only rule entirely. errors.Is
// matches a WRAPPED sentinel, which lets `panic(fmt.Errorf("%s: %w", secret,
// http.ErrAbortHandler))` carry a payload straight through to Echo — which
// adopts an error verbatim — and on to the span status and the action log.
// net/http only honors the exact sentinel, so identity is both the safe and the
// faithful comparison here: breadth in a bypass gate is a defect, not leniency.
func TestSanitizePanicValueRefusesAWrappedAbortSentinel(t *testing.T) {
	wrapped := fmt.Errorf("carrier %s: %w", recoverProbeSecret, http.ErrAbortHandler)

	mw := sanitizePanicValue()
	h := mw(func(*echo.Context) error { panic(wrapped) })

	var recovered any
	func() {
		defer func() { recovered = recover() }()
		_ = h(nil)
	}()

	require.NotNil(t, recovered)
	// SECURITY: panic value - synthetic constant, and rendering it IS the assertion
	// that proves absence: a type check alone would pass for a *panicTypeError whose
	// own field carried the payload, so this half is load-bearing and stays.
	// NotContains may render it: the constant is declared in this file.
	rendered := fmt.Sprintf("%v", recovered)
	assert.NotContains(t, rendered, recoverProbeSecret,
		"a wrapped abort sentinel must NOT take the bypass — it carries a payload")
	var typed *panicTypeError
	require.ErrorAs(t, recovered.(error), &typed,
		"only the exact sentinel bypasses sanitizing")
}

// forwardedHostConfig is a test config whose subdomain resolver trusts X-Forwarded-Host.
func forwardedHostConfig(resolverType string, trustedProxies ...string) *config.Config {
	cfg := newTestConfig("", "", "")
	cfg.Server.TrustedProxies = trustedProxies
	cfg.Multitenant = config.MultitenantConfig{
		Enabled: true,
		Resolver: config.ResolverConfig{
			Type:    resolverType,
			Domain:  testDomain,
			Proxies: true,
		},
	}
	if resolverType == config.ResolverTypeComposite {
		cfg.Multitenant.Resolver.Order = []string{config.ResolverTypeSubdomain, config.ResolverTypeHeader}
	}
	return cfg
}

// forwardedRequest carries X-Forwarded-Host and X-Forwarded-Proto from remoteAddr, with a
// Host that names no tenant.
func forwardedRequest(remoteAddr string) *http.Request {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/forwarded", http.NoBody)
	req.Host = "localhost:8080"
	req.RemoteAddr = remoteAddr
	req.Header.Set(HeaderXForwardedHost, "alpha."+testDomain)
	req.Header.Set(echo.HeaderXForwardedProto, schemeHTTPS)
	return req
}

// TestSubdomainForwardedHostTrustMatchesSchemeExtractor pins the parity ADR-140 relies on:
// the subdomain resolver believes X-Forwarded-Host exactly when the server's installed
// scheme extractor, built from the same server.trustedproxies, believes X-Forwarded-Proto.
func TestSubdomainForwardedHostTrustMatchesSchemeExtractor(t *testing.T) {
	settings := []struct {
		name           string
		trustedProxies []string
	}{
		{name: "defaults_only"},
		{name: "listed_public_range", trustedProxies: []string{"203.0.113.0/24"}},
		{name: "invalid_entry_beside_listed_range", trustedProxies: []string{"not-a-cidr", "203.0.113.0/24"}},
		{name: "entries_covering_all_ipv4", trustedProxies: []string{"0.0.0.0/1", "128.0.0.0/1"}},
		{name: "ipv4_default_route_beside_listed_range", trustedProxies: []string{"0.0.0.0/0", "203.0.113.0/24"}},
		{name: "ipv6_default_route_beside_listed_range", trustedProxies: []string{"::/0", "203.0.113.0/24"}},
	}
	peers := []struct{ name, addr string }{
		{"public_unlisted", "198.51.100.7:443"},
		{"public_ipv6", "[2001:db8::1]:443"},
		{"public_in_listed_range", "203.0.113.9:443"},
		{"rfc1918_10", "10.1.2.3:443"},
		{"rfc1918_172", "172.16.0.9:443"},
		{"rfc1918_192", "192.168.1.5:443"},
		{"loopback", "127.0.0.1:443"},
		{"link_local", "169.254.10.20:443"},
		{"ipv6_zone_link_local", "[fe80::1%eth0]:443"},
		{"ipv4_mapped_public", "[::ffff:203.0.113.9]:443"},
		{"ipv4_mapped_private", "[::ffff:10.0.0.1]:443"},
		{"unix_empty", ""},
		{"unix_abstract", "@"},
		{"unix_path", "/run/app.sock"},
	}

	believedOutcomes := map[bool]int{}
	for _, setting := range settings {
		srv := newIPExtractorServer(setting.trustedProxies...)
		resolver, err := buildTenantResolver(forwardedHostConfig(config.ResolverTypeSubdomain, setting.trustedProxies...))
		require.NoError(t, err)
		for _, peer := range peers {
			t.Run(setting.name+"_"+peer.name, func(t *testing.T) {
				schemeBelieved := extractScheme(srv, peer.addr) == schemeHTTPS
				tenantID, err := resolver.ResolveTenant(context.Background(), forwardedRequest(peer.addr))
				hostBelieved := err == nil && tenantID == "alpha"

				assert.Equal(t, schemeBelieved, hostBelieved, "X-Forwarded-Host trust must match X-Forwarded-Proto trust")
				if !hostBelieved {
					require.ErrorIs(t, err, multitenant.ErrUntrustedForwardedHost)
				}
				believedOutcomes[hostBelieved]++
			})
		}
	}
	assert.Positive(t, believedOutcomes[true], "the table must contain trusted peers")
	assert.Positive(t, believedOutcomes[false], "the table must contain untrusted peers")
}

// TestSetupMiddlewaresLogsEachInvalidTrustedProxyOnce pins that building the resolver's
// ranges re-vets server.trustedproxies silently: each rejection is logged once per server.
func TestSetupMiddlewaresLogsEachInvalidTrustedProxyOnce(t *testing.T) {
	tests := []struct {
		name           string
		trustedProxies []string
		message        string
	}{
		{name: "invalid_entry", trustedProxies: []string{"not-a-cidr", "203.0.113.0/24"}, message: "Ignoring invalid server.trustedproxies entry"},
		{name: "set_covering_all_ipv4", trustedProxies: []string{"0.0.0.0/1", "128.0.0.0/1"}, message: "Ignoring server.trustedproxies entirely"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			log := &testLogger{}
			New(forwardedHostConfig(config.ResolverTypeSubdomain, tt.trustedProxies...), log)

			count := 0
			for _, entry := range log.logEntries() {
				if entry.level == "error" && strings.HasPrefix(entry.msg, tt.message) {
					count++
				}
			}
			assert.Equal(t, 1, count, "one startup ERROR per rejection, not one per consumer")
		})
	}
}

// TestCompositeTenantResolutionStopsOnUntrustedForwardedHost drives the server's own
// middleware chain: with order [subdomain, header], an untrusted public peer that sends
// X-Forwarded-Host gets 400 even with a valid X-Tenant-ID, while the same request from a
// private peer resolves the forwarded host and one without the header reaches the header resolver.
func TestCompositeTenantResolutionStopsOnUntrustedForwardedHost(t *testing.T) {
	tests := []struct {
		name           string
		remoteAddr     string
		trustedProxies []string
		forwardedHost  bool
		wantStatus     int
		wantTenant     string
	}{
		{name: "untrusted_peer_with_forwarded_host_is_rejected", remoteAddr: "198.51.100.7:443", forwardedHost: true, wantStatus: http.StatusBadRequest},
		{name: "trusted_peer_resolves_forwarded_host", remoteAddr: "10.0.0.1:443", forwardedHost: true, wantStatus: http.StatusOK, wantTenant: "alpha"},
		{name: "listed_public_peer_resolves_forwarded_host", remoteAddr: "203.0.113.9:443", trustedProxies: []string{"203.0.113.0/24"}, forwardedHost: true, wantStatus: http.StatusOK, wantTenant: "alpha"},
		{name: "untrusted_peer_without_forwarded_host_reaches_header", remoteAddr: "198.51.100.7:443", wantStatus: http.StatusOK, wantTenant: "bravo"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := forwardedRequest(tt.remoteAddr)
			if !tt.forwardedHost {
				req.Header.Del(HeaderXForwardedHost)
			}
			req.Header.Set(HeaderXTenantID, "bravo")
			log := &testLogger{}
			rec := serveSeatTenant(t, forwardedHostConfig(config.ResolverTypeComposite, tt.trustedProxies...), log, req)

			require.Equal(t, tt.wantStatus, rec.Code)
			if tt.wantTenant != "" {
				assert.Equal(t, tt.wantTenant, rec.Body.String())
				return
			}
			var warns []string
			for _, entry := range log.logEntries() {
				if entry.level == "warn" && strings.Contains(entry.msg, "[server.tenant]") {
					warns = append(warns, entry.msg)
				}
			}
			require.Len(t, warns, 1)
			assert.Contains(t, warns[0], `reason="X-Forwarded-Host from a peer outside server.trustedproxies"`)
			assert.NotContains(t, warns[0], "alpha."+testDomain, "the X-Forwarded-Host value is never logged")
			assert.NotContains(t, warns[0], multitenant.ErrUntrustedForwardedHost.Error(), "the resolver error message is never logged")
		})
	}
}

// serveSeatTenant serves req through the tenant seat New installs from cfg and returns the
// recorder; the route echoes the resolved tenant.
func serveSeatTenant(t *testing.T, cfg *config.Config, log *testLogger, req *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	srv := New(cfg, log)
	srv.echo.GET("/forwarded", func(c *echo.Context) error {
		tenantID, _ := multitenant.GetTenant(c.Request().Context())
		return c.String(http.StatusOK, tenantID)
	})
	rec := httptest.NewRecorder()
	srv.echo.ServeHTTP(rec, req)
	return rec
}

// TestSubdomainSeatFoldsHostCase pins the case fold through the seat: a host or a configured
// domain differing only in ASCII case resolves the lowercase tenant, and a non-ASCII byte
// still fails the grammar.
func TestSubdomainSeatFoldsHostCase(t *testing.T) {
	tests := []struct {
		name       string
		domain     string
		host       string
		forwarded  string
		wantTenant string // empty: the seat answers 400
	}{
		{name: "mixed_case_host_resolves", domain: testDomain, host: "Acme." + testDomain, wantTenant: "acme"},
		{name: "upper_case_host_resolves", domain: testDomain, host: "ACME.EXAMPLE.COM", wantTenant: "acme"},
		{name: "mixed_case_configured_domain_resolves", domain: "Example.COM", host: "acme." + testDomain, wantTenant: "acme"},
		{name: "kelvin_sign_forwarded_host_refused", domain: testDomain, forwarded: "\u212Ailo." + testDomain},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := forwardedHostConfig(config.ResolverTypeSubdomain)
			cfg.Multitenant.Resolver.Domain = tt.domain
			req := forwardedRequest("10.0.0.1:443")
			req.Header.Del(HeaderXForwardedHost)
			if tt.forwarded != "" {
				req.Header.Set(HeaderXForwardedHost, tt.forwarded)
			} else {
				req.Host = tt.host
			}

			rec := serveSeatTenant(t, cfg, &testLogger{}, req)

			if tt.wantTenant == "" {
				assert.Equal(t, http.StatusBadRequest, rec.Code)
				return
			}
			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, tt.wantTenant, rec.Body.String())
		})
	}
}

// TestCompositeSubdomainFirstResolvesFoldedHost pins the precedence the fold restores: with
// subdomain ahead of the header, a mixed-case host resolves its own tenant instead of falling
// through, and an apex host still falls through to the header.
func TestCompositeSubdomainFirstResolvesFoldedHost(t *testing.T) {
	tests := []struct {
		name       string
		host       string
		wantTenant string
	}{
		{name: "mixed_case_host_beats_header", host: "Acme." + testDomain, wantTenant: "acme"},
		{name: "apex_host_falls_through_to_header", host: "Example.COM", wantTenant: "beta"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := forwardedRequest("10.0.0.1:443")
			req.Header.Del(HeaderXForwardedHost)
			req.Host = tt.host
			req.Header.Set(HeaderXTenantID, "beta")

			rec := serveSeatTenant(t, forwardedHostConfig(config.ResolverTypeComposite), &testLogger{}, req)

			require.Equal(t, http.StatusOK, rec.Code)
			assert.Equal(t, tt.wantTenant, rec.Body.String())
		})
	}
}

// TestOnlyTenantSeatReadsOwnership pins that on a tenant-owned family's route, which the
// tenant seat skips, every other reader in the chain New builds behaves as on any route. It
// fails only if a reader other than the seat starts skipping a family. Every case runs in a
// synctest bubble, so the limiters' clock stands still and their buckets never refill.
func TestOnlyTenantSeatReadsOwnership(t *testing.T) {
	exporter := installTestTracerProvider(t)
	familyOrders := observedFamilyPrefix + "/orders"
	tests := []struct {
		name   string
		denyIP bool
		check  func(t *testing.T, srv *Server, log *guardLogger)
	}{
		{
			name: "access_log_records_family_route",
			check: func(t *testing.T, srv *Server, log *guardLogger) {
				requireObservedStatus(t, srv, observedRequest(http.MethodGet, familyOrders, "", nil), http.StatusOK)
				assert.Equal(t, 1, log.countEntries("", familyOrders), "the access log records the family request once")
			},
		},
		{
			name: "otel_records_span",
			check: func(t *testing.T, srv *Server, _ *guardLogger) {
				requireObservedStatus(t, srv, observedRequest(http.MethodGet, familyOrders, "", nil), http.StatusOK)
				spans := exporter.GetSpans()
				require.Len(t, spans, 1)
				assert.Equal(t, "GET "+familyOrders, spans[0].Name)
			},
		},
		{
			name: "rate_limiter_keys_client_address",
			check: func(t *testing.T, srv *Server, _ *guardLogger) {
				first := requireObservedStatus(t, srv, observedRequest(http.MethodGet, familyOrders, "", nil), http.StatusOK)
				second := requireObservedStatus(t, srv, observedRequest(http.MethodGet, familyOrders, "", nil), http.StatusOK)
				other := observedRequest(http.MethodGet, familyOrders, "", nil)
				other.RemoteAddr = "198.51.100.7:1234"
				third := requireObservedStatus(t, srv, other, http.StatusOK)

				assert.Equal(t, strconv.Itoa(observedOpenLimit*BurstMultiplier), first.Header().Get(middleware.HeaderXRateLimitLimit),
					"the address limiter, inner to the pre-guard, wrote the headers")
				assert.Equal(t, remainingTokens(t, first)-1, remainingTokens(t, second), "one address shares one bucket")
				assert.Equal(t, remainingTokens(t, first), remainingTokens(t, third), "another address has its own bucket")
			},
		},
		{
			name:   "ip_preguard_applies",
			denyIP: true,
			check: func(t *testing.T, srv *Server, log *guardLogger) {
				req := observedRequest(http.MethodGet, familyOrders, "", nil)
				requireObservedStatus(t, srv, req, http.StatusOK)
				requireObservedStatus(t, srv, req, http.StatusOK)
				requireObservedStatus(t, srv, req, http.StatusTooManyRequests)
				assert.Equal(t, 1, log.warnCount(warnIPPreGuard), "the pre-guard refused the family request")
			},
		},
		{
			name: "forwarded_client_cert_identity_runs",
			check: func(t *testing.T, srv *Server, _ *guardLogger) {
				req := observedRequest(http.MethodGet, observedFamilyPrefix+"/identity", "", map[string][]string{
					headerClientCertSubject: {"CN=partner"},
				})
				rec := requireObservedStatus(t, srv, req, http.StatusOK)
				assert.Equal(t, "CN=partner", rec.Body.String(), "the family handler sees the forwarded identity")
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				exporter.Reset()
				log := &guardLogger{}
				tc.check(t, newObservedServer(t, log, tc.denyIP, true), log)
			})
		})
	}
}

// requireObservedStatus serves req through srv's engine and requires want.
func requireObservedStatus(t *testing.T, srv *Server, req *http.Request, want int) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.echo.ServeHTTP(rec, req)
	require.Equal(t, want, rec.Code, rec.Body.String())
	return rec
}

// remainingTokens parses rec's X-RateLimit-Remaining.
func remainingTokens(t *testing.T, rec *httptest.ResponseRecorder) int {
	t.Helper()
	n, err := strconv.Atoi(rec.Header().Get(middleware.HeaderXRateLimitRemaining))
	require.NoError(t, err)
	return n
}

// spanStatusCase is one handler outcome whose server span #2218 pins: desc is the status
// description, errType the error.type attribute (echo-otel's own value for the original error).
type spanStatusCase struct {
	name    string
	path    string
	err     error
	panics  bool
	desc    string
	errType string
}

func spanStatusCases() []spanStatusCase {
	return []spanStatusCase{
		{
			name: "plain_error", path: "/span/plain", err: errors.New(obtest.LeakCanary),
			desc: "*errors.errorString", errType: "*errors.errorString",
		},
		{
			name: "wrapped_error", path: "/span/wrapped", err: fmt.Errorf("load %s: %w", obtest.LeakCanary, errors.New(obtest.LeakCanary)),
			desc: "*fmt.wrapError", errType: "*errors.errorString",
		},
		{
			name: "raw_iapierror_500", path: "/span/iapierror", err: NewInternalServerError(obtest.LeakCanary),
			desc: "*server.InternalServerError", errType: "*server.InternalServerError",
		},
		// An IAPIError carries no StatusCode(), so echo-otel resolves a raw one to 500 whatever
		// its own status: the span is an error, and must not carry the message either.
		{
			name: "raw_iapierror_404", path: "/span/notfound", err: NewNotFoundError(obtest.LeakCanary),
			desc: "*server.NotFoundError", errType: "*server.NotFoundError",
		},
		{
			name: "http_error_5xx", path: "/span/httperror", err: echo.NewHTTPError(http.StatusBadGateway, obtest.LeakCanary),
			desc: "*echo.HTTPError", errType: "502",
		},
		{
			name: "handler_panic", path: "/span/panic", panics: true,
			desc: "panic: panic (type: string)", errType: "panic",
		},
	}
}

// newSpanStatusServer builds a server through New with observability on, every spanStatusCases
// route registered as a raw module route, and an in-memory span exporter installed first: the
// instrumentation captures the global tracer provider when New registers it.
func newSpanStatusServer(t *testing.T, debug, observability bool, log logger.Logger) (*Server, *tracetest.InMemoryExporter) {
	t.Helper()
	exporter := installTestTracerProvider(t)
	cfg, err := config.LoadFromMap(map[string]any{
		"observability.enabled": observability,
		"app.name":              testServiceName,
		"app.debug":             debug,
	})
	require.NoError(t, err)
	srv := New(cfg, log)
	require.NoError(t, srv.setupErr)
	for _, tc := range spanStatusCases() {
		r := srv.ModuleGroup()
		if tc.panics {
			r.Add(http.MethodGet, tc.path, func(HandlerContext) error { panic(obtest.LeakCanary) })
			continue
		}
		r.Add(http.MethodGet, tc.path, func(HandlerContext) error { return tc.err })
	}
	return srv, exporter
}

// TestServerSpanStatusNeverCarriesHandlerErrorText pins #2218: echo-otel writes err.Error()
// into the server span's status description on a 5xx, so a handler error's text left the
// platform with the trace exporter. The description is now the error's Go type (ADR-083), the
// status stays codes.Error, error.type keeps naming the original error, and a panic keeps its
// shape. Debug posture does not change the span.
func TestServerSpanStatusNeverCarriesHandlerErrorText(t *testing.T) {
	for _, debug := range []bool{false, true} {
		t.Run("debug_"+strconv.FormatBool(debug), func(t *testing.T) {
			for _, tc := range spanStatusCases() {
				t.Run(tc.name, func(t *testing.T) {
					srv, exporter := newSpanStatusServer(t, debug, true, &testLogger{})
					rec := httptest.NewRecorder()
					req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, tc.path, http.NoBody)
					srv.echo.ServeHTTP(rec, req)

					spans := exporter.GetSpans()
					require.Len(t, spans, 1)
					span := spans[0]
					obtest.AssertSpanError(t, &span, tc.desc)
					obtest.AssertSpanAttribute(t, &span, string(semconv.ErrorTypeKey), tc.errType)
					obtest.AssertNoSpanMarkers(t, &span, obtest.LeakCanary)
				})
			}
		})
	}
}

// TestServerSpanSanitizingLeavesTheErrorSinksUnchanged pins the other half of #2218: what the
// instrumentation records changes, what the error handler, the logs and the client see does
// not. Each outcome is served with observability off (no instrumentation, the reference) and
// on, and the wire status, the response's error object and every log line's error fields
// must agree.
func TestServerSpanSanitizingLeavesTheErrorSinksUnchanged(t *testing.T) {
	for _, debug := range []bool{false, true} {
		t.Run("debug_"+strconv.FormatBool(debug), func(t *testing.T) {
			for _, tc := range spanStatusCases() {
				t.Run(tc.name, func(t *testing.T) {
					off := serveErrorSinks(t, debug, false, tc.path)
					on := serveErrorSinks(t, debug, true, tc.path)
					assert.Equal(t, off, on)
				})
			}
		})
	}
}

// errorSinks is what a request's error reaches outside the span: the wire status, the
// response's error object, and each log line's message, level and error fields.
type errorSinks struct {
	status int
	body   any
	lines  []string
}

func serveErrorSinks(t *testing.T, debug, observability bool, path string) errorSinks {
	t.Helper()
	log := &testLogger{}
	srv, _ := newSpanStatusServer(t, debug, observability, log)
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, http.NoBody)
	srv.echo.ServeHTTP(rec, req)

	var body struct {
		Error map[string]any `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	if details, ok := body.Error["details"].(map[string]any); ok {
		delete(details, "stackTrace") // the debug body's call stack names the test's own line
		if text, ok := details["error"].(string); ok {
			details["error"] = withoutPanicStack(text)
		}
	}
	sinks := errorSinks{status: rec.Code, body: body.Error}
	for _, entry := range log.logEntries() {
		msg := entry.msg
		if _, access := entry.values[otelHTTPStatusCode]; access {
			msg = "access" // the access line's message carries the latency
		}
		sinks.lines = append(sinks.lines, fmt.Sprintf("%s|%s|error=%q|error_type=%q",
			entry.level, msg, withoutPanicStack(entry.values["error"]), entry.values["error_type"]))
	}
	require.NotEmpty(t, sinks.lines)
	return sinks
}

// withoutPanicStack drops a recovered panic's stack from an error text: its frames name the
// middleware chain, which the instrumentation is part of.
func withoutPanicStack(text string) string {
	head, _, _ := strings.Cut(text, " goroutine ")
	return head
}
