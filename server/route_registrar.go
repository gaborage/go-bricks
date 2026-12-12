package server

import (
	"github.com/labstack/echo/v5"

	"github.com/gaborage/go-bricks/config"
	"github.com/gaborage/go-bricks/internal/pathutil"
)

type routeGroup struct {
	group     *echo.Group
	prefix    string
	cfg       *config.Config // populates HandlerContext.Config in the go-bricks↔echo adapters
	admission *routeAdmission
	// family is non-nil on a tenant-owned family's registrar and on every Group below it.
	family *tenantFamily
	// familyNode holds this family registrar's own middleware; nil outside a family.
	familyNode *familyNode
	// carriesMiddleware is set once the echo group has middleware, its own or its parent's, and
	// admission has recorded the group (markMiddleware).
	carriesMiddleware bool
	// sys is non-nil on a sys-listener registrar and on every Group below it (sysRegistrar).
	sys *sysScope
}

// sysScope marks a registrar whose group is on the sys listener's engine. Its prefix stays the
// application-listener prefix, so admission keys, the tenant-family record and framework roots
// read exactly what RootGroup or ModuleGroup would give them; base is the part of that prefix
// the sys listener drops: "" under SysRootGroup, the base path under SysModuleGroup.
type sysScope struct {
	base string
}

// sysPath returns the sys-listener path of full, an application-listener path under s.base.
func (s *sysScope) sysPath(full string) string {
	if p := full[len(s.base):]; p != "" {
		return p
	}
	return "/"
}

func newRouteGroup(group *echo.Group, prefix string, cfg *config.Config) *routeGroup {
	return &routeGroup{
		group:  group,
		prefix: pathutil.NormalizePrefix(prefix),
		cfg:    cfg,
	}
}

// newAdmittingRouteGroup is newRouteGroup plus the Server's route admission: Server's group
// factories use it so every routeGroup they hand out (including nested Group() children)
// admits through the same per-Server routeAdmission.
func newAdmittingRouteGroup(group *echo.Group, prefix string, cfg *config.Config, admission *routeAdmission) *routeGroup {
	rg := newRouteGroup(group, prefix, cfg)
	rg.admission = admission
	return rg
}

// addEcho registers a pre-built echo.HandlerFunc directly, so the framework's
// typed-handler hot path pays no per-request adapter cost (ADR-026). See
// routeAdmission.admit.
func (rg *routeGroup) addEcho(method, path string, h echo.HandlerFunc, descriptor *RouteDescriptor) {
	relative := rg.relativePath(path)
	rg.admitRoute(method, relative, rg.fullPathFromRelative(relative), descriptor, h, nil)
}

// Add registers an echo-free Handler with optional flat middleware. The go-bricks→echo
// adapters are built once here at registration time; the route handle (echo.RouteInfo)
// is intentionally discarded.
//
// It also records a RouteDescriptor in DefaultRouteRegistry so raw routes are discoverable
// alongside typed ones (issue #634). Typed handlers on the framework's routeGroup register
// through routeGroup.addEcho, which never traverses Add, so no route is described twice.
// Only the fields derivable at this seam are populated (method, full path, handler ID/name,
// the handler's package); type- and JOSE-related fields stay zero-valued because raw handlers carry
// no request/response models. See routeAdmission.admit.
func (rg *routeGroup) Add(method, path string, handler Handler, middleware ...MiddlewareFunc) {
	relative := rg.relativePath(path)
	fullPath := rg.fullPathFromRelative(relative)
	reg := RouteRegistrant{HandlerName: extractHandlerName(handler), Package: handlerPackage(handler)}
	rg.admitRoute(method, relative, fullPath, modellessDescriptor(method, fullPath, reg), adaptHandler(handler, rg.cfg, rg.admission.logger()), middleware)
}

