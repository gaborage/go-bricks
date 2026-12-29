package server

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/labstack/echo/v5"

	"github.com/gaborage/go-bricks/internal/pathutil"
	"github.com/gaborage/go-bricks/internal/upgrade"
	"github.com/gaborage/go-bricks/logger"
	"github.com/gaborage/go-bricks/multitenant"
)

// ErrDuplicateRoute is what every *DuplicateRouteError matches, whatever the Reason of its
// conflicts. Match it with errors.Is.
var ErrDuplicateRoute = errors.New("duplicate route registration")

// ErrRegistrationAfterStart is what every registration panics with once Start has claimed the
// Server, served or not (ADR-179): a route, Group, Use or installing RegisterGlobalMiddleware.
// Match the recovered value with errors.Is.
var ErrRegistrationAfterStart = errors.New("server: registration after Start")

// RouteConflictReason says why a route registration was refused.
type RouteConflictReason string

// Reasons carried by RouteConflict.Reason: ADR-155's two, a third for tenant-owned route families,
// and a fourth for the framework route roots (ADR-168).
const (
	// RouteConflictReasonDuplicate is a second registration of a route node; the first keeps it.
	RouteConflictReasonDuplicate RouteConflictReason = "duplicate"
	// RouteConflictReasonReservedMethod is a registration with one of echo's sentinel methods,
	// "echo_route_not_found" or "echo_route_any", which only the engine itself may register.
	RouteConflictReasonReservedMethod RouteConflictReason = "reserved engine method"
	// RouteConflictReasonTenantOwned is a route, or a group carrying middleware, at or below a
	// tenant-owned route family's prefix that did not come through the family.
	RouteConflictReasonTenantOwned RouteConflictReason = "inside a tenant-owned route family"
	// RouteConflictReasonFrameworkRoot is a route, a group carrying middleware, or a tenant-owned
	// family's prefix, at or below a framework route root (the scheduler's <base>/_sys, or debug.pathprefix with debug.enabled)
	// registered from outside the framework, under a tenant resolver that may read the path. The
	// roots are reserved for framework routes (ADR-168).
	RouteConflictReasonFrameworkRoot RouteConflictReason = "under a framework route root"
)

// serverPackagePath attributes framework-registered routes (health/ready probes)
// in conflict reports.
const serverPackagePath = "github.com/gaborage/go-bricks/server"

// RouteRegistrant identifies who registered a route, for conflict reporting.
// ModuleName is intentionally absent: no registration path populates it
// (attribution in route logging uses registration-order spans instead).
type RouteRegistrant struct {
	HandlerName string
	Package     string
}

// RouteConflict reports one refused registration. What each field means depends on Reason.
type RouteConflict struct {
	// Method is the refused route's HTTP method. Under RouteConflictReasonTenantOwned and
	// RouteConflictReasonFrameworkRoot it is empty when the refused registration is a group
	// carrying middleware.
	Method string
	// Path is the refused registration's literal full path: the duplicate's under
	// RouteConflictReasonDuplicate, the refused route's under RouteConflictReasonReservedMethod, and
	// the route's or the group's full prefix under RouteConflictReasonTenantOwned and
	// RouteConflictReasonFrameworkRoot.
	Path string
	// FirstPath under RouteConflictReasonDuplicate is the first registration's literal path; it
	// differs from Path when the two templates name a path parameter or wildcard differently
	// (/users/:id, /users/:uid), which echo's router treats as one route. Under
	// RouteConflictReasonTenantOwned it is the family's prefix, and under
	// RouteConflictReasonFrameworkRoot the root's. Empty under RouteConflictReasonReservedMethod.
	FirstPath string
	// First is the registration that keeps the route under RouteConflictReasonDuplicate. Empty under
	// the other reasons.
	First RouteRegistrant
	// Duplicate is the refused registrant under every reason. For a group under
	// RouteConflictReasonTenantOwned or RouteConflictReasonFrameworkRoot only Package is set: the
	// package that called Group, Use or, under RouteConflictReasonFrameworkRoot, TenantOwnedGroup.
	Duplicate RouteRegistrant
	// Reason says why the registration was refused.
	Reason RouteConflictReason
}

