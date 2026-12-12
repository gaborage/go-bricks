package app

import (
	"context"
	"net"
	"os"

	"github.com/gaborage/go-bricks/cache"
	"github.com/gaborage/go-bricks/database"
	"github.com/gaborage/go-bricks/messaging"
	"github.com/gaborage/go-bricks/server"
)

// SignalHandler interface allows for injectable signal handling for testing
type SignalHandler interface {
	Notify(c chan<- os.Signal, sig ...os.Signal)
}

// ServerRunner abstracts the HTTP server to allow injecting test-friendly implementations
type ServerRunner interface {
	Start() error
	Shutdown(ctx context.Context) error
	RootGroup() server.RouteRegistrar
	ModuleGroup() server.RouteRegistrar
	RegisterReadyHandler(handler server.Handler)
}

// TenantStore combines the interfaces required by the database, messaging, and cache managers.
//
// A lookup wraps multitenant.ErrUnknownTenant only when the store knows the tenant does
// not exist, as the built-in store does for a key absent from multitenant.tenants; the
// request is then refused as a client fault (400). Any other error, such as an outage or
// a timeout, stays unwrapped and is never a 400, so a store that cannot tell never fails
// open: a raw handler or middleware returning it answers 500, or 503 when it wraps
// context.DeadlineExceeded, and a typed handler returning it through
// server.NewUnknownTenantError answers 500.
//
// A store may also implement multitenant.TenantChecker (HasTenant(tenantID string) bool),
// as the built-in store does; the App then asks it which tenants exist. HasTenant answers
// from memory: no I/O, it never blocks and never panics, it answers false for "", it holds
// the complete set before app.New, and it keeps the last good set on a failed refresh. Under
// multitenant.enabled with a resolver that reads the request path, a custom
// Options.ResourceSource must implement it or app.New fails (ADR-171).
type TenantStore interface {
	database.DBConfigProvider
	messaging.BrokerURLProvider
	cache.ConfigProvider

	// IsDynamic returns true if this store loads tenant configurations dynamically
	// from external sources (e.g., AWS Secrets Manager, Vault). Returns false for
	// stores that use static YAML configuration. It must agree with source.type —
	// true exactly when source.type is dynamic — or the build fails (ADR-125).
	//
	// A static store (false) is asked for the control-plane key "" once per kind at
	// build, a config lookup under that kind's app.startup budget: not_configured
	// reads the kind absent, any other error fails startup, and a kind that resolves
	// on "" is then pre-initialized, or reported unavailable (ADR-127). A dynamic
	// store (true) is never asked: its "" is knowable only at runtime, so nothing is
	// pre-initialized and nothing is unavailable. A per-tenant outbox or inbox
	// rejects dynamic under multitenant.enabled, so such a store reports false and
	// must answer "" with a configuration or not_configured.
	IsDynamic() bool
}

// probeRunner is the optional seam through which App reaches the internal probe listener
// (ADR-120); ServerRunner stays unchanged. Implementations keep *server.Server's contract:
// ProbeErrors is non-nil, carries at most one serve error (never http.ErrServerClosed) and
// closes exactly once, since serve holds its error channel open until it closes.
type probeRunner interface {
	ProbeErrors() <-chan error
	ProbeBoundAddr() net.Addr
}

// sysRunner is the optional seam through which App reaches the internal sys listener, on the
// probe listener's pattern (ADR-120). Implementations keep *server.Server's contract: SysErrors
// is non-nil, carries at most one serve error (never http.ErrServerClosed) and closes exactly
// once, since serve holds its error channel open until it closes. SysRootGroup and
// SysModuleGroup return nil when the listener is disabled, and otherwise a fresh registrar on
// every call, so a caller obtains each once per registration.
type sysRunner interface {
	SysErrors() <-chan error
	SysRootGroup() server.RouteRegistrar
	SysModuleGroup() server.RouteRegistrar
}

// declarationSetter is an internal interface for setting messaging declarations
type declarationSetter interface {
	SetDeclarations(*messaging.Declarations)
}

// holdLedgerProvider is implemented by a module that offers a hold ledger — the
// inbox, when its hold is enabled. The streams lane parks through it.
type holdLedgerProvider interface {
	HoldLedger() HoldLedger
}

// holdReplayerSetter is implemented by the module that drains the hold. The
// replayer is the streams manager, which does not exist at registration time, so
// the module receives a source rather than a value.
type holdReplayerSetter interface {
	SetHoldReplayer(func() HoldReplayer)
}

// sharedResolverSetter is an internal interface implemented by ledger modules
// (outbox, inbox) that can run against the shared ("" key) control-plane
// resources when configured with tenancy=shared. The resolvers are injected at
// registration so they are available regardless of when Init runs; modules use
// them only when their tenancy config says so.
type sharedResolverSetter interface {
	SetSharedResolvers(
		db func(context.Context) (database.Interface, error),
		msg func(context.Context) (messaging.AMQPClient, error),
	)
}