// admitRoute stamps TenantOwned and Listener (after RegisterHandler's RouteOptions, so no option
// forges or clears either; before admit, which registers a copy) and admits the route.
//
// On a sys registrar it rewrites the descriptor to the sys listener's route (Path, Listener,
// HandlerID), while full stays the admission key. On any other registrar the route is served on
// the application listener, so Listener is empty whatever an option wrote.
func (rg *routeGroup) admitRoute(method, relative, full string, d *RouteDescriptor, h echo.HandlerFunc, mw []MiddlewareFunc) {
	d.TenantOwned = rg.family != nil
	d.Listener = ""
	route := admittedRoute{Method: method, Path: full, Descriptor: d}
	if rg.sys != nil {
		route.SysPath = rg.sys.sysPath(full)
		describeOnListener(d, ListenerSys, method, route.SysPath)
	}
	rg.admission.admit(route, func() { rg.addAdmitted(method, relative, full, h, mw) })
}

// addAdmitted adds an admitted route to rg's echo group at relative, the spelling on it of full.
// Inside a tenant-owned family, a template holding a wildcard also gets the family's catch-all at
// its echo node (tenantFamily.addWildcardCatchAll). On a sys registrar rg.group is on the sys
// engine, and the application engine gets reservedRoute at full in its any-method slot: echo
// answers every method no route registers at that node from it, so every such method, OPTIONS
// and HEAD included, gets the engine's 404 with no Allow header, never a 405 whose Allow header
// would name the sys route's method. A route registered there for a specific method still wins,
// and another sys route at the same node rewrites the slot with the same handler.
//
// That 404 need not match what an unknown sibling path answers. The reservation is added on the
// application engine directly, so it is matched ahead of a covering application group's
// catch-all and runs none of that group's middleware, while an unmatched sibling path answers
// whatever that middleware says; and a tenant seat may refuse the sibling first (a resolver that
// reads the path answers 400 for a tenant it cannot resolve). The framework's sys routes sit under
// /_sys, which no application group with middleware covers unless a module mounts one.
func (rg *routeGroup) addAdmitted(method, relative, full string, h echo.HandlerFunc, mw []MiddlewareFunc) {
	if rg.sys != nil {
		rg.admission.engine.Add(echo.RouteAny, full, reservedRoute)
	}
	rg.group.Add(method, relative, h, rg.routeMiddleware(mw)...)
	if rg.family != nil {
		rg.family.addWildcardCatchAll(rg.group, relative, full)
	}
}

// routeMiddleware returns a route's echo middleware: mw adapted, and inside a tenant-owned
// family behind the family's steps (outermost), then each family registrar's own middleware
// from the family root down to rg, all read now, at registration, and before the family's
// leaf guard (innermost).
func (rg *routeGroup) routeMiddleware(mw []MiddlewareFunc) []echo.MiddlewareFunc {
	if rg.family == nil {
		return rg.adaptAll(mw)
	}
	chain := rg.familyNode.appendChain([]echo.MiddlewareFunc{rg.family.steps})
	chain = append(chain, rg.adaptAll(mw)...)
	return append(chain, rg.family.guard)
}

// probeListenerDescriptor describes a probe served on the probe listener, at its unprefixed
// path. The application listener's reservation of <base><path> is the admission key and
// carries no descriptor. The HandlerID carries the "probes:" prefix (probes:GET:/ready), so
// it stays unique across listeners and never equals an admission key.
func probeListenerDescriptor(method, path string, reg RouteRegistrant) *RouteDescriptor {
	d := modellessDescriptor(method, path, reg)
	describeOnListener(d, ListenerProbes, method, path)
	return d
}

// describeOnListener points d at the route listener serves at path.
func describeOnListener(d *RouteDescriptor, listener, method, path string) {
	d.Path = path
	d.Listener = listener
	d.HandlerID = formatListenerHandlerID(listener, method, path)
}

func modellessDescriptor(method, path string, reg RouteRegistrant) *RouteDescriptor {
	return &RouteDescriptor{
		Method:      method,
		Path:        path,
		HandlerID:   formatHandlerID(method, path),
		HandlerName: reg.HandlerName,
		Package:     reg.Package,
	}
}

