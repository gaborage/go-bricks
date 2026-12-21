package multitenant

import (
	"context"
	"errors"
)

// ErrNoTenant reports a context that carries no tenant. It is the error form of
// GetTenant's ok result, so every lane answers "no tenant" the same way.
var ErrNoTenant = errors.New("multitenant: no tenant in context")

// ctxKey ensures tenant context keys do not collide with external packages.
type ctxKey string

const tenantKey ctxKey = "tenant_id"

// SetTenant stores the tenant identifier in the provided context.
func SetTenant(ctx context.Context, tenantID string) context.Context {
	if tenantID == "" {
		return ctx
	}
	return context.WithValue(ctx, tenantKey, tenantID)
}

// WithoutTenant returns a context that carries no tenant, whatever its parent
// carried, and keeps every other value. SetTenant cannot do this: it ignores an
// empty identifier. Work that belongs to no tenant uses it to shed one inherited
// from the context it was started from.
func WithoutTenant(ctx context.Context) context.Context {
	if _, ok := GetTenant(ctx); !ok {
		return ctx
	}
	return context.WithValue(ctx, tenantKey, "")
}

// GetTenant extracts the tenant identifier from the context.
func GetTenant(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	value := ctx.Value(tenantKey)
	tenantID, ok := value.(string)
	if !ok || tenantID == "" {
		return "", false
	}
	return tenantID, true
}

// TenantID is GetTenant in error form: the tenant identifier, or ErrNoTenant.
func TenantID(ctx context.Context) (string, error) {
	tenantID, ok := GetTenant(ctx)
	if !ok {
		return "", ErrNoTenant
	}
	return tenantID, nil
}
