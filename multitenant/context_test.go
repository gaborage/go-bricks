package multitenant

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetTenant(t *testing.T) {
	ctx := context.Background()

	// Set tenant ID in context
	newCtx := SetTenant(ctx, "test-tenant")

	// Verify context is different
	assert.NotEqual(t, ctx, newCtx)

	// Verify we can retrieve the tenant ID
	tenantID, ok := GetTenant(newCtx)
	assert.True(t, ok)
	assert.Equal(t, "test-tenant", tenantID)
}

func TestGetTenant(t *testing.T) {
	ctx := context.Background()

	t.Run("no_tenant_in_context", func(t *testing.T) {
		tenantID, ok := GetTenant(ctx)
		assert.False(t, ok)
		assert.Empty(t, tenantID)
	})

	t.Run("tenant_in_context", func(t *testing.T) {
		ctxWithTenant := SetTenant(ctx, "my-tenant")
		tenantID, ok := GetTenant(ctxWithTenant)
		assert.True(t, ok)
		assert.Equal(t, "my-tenant", tenantID)
	})

	t.Run("empty_tenant_id", func(t *testing.T) {
		ctxWithTenant := SetTenant(ctx, "")
		tenantID, ok := GetTenant(ctxWithTenant)
		assert.False(t, ok)
		assert.Empty(t, tenantID)
	})

	t.Run("overwrite_tenant", func(t *testing.T) {
		ctxWithTenant1 := SetTenant(ctx, "tenant1")
		ctxWithTenant2 := SetTenant(ctxWithTenant1, "tenant2")

		// Should return the most recent tenant ID
		tenantID, ok := GetTenant(ctxWithTenant2)
		assert.True(t, ok)
		assert.Equal(t, "tenant2", tenantID)

		// Original context should still have tenant1
		tenantID1, ok1 := GetTenant(ctxWithTenant1)
		assert.True(t, ok1)
		assert.Equal(t, "tenant1", tenantID1)
	})
}

func TestTenantID(t *testing.T) {
	t.Run("tenant_id_present", func(t *testing.T) {
		id, err := TenantID(SetTenant(context.Background(), "acme"))

		require.NoError(t, err)
		assert.Equal(t, "acme", id)
	})

	t.Run("tenant_id_absent", func(t *testing.T) {
		id, err := TenantID(context.Background())

		require.ErrorIs(t, err, ErrNoTenant)
		assert.Empty(t, id)
	})

	t.Run("tenant_id_nil_ctx", func(t *testing.T) {
		var nilCtx context.Context
		id, err := TenantID(nilCtx)

		require.ErrorIs(t, err, ErrNoTenant)
		assert.Empty(t, id)
	})
}

func TestWithoutTenant(t *testing.T) {
	type otherKey struct{}
	base := context.WithValue(context.Background(), otherKey{}, "kept")

	t.Run("hides_an_inherited_tenant_and_keeps_other_values", func(t *testing.T) {
		cleared := WithoutTenant(SetTenant(base, "acme"))

		tenantID, ok := GetTenant(cleared)
		assert.False(t, ok)
		assert.Empty(t, tenantID)
		_, err := TenantID(cleared)
		require.ErrorIs(t, err, ErrNoTenant)
		assert.Equal(t, "kept", cleared.Value(otherKey{}))
	})

	t.Run("a_tenant_set_afterwards_is_read_back", func(t *testing.T) {
		tenantID, ok := GetTenant(SetTenant(WithoutTenant(SetTenant(base, "acme")), "globex"))

		assert.True(t, ok)
		assert.Equal(t, "globex", tenantID)
	})

	t.Run("a_context_with_no_tenant_is_returned_as_is", func(t *testing.T) {
		assert.Equal(t, base, WithoutTenant(base))
	})
}