// Group and Use run under admission's lock (ADR-179): echo registers catch-all routes for group
// middleware, and after Start both panic, even with no middleware.
func (rg *routeGroup) Group(prefix string, middleware ...MiddlewareFunc) RouteRegistrar {
	pkg := getCallerPackage(2)
	normalized := pathutil.NormalizePrefix(prefix)
	child := &routeGroup{prefix: rg.combinePrefix(normalized), cfg: rg.cfg, admission: rg.admission, family: rg.family, sys: rg.sys}
	rg.admission.locked(func() {
		call := "Group " + child.FullPath("")
		// Marked first, so a trespass after Start panics with its conflict.
		if rg.family == nil && (rg.carriesMiddleware || len(middleware) > 0) {
			child.markMiddlewareLocked(pkg, call)
		}
		rg.admission.refuseAfterStartLocked(call)
		if rg.family != nil {
			// Echo's Group with middleware auto-registers a catch-all pair carrying only that
			// middleware, replacing the family's; the child node keeps it for its routes instead.
			child.group = rg.group.Group(normalized)
			child.familyNode = &familyNode{parent: rg.familyNode, mw: rg.adaptAll(middleware)}
			return
		}
		child.group = rg.group.Group(normalized, rg.adaptAll(middleware)...)
	})
	return child
}

func (rg *routeGroup) Use(middleware ...MiddlewareFunc) {
	pkg := getCallerPackage(2)
	rg.admission.locked(func() {
		call := "Use " + rg.FullPath("")
		if rg.family == nil && len(middleware) > 0 {
			rg.markMiddlewareLocked(pkg, call)
		}
		rg.admission.refuseAfterStartLocked(call)
		if rg.family != nil {
			// Echo's Group.Use auto-registers a catch-all pair (see Group): the middleware reaches
			// only routes registered after this call, through this registrar or a Group below it.
			rg.familyNode.mw = append(rg.familyNode.mw, rg.adaptAll(middleware)...)
			return
		}
		rg.group.Use(rg.adaptAll(middleware)...)
	})
}

// markMiddlewareLocked records rg's group with admission the first time it carries middleware;
// pkg called Group or Use, named by call. After Start it panics before marking rg, so a refused
// call leaves no mark. The admission lock is held.
//
// A sys registrar's group is recorded the same way, at its application-listener prefix, though
// its middleware runs on the sys engine only: its routes still reserve paths on the application
// engine, and the record keeps the same registrations legal whichever listener serves them.
func (rg *routeGroup) markMiddlewareLocked(pkg, call string) {
	if rg.carriesMiddleware {
		return
	}
	rg.admission.admitGroupLocked(rg.prefix, pkg)
	rg.admission.refuseAfterStartLocked(call)
	rg.carriesMiddleware = true
}

// adaptAll converts a slice of flat MiddlewareFunc to echo middleware using the group's config.
func (rg *routeGroup) adaptAll(mw []MiddlewareFunc) []echo.MiddlewareFunc {
	if len(mw) == 0 {
		return nil
	}
	out := make([]echo.MiddlewareFunc, len(mw))
	for i, m := range mw {
		out[i] = adaptMiddleware(m, rg.cfg)
	}
	return out
}

// FullPath returns the path a route registered at path is served at; on a sys registrar, its
// path on the sys listener.
func (rg *routeGroup) FullPath(path string) string {
	full := rg.fullPathFromRelative(rg.relativePath(path))
	if rg.sys != nil {
		return rg.sys.sysPath(full)
	}
	return full
}

// fullPathFromRelative joins the group prefix with an already-resolved relative path. Add uses it
// to avoid recomputing relativePath (which FullPath would otherwise do a second time per route).
func (rg *routeGroup) fullPathFromRelative(relative string) string {
	if relative == "" {
		if rg.prefix == "" {
			return "/"
		}
		return rg.prefix
	}

	if rg.prefix == "" {
		return relative
	}

	return rg.prefix + relative
}

func (rg *routeGroup) relativePath(path string) string {
	normalized := pathutil.EnsureLeadingSlash(path)

	if normalized == "/" {
		return ""
	}

	if trimmed, ok := pathutil.StripPathPrefix(normalized, rg.prefix); ok {
		if trimmed == "" {
			return ""
		}
		return trimmed
	}

	return normalized
}

func (rg *routeGroup) combinePrefix(suffix string) string {
	if suffix == "" {
		return rg.prefix
	}

	if rg.prefix == "" {
		return suffix
	}

	return rg.prefix + suffix
}