// DuplicateRouteError reports every refused route registration at once.
// Server.Start and app startup both fail with it, and a refused registration after Start
// panics with an error wrapping it and ErrRegistrationAfterStart; errors.As recovers the conflicts,
// errors.Is(err, ErrDuplicateRoute) holds, and Unwrap returns the head (matching
// ErrDuplicateRoute) followed by one child per conflict.
type DuplicateRouteError struct {
	Conflicts []RouteConflict
}

// Error renders a head with the conflict count, then one line per conflict.
func (e *DuplicateRouteError) Error() string {
	var b strings.Builder
	b.WriteString(e.head().Error())
	for i := range e.Conflicts {
		b.WriteByte('\n')
		b.WriteString(e.Conflicts[i].line())
	}
	return b.String()
}

// Unwrap returns the head, which wraps ErrDuplicateRoute, then one error per conflict line.
func (e *DuplicateRouteError) Unwrap() []error {
	errs := make([]error, 0, 1+len(e.Conflicts))
	errs = append(errs, e.head())
	for i := range e.Conflicts {
		errs = append(errs, errors.New(e.Conflicts[i].line()))
	}
	return errs
}

func (e *DuplicateRouteError) head() error {
	label := ErrDuplicateRoute.Error()
	for i := range e.Conflicts {
		if e.Conflicts[i].Reason != RouteConflictReasonDuplicate {
			label = "route registration refused"
			break
		}
	}
	return conflictsHeadError{label: label, n: len(e.Conflicts)}
}

// conflictsHeadError heads a DuplicateRouteError; it matches ErrDuplicateRoute whatever its label.
type conflictsHeadError struct {
	label string
	n     int
}

func (h conflictsHeadError) Error() string {
	return fmt.Sprintf("%s (%d conflict(s))", h.label, h.n)
}

func (conflictsHeadError) Unwrap() error { return ErrDuplicateRoute }

func (r RouteRegistrant) label() string {
	return r.HandlerName + " (" + r.Package + ")"
}

// line renders one conflict as it appears in DuplicateRouteError's text.
func (c *RouteConflict) line() string {
	if c.Reason == RouteConflictReasonTenantOwned || c.Reason == RouteConflictReasonFrameworkRoot {
		refused := " — " + string(c.Reason) + " at " + c.FirstPath + ", refused: "
		if c.Method == "" {
			return "group " + c.Path + refused + "middleware (" + c.Duplicate.Package + ")"
		}
		return c.Method + " " + c.Path + refused + c.Duplicate.label()
	}
	prefix := c.Method + " " + c.Path + " — "
	if c.Reason != RouteConflictReasonDuplicate {
		return prefix + string(c.Reason) + ", refused: " + c.Duplicate.label()
	}
	s := prefix + "first: " + c.First.label()
	if c.FirstPath != "" && c.FirstPath != c.Path {
		s += " at " + c.FirstPath
	}
	return s + ", duplicate: " + c.Duplicate.label()
}

// duplicateRouteError returns nil for no conflicts, otherwise a *DuplicateRouteError.
func duplicateRouteError(conflicts []RouteConflict) error {
	if len(conflicts) == 0 {
		return nil
	}
	return &DuplicateRouteError{Conflicts: conflicts}
}

// admittedRoute is one registration offered to routeAdmission. Path is the full template on the
// application listener, the spelling the conflict key is built from; it can differ from
// Descriptor.Path (a probe- or sys-listener route). SysPath is the route's path on the sys
// listener, set only by a sys registrar; a RouteOption cannot write it.
type admittedRoute struct {
	Method     string
	Path       string
	SysPath    string
	Descriptor *RouteDescriptor
}

