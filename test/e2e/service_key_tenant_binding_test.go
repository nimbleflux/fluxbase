//go:build integration

package e2e

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/keys"
	"github.com/nimbleflux/fluxbase/test"
)

// Tenant-scoped service keys must be refused on any other tenant, no matter
// which route group the request targets. Global keys (tenant_id NULL) are
// instance-wide credentials by design and may select tenants via X-FB-Tenant.
var (
	bindingTenantA = "11111111-1111-1111-1111-111111111001"
	bindingTenantB = "11111111-1111-1111-1111-111111111002"
)

func setupServiceKeyBindingTest(t *testing.T) *test.TestContext {
	tc := test.NewTestContext(t)

	for slug, id := range map[string]string{"binding-a": bindingTenantA, "binding-b": bindingTenantB} {
		tc.ExecuteSQLAsSuperuser(`
			INSERT INTO platform.tenants (id, slug, name, status)
			VALUES ($1, $2, 'Binding Test Tenant', 'active')
			ON CONFLICT (id) DO NOTHING
		`, id, slug)
	}
	t.Cleanup(func() {
		tc.ExecuteSQLAsSuperuser(`DELETE FROM platform.tenants WHERE id IN ($1, $2)`, bindingTenantA, bindingTenantB)
	})
	tc.ExecuteSQLAsSuperuser(`DELETE FROM platform.service_keys WHERE name LIKE 'binding-test-%'`)
	tc.ExecuteSQLAsSuperuser(`DELETE FROM auth.service_keys WHERE name LIKE 'binding-test-%'`)

	return tc
}

func insertBindingPlatformKey(t *testing.T, tc *test.TestContext, tenantID *string, keyType string) string {
	t.Helper()

	fullKey, keyHash, keyPrefix, err := keys.GenerateKey(keyType)
	require.NoError(t, err)

	if tenantID != nil {
		tc.ExecuteSQLAsSuperuser(`
			INSERT INTO platform.service_keys (name, key_type, tenant_id, key_hash, key_prefix, scopes, is_active)
			VALUES ('binding-test-platform', $1, $2, $3, $4, ARRAY['*']::text[], true)
		`, keyType, *tenantID, keyHash, keyPrefix)
	} else {
		tc.ExecuteSQLAsSuperuser(`
			INSERT INTO platform.service_keys (name, key_type, key_hash, key_prefix, scopes, is_active)
			VALUES ('binding-test-platform', $1, $2, $3, ARRAY['*']::text[], true)
		`, keyType, keyHash, keyPrefix)
	}
	return fullKey
}

func insertBindingLegacyKey(t *testing.T, tc *test.TestContext, tenantID *string) string {
	t.Helper()

	fullKey := "sk_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	keyHash, err := keys.HashKey(fullKey)
	require.NoError(t, err)

	if tenantID != nil {
		tc.ExecuteSQLAsSuperuser(`
			INSERT INTO auth.service_keys (name, key_hash, key_prefix, tenant_id, key_type, scopes, enabled)
			VALUES ('binding-test-legacy', $1, $2, $3, 'service', ARRAY['*']::text[], true)
		`, keyHash, fullKey[:16], *tenantID)
	} else {
		tc.ExecuteSQLAsSuperuser(`
			INSERT INTO auth.service_keys (name, key_hash, key_prefix, key_type, scopes, enabled)
			VALUES ('binding-test-legacy', $1, $2, 'service', ARRAY['*']::text[], true)
		`, keyHash, fullKey[:16])
	}
	return fullKey
}

func bindingStatusFor(t *testing.T, tc *test.TestContext, key, tenantID string) int {
	t.Helper()
	resp := tc.NewRequest("GET", "/api/v1/secrets").
		WithHeader("X-Service-Key", key).
		WithHeader("X-FB-Tenant", tenantID).
		Send()
	defer func() { _ = resp.Response.Body.Close() }()
	return resp.Status()
}

func TestServiceKeyTenantBinding_TenantScopedKeyRejectedOnForeignTenant(t *testing.T) {
	tc := setupServiceKeyBindingTest(t)

	platformKey := insertBindingPlatformKey(t, tc, strPtr(bindingTenantA), keys.KeyTypeTenantService)
	legacyKey := insertBindingLegacyKey(t, tc, &bindingTenantA)

	for _, key := range []string{platformKey, legacyKey} {
		require.Equal(t, 403, bindingStatusFor(t, tc, key, bindingTenantB),
			"tenant-scoped key must be refused on a foreign tenant (%s...)", key[:8])

		status := bindingStatusFor(t, tc, key, bindingTenantA)
		require.NotEqual(t, 403, status,
			"tenant-scoped key must work on its own tenant (%s...), got %d", key[:8], status)
	}
}

func TestServiceKeyTenantBinding_GlobalKeySelectsTenants(t *testing.T) {
	tc := setupServiceKeyBindingTest(t)

	globalKey := insertBindingPlatformKey(t, tc, nil, keys.KeyTypeGlobalService)
	legacyGlobalKey := insertBindingLegacyKey(t, tc, nil)

	for _, key := range []string{globalKey, legacyGlobalKey} {
		for _, tenantID := range []string{bindingTenantA, bindingTenantB} {
			status := bindingStatusFor(t, tc, key, tenantID)
			require.NotEqual(t, 403, status,
				"global key is an instance-wide credential and must not be tenant-refused (%s... on %s), got %d",
				key[:8], tenantID, status)
		}
	}
}

func strPtr(s string) *string { return &s }
