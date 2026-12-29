package messaging

import (
	"context"

	"github.com/gaborage/go-bricks/multitenant"
)

// lifetimeContext returns the context for consumers, which outlive the call
// that started them: that call's tenant, and nothing else of it. The result is
// never canceled; the caller adds the cancellation it owns.
//
// SECURITY: consumers run for as long as their registry does, and in a
// per-tenant deployment the call that starts them is whichever HTTP request
// first resolved messaging for the tenant. Anything else kept from
// that request (its principal, its request id, its span, any value of its own)
// would reach every later delivery as if it were the delivery's own. A context
// cannot shed values it does not know the keys of, so the root is a new one and
// the tenant is the one thing copied onto it (ADR-198).
func lifetimeContext(ctx context.Context) context.Context {
	root := context.Background() // NOSONAR S8239: deliberate, see the comment above
	if tenant, ok := multitenant.GetTenant(ctx); ok {
		root = multitenant.SetTenant(root, tenant)
	}
	return root
}