// routeAdmission is the one admission step every go-bricks route door on a Server goes
// through; see admit. One instance per Server; a nil admission admits everything (bare
// newRouteGroup construction in tests). It also holds the Server's tenant-owned family
// record: the engine families are built on, the logger their refusals go to, the probe paths
// they may not cover, and each family's full prefix (claimFamily).
type routeAdmission struct {
	// mu makes every registration atomic with Start's seal (ADR-179): a route's claim,
	// description and engine add, a Group or Use, a family's mount and RegisterGlobalMiddleware
	// all run under it, so Start's checks see each whole or it panics. Lock order: mu, then
	// DefaultRouteRegistry's lock, a family's catch-all lock and the echo engine; no consumer
	// code runs under it.
	mu             sync.Mutex
	seen           map[string]seenRoute // key: each of nodeKeys(route)
	conflicts      []RouteConflict
	engine         *echo.Echo                // the application engine; written once by New, before any registrar exists
	log            logger.Logger             // the Server's logger; written once by New, before any registrar exists
	probePaths     []string                  // full health and ready paths on the application listener; written once by New
	seated         bool                      // whether New installed the tenant seat; written once by New
	checker        multitenant.TenantChecker // Options.TenantChecker, which families verify their tenant with; written once by New
	frameworkRoots []string                  // prefixes reserved for framework routes (frameworkRoots); written once by New
	started        bool                      // set by seal, when Start reads the conflicts
	globalMW       int                       // global middleware RegisterGlobalMiddleware installed
	families       []string                  // each tenant-owned family's full prefix, in build order
	owned          atomic.Pointer[[]string]  // families, republished copy-on-write for owns
	hub            upgrade.Drainer           // holds AddUpgrade's connections, nil without such a route; Shutdown drains it

	// registered is every admitted route (family routes and probes included) and every
	// middleware-bearing group not built through a family, covered or not, in registration
	// order, each as its tenant-owned conflict without FirstPath. Kept only until seal: after
	// Start no family is built, so nothing scans it.
	registered []RouteConflict
}

// seenRoute is the first registration of a route node, with its literal path.
type seenRoute struct {
	reg  RouteRegistrant
	path string
}

// tenantOwnedConflict is the RouteConflictReasonTenantOwned conflict for a route (or, with an
// empty method, a group), its FirstPath left for the family that refuses it.
func tenantOwnedConflict(method, path string, reg RouteRegistrant) RouteConflict {
	return RouteConflict{Method: method, Path: path, Duplicate: reg, Reason: RouteConflictReasonTenantOwned}
}

// logger is the Server's logger, nil on a nil admission (a test registrar built without one).
func (a *routeAdmission) logger() logger.Logger {
	if a == nil {
		return nil
	}
	return a.log
}

func newRouteAdmission() *routeAdmission {
	return &routeAdmission{seen: make(map[string]seenRoute)}
}

// admit refuses a reserved engine method, then a route at or below a tenant-owned family's prefix
// that did not come through the family, then a duplicate of a claimed echo route node (the first
// registration keeps it), recording each refusal as a conflict; an admitted route is recorded in
// registration order for a later family's trespass scan, described in DefaultRouteRegistry, then
// added through add.
func (a *routeAdmission) admit(r admittedRoute, add func()) {
	if a != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		if !a.claimLocked(r) {
			return
		}
	}
	DefaultRouteRegistry.Register(r.Descriptor)
	add()
}

// claimLocked reports whether r is admitted, recording a conflict when it is not; after Start
// it panics instead. a.mu is held.
func (a *routeAdmission) claimLocked(r admittedRoute) bool {
	reg := RouteRegistrant{HandlerName: r.Descriptor.HandlerName, Package: r.Descriptor.Package}
	if r.Method == echo.RouteNotFound || r.Method == echo.RouteAny {
		a.refuseLocked(&RouteConflict{Method: r.Method, Path: r.Path, Duplicate: reg, Reason: RouteConflictReasonReservedMethod})
		return false
	}
	c := tenantOwnedConflict(r.Method, r.Path, reg)
	if a.refuseFrameworkRootLocked(&c) {
		return false
	}
	if !r.Descriptor.TenantOwned && a.refuseTrespassLocked(&c) {
		return false
	}
	keys := nodeKeys(r)
	if a.refuseDuplicateLocked(r, reg, keys) {
		return false
	}
	a.refuseAfterStartLocked("route " + r.Method + " " + r.Path)
	for _, key := range keys {
		a.seen[key] = seenRoute{reg: reg, path: r.Path}
	}
	a.registered = append(a.registered, c)
	return true
}

// nodeKeys returns the echo route nodes r claims: its node on the application engine and, for a
// sys-listener route, its node on the sys engine too. SysRootGroup and SysModuleGroup routes at
// one sys path hold distinct application paths under a base path, yet echo would let the second
// overwrite the first on the sys engine.
func nodeKeys(r admittedRoute) []string {
	key := routeNodeKey(r.Method, r.Path)
	if r.SysPath == "" {
		return []string{key}
	}
	return []string{key, ListenerSys + " " + routeNodeKey(r.Method, r.SysPath)}
}

