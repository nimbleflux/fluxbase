package middleware

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// validateServiceKey routes a presented key by prefix: legacy sk_ keys come
// from auth.service_keys, fb_* keys from platform.service_keys. These tests
// pin the routing and the rejection paths (unknown prefix, disabled, expired,
// hash mismatch) against the real lookup queries.
func TestValidateServiceKey_Lookup(t *testing.T) {
	pool := middlewareTestPool(t)
	ctx := context.Background()

	app := fiber.New()
	app.Post("/probe", func(c fiber.Ctx) error {
		if !validateServiceKey(c, pool, c.Get("X-Service-Key")) {
			return c.SendStatus(fiber.StatusUnauthorized)
		}
		role, _ := c.Locals("user_role").(string)
		tenantID, _ := c.Locals("service_key_tenant_id").(string)
		return c.JSON(fiber.Map{"role": role, "tenant_id": tenantID})
	})

	probe := func(key string) (int, string, string) {
		req := httptest.NewRequest("POST", "/probe", nil)
		req.Header.Set("X-Service-Key", key)
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 5 * time.Second, FailOnTimeout: true})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != fiber.StatusOK {
			return resp.StatusCode, "", ""
		}
		var out struct {
			Role     string `json:"role"`
			TenantID string `json:"tenant_id"`
		}
		payload, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(payload, &out))
		return resp.StatusCode, out.Role, out.TenantID
	}

	// authKey inserts a legacy sk_ key into auth.service_keys and returns the
	// secret to present. enabled/expiresAt control the rejection paths.
	authKey := func(name, secret string, enabled bool, expiresAt *time.Time, hashOverride string) string {
		hash := hashOverride
		if hash == "" {
			h, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.MinCost)
			require.NoError(t, err)
			hash = string(h)
		}
		prefix := secret[:16]
		_, err := pool.Exec(ctx, `
			INSERT INTO auth.service_keys (name, key_hash, key_prefix, scopes, enabled, expires_at)
			VALUES ($1, $2, $3, ARRAY['*']::text[], $4, $5)`,
			name, hash, prefix, enabled, expiresAt)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM auth.service_keys WHERE key_prefix = $1`, prefix) })
		return secret
	}

	// platformKey inserts an fb_* key into platform.service_keys.
	platformKey := func(name, keyType, secret string, tenantID *string, isActive bool) string {
		hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.MinCost)
		require.NoError(t, err)
		// The lookup matches on prefix + 8 body characters, mirroring
		// keys.ExtractPrefix ("fb_gsk_" / "fb_tsk_" are 7 characters).
		prefix := secret[:15]
		_, err = pool.Exec(ctx, `
			INSERT INTO platform.service_keys (key_type, tenant_id, name, key_hash, key_prefix, scopes, is_active)
			VALUES ($1, $2, $3, $4, $5, ARRAY['*']::text[], $6)`,
			keyType, tenantID, name, string(hash), prefix, isActive)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM platform.service_keys WHERE key_prefix = $1`, prefix) })
		return secret
	}

	t.Run("a legacy sk_ key authenticates as service_role", func(t *testing.T) {
		secret := authKey("lookup-legacy", "sk_lookup-legacy-001", true, nil, "")
		status, role, tenant := probe(secret)
		require.Equal(t, fiber.StatusOK, status)
		assert.Equal(t, "service_role", role)
		assert.Empty(t, tenant)
	})

	t.Run("an unknown prefix is refused", func(t *testing.T) {
		status, _, _ := probe("zz_unknown-prefix-001")
		assert.Equal(t, fiber.StatusUnauthorized, status)
	})

	t.Run("a too-short key is refused", func(t *testing.T) {
		status, _, _ := probe("sk_short")
		assert.Equal(t, fiber.StatusUnauthorized, status)
	})

	t.Run("a disabled legacy key is refused", func(t *testing.T) {
		secret := authKey("lookup-disabled", "sk_lookup-disabled-0", false, nil, "")
		status, _, _ := probe(secret)
		assert.Equal(t, fiber.StatusUnauthorized, status)
	})

	t.Run("an expired legacy key is refused", func(t *testing.T) {
		past := time.Now().Add(-time.Hour)
		secret := authKey("lookup-expired", "sk_lookup-expired-001", true, &past, "")
		status, _, _ := probe(secret)
		assert.Equal(t, fiber.StatusUnauthorized, status)
	})

	t.Run("a hash mismatch is refused", func(t *testing.T) {
		// The row stores a hash of a different secret than the one presented.
		wrongHash, err := bcrypt.GenerateFromPassword([]byte("sk_not-the-presented-key"), bcrypt.MinCost)
		require.NoError(t, err)
		secret := authKey("lookup-mismatch", "sk_lookup-mismatch-0", true, nil, string(wrongHash))
		status, _, _ := probe(secret)
		assert.Equal(t, fiber.StatusUnauthorized, status)
	})

	t.Run("a platform global key authenticates as service_role", func(t *testing.T) {
		secret := platformKey("lookup-platform-global", "global_service", "fb_gsk_lookup-globa-001", nil, true)
		status, role, tenant := probe(secret)
		require.Equal(t, fiber.StatusOK, status)
		assert.Equal(t, "service_role", role)
		assert.Empty(t, tenant)
	})

	t.Run("a platform tenant key carries its tenant", func(t *testing.T) {
		// fluxbase_test has no seeded tenants; the FK needs a real row.
		tenantID := "44444444-5555-4666-8777-888888888888"
		_, err := pool.Exec(ctx, `
			INSERT INTO platform.tenants (id, slug, name, status)
			VALUES ($1::uuid, 'svc-key-lookup-tenant', 'svc-key-lookup-tenant', 'active')
			ON CONFLICT (id) DO NOTHING`, tenantID)
		require.NoError(t, err)
		t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM platform.tenants WHERE id = $1::uuid`, tenantID) })
		secret := platformKey("lookup-platform-tenant", "tenant_service",
			"fb_tsk_lookup-tena-001", &tenantID, true)
		status, role, tenant := probe(secret)
		require.Equal(t, fiber.StatusOK, status)
		assert.Equal(t, "tenant_service", role)
		assert.Equal(t, tenantID, tenant)
	})

	t.Run("a disabled platform key is refused", func(t *testing.T) {
		secret := platformKey("lookup-platform-disabled", "global_service",
			"fb_gsk_lookup-disa-001", nil, false)
		status, _, _ := probe(secret)
		assert.Equal(t, fiber.StatusUnauthorized, status)
	})
}