// refuseDuplicateLocked records r as a duplicate of the first registration holding any of keys,
// reporting whether one did. a.mu is held.
func (a *routeAdmission) refuseDuplicateLocked(r admittedRoute, reg RouteRegistrant, keys []string) bool {
	for _, key := range keys {
		if first, dup := a.seen[key]; dup {
			a.refuseLocked(&RouteConflict{
				Method: r.Method, Path: r.Path, FirstPath: first.path, First: first.reg, Duplicate: reg,
				Reason: RouteConflictReasonDuplicate,
			})
			return true
		}
	}
	return false
}

// locked runs fn under a.mu, or bare on a nil admission.
func (a *routeAdmission) locked(fn func()) {
	if a != nil {
		a.mu.Lock()
		defer a.mu.Unlock()
	}
	fn()
}

// refuseAfterStartLocked panics naming call once Start has sealed registration. a.mu is held.
func (a *routeAdmission) refuseAfterStartLocked(call string) {
	if a != nil && a.started {
		panic(fmt.Errorf("%w: %s", ErrRegistrationAfterStart, call))
	}
}

// admitGroupLocked records a middleware-bearing group not built through a family at its full
// prefix path, whether or not a family covers it, and records a conflict when one already does.
// pkg called Group or Use. a.mu is held.
func (a *routeAdmission) admitGroupLocked(path, pkg string) {
	if a == nil {
		return
	}
	c := tenantOwnedConflict("", path, RouteRegistrant{Package: pkg})
	if a.refuseFrameworkRootLocked(&c) {
		return
	}
	if !a.started {
		a.registered = append(a.registered, c)
	}
	a.refuseTrespassLocked(&c)
}

// refuseFrameworkRootLocked records c, re-reasoned as a framework-root conflict, when its path
// is at or below a framework route root, its registrant's package is not the framework's
// (frameworkRootPackages) and it is not a probe the server reserves, reporting whether it did
// (refuseUnderLocked). a.mu is held.
func (a *routeAdmission) refuseFrameworkRootLocked(c *RouteConflict) bool {
	root, ok := coveringPrefix(c.Path, a.frameworkRoots)
	if !ok || slices.Contains(frameworkRootPackages, c.Duplicate.Package) || a.isProbe(c) {
		return false
	}
	c.Reason = RouteConflictReasonFrameworkRoot
	a.refuseUnderLocked(c, root)
	return true
}

// refuseFamilyUnderFrameworkRoot records a tenant-owned family's full prefix, built from pkg, as
// a framework-root conflict when it is at or below a framework route root, reporting whether it
// did: the family is a group carrying middleware (its steps) there. After Start it panics.
func (a *routeAdmission) refuseFamilyUnderFrameworkRoot(full, pkg string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := tenantOwnedConflict("", full, RouteRegistrant{Package: pkg})
	return a.refuseFrameworkRootLocked(&c)
}

// isProbe reports whether c is one of the server's own probe routes (registerProbeRoutes),
// which a health or ready path configured under a framework root places there: a probe method
// (probeMethods) at a probe path, registered by the server.
func (a *routeAdmission) isProbe(c *RouteConflict) bool {
	return slices.Contains(probeMethods, c.Method) && c.Duplicate.Package == serverPackagePath && slices.Contains(a.probePaths, c.Path)
}

// refuseTrespassLocked records c as a conflict under the family prefix covering c.Path,
// reporting whether a family covers it (refuseUnderLocked). a.mu is held.
func (a *routeAdmission) refuseTrespassLocked(c *RouteConflict) bool {
	family, ok := coveringPrefix(c.Path, a.families)
	if !ok {
		return false
	}
	a.refuseUnderLocked(c, family)
	return true
}

// refuseUnderLocked sets c.FirstPath to prefix, the family or framework root that covers
// c.Path, and refuses c (refuseLocked). a.mu is held.
func (a *routeAdmission) refuseUnderLocked(c *RouteConflict, prefix string) {
	c.FirstPath = prefix
	a.refuseLocked(c)
}

// refuseLocked records c as a conflict. After Start nothing reads the record, so it panics with
// c instead, matching both ErrRegistrationAfterStart and ErrDuplicateRoute. a.mu is held.
func (a *routeAdmission) refuseLocked(c *RouteConflict) {
	if a.started {
		panic(fmt.Errorf("%w: %w", ErrRegistrationAfterStart, duplicateRouteError([]RouteConflict{*c})))
	}
	a.conflicts = append(a.conflicts, *c)
}

// coveringPrefix returns the prefix in prefixes that path equals or sits under on a segment
// boundary. Tenant-owned families and framework route roots both decide ownership here: the
// trespass and framework-root refusals, and the tenant seat's skips. It allocates nothing.
func coveringPrefix(path string, prefixes []string) (string, bool) {
	for _, p := range prefixes {
		if underPrefix(path, p) {
			return p, true
		}
	}
	return "", false
}

// reportTrespassLocked records every registered route and group at or below a newly built
// family's prefix, interleaved in registration order; families never overlap and a family admits
// no route before its scan, so no family's routes are reported. a.mu is held.
func (a *routeAdmission) reportTrespassLocked(family string) {
	for i := range a.registered {
		if underPrefix(a.registered[i].Path, family) {
			c := a.registered[i]
			c.FirstPath = family
			a.conflicts = append(a.conflicts, c)
		}
	}
}

// underPrefix reports whether path is prefix or continues past it at a "/" segment boundary.
func underPrefix(path, prefix string) bool {
	_, ok := pathutil.StripPathPrefix(path, prefix)
	return ok
}

// routeNodeKey identifies the echo router node method+path lands on: parameter names are
// dropped and nothing after the wildcard counts (walkRouteTemplate), so two templates with the
// same key are one route to echo, which would overwrite the first handler.
func routeNodeKey(method, path string) string {
	var b strings.Builder
	b.WriteString(method)
	b.WriteByte(' ')
	walkRouteTemplate(newRouteTemplate(path), func(kind routePartKind, text string) {
		if kind == routePartParam {
			b.WriteByte(':')
		} else {
			b.WriteString(text)
		}
	})
	return b.String()
}

func (a *routeAdmission) snapshot() []RouteConflict {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]RouteConflict, len(a.conflicts))
	copy(out, a.conflicts)
	return out
}

// sealedState is what Start's checks read, as one consistent state.
type sealedState struct {
	conflicts []RouteConflict
	families  []string
	globalMW  int
}

// seal marks the Server started and returns the state recorded until then, under one lock, so
// no registration lands between Start's checks and the mark.
func (a *routeAdmission) seal() sealedState {
	if a == nil {
		return sealedState{}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.started = true
	a.registered = nil
	return sealedState{conflicts: slices.Clone(a.conflicts), families: slices.Clone(a.families), globalMW: a.globalMW}
}

// coveredProbePath returns the first probe path full equals or covers.
func (a *routeAdmission) coveredProbePath(full string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.probePaths {
		if underPrefix(p, full) {
			return p, true
		}
	}
	return "", false
}

// claimFamily records full as a tenant-owned family's prefix and runs mount, unless the Server
// has started or full equals, covers or sits under an existing family's prefix; then it returns
// why and false, recording nothing.
func (a *routeAdmission) claimFamily(full string, mount func()) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.started {
		return "build tenant-owned families in RegisterRoutes, before Start", false
	}
	for _, f := range a.families {
		if underPrefix(full, f) || underPrefix(f, full) {
			return "it overlaps the tenant-owned family at " + strconv.Quote(f), false
		}
	}
	a.families = append(a.families, full)
	owned := slices.Clone(a.families)
	a.owned.Store(&owned)
	a.reportTrespassLocked(full)
	mount()
	return "", true
}

// owns reports whether template, a matched route template, is a tenant-owned family's prefix
// or sits under one. The tenant seat calls it per request, so it reads the copy claimFamily
// republishes, without the lock.
func (a *routeAdmission) owns(template string) bool {
	families := a.owned.Load()
	if families == nil {
		return false
	}
	_, ok := coveringPrefix(template, *families)
	return ok
}

func (a *routeAdmission) familyPrefixes() []string {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.families)
}
