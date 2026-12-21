package middleware

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/database"
)

// tenantContext is what the middleware derived for one request.
type tenantContext struct {
	id, source, slug string
	isDefault        bool
}

// TestTenantMiddleware_HeaderSlugResolvesToTenantID: X-FB-Tenant accepts a
// tenant id or a slug (the CLI sends the configured slug). The slug used to be
// stored as the tenant id, so the RLS session setting and membership checks -
// which compare against the id - silently matched nothing.
func TestTenantMiddleware_HeaderSlugResolvesToTenantID(t *testing.T) {
	pool := middlewareTestPool(t)
	ctx := context.Background()

	slug := fmt.Sprintf("header-%x", time.Now().UnixNano())
	var tenantID string
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO platform.tenants (name, slug) VALUES ($1, $2) RETURNING id::text`,
		"Header resolution test", slug).Scan(&tenantID))
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM platform.tenants WHERE id = $1::uuid`, tenantID) })

	var got tenantContext
	// Locals are absent whenever resolution stopped early.
	local := func(c fiber.Ctx, name string) string { v, _ := c.Locals(name).(string); return v }
	app := fiber.New()
	app.Use(TenantMiddleware(TenantConfig{DB: database.NewConnectionWithPool(pool)}))
	app.Get("/probe", func(c fiber.Ctx) error {
		got = tenantContext{
			id:        local(c, "tenant_id"),
			source:    local(c, "tenant_source"),
			slug:      local(c, "tenant_slug"),
			isDefault: IsDefaultTenantFromContext(c),
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	probe := func(header string) tenantContext {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/probe", nil)
		if header != "" {
			req.Header.Set("X-FB-Tenant", header)
		}
		resp, err := app.Test(req)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, fiber.StatusNoContent, resp.StatusCode)
		return got
	}

	for _, header := range []string{slug, tenantID} {
		got := probe(header)
		assert.Equal(t, tenantID, got.id, "header %q must resolve to the tenant id", header)
		assert.Equal(t, "header", got.source, "header %q", header)
		assert.Equal(t, slug, got.slug, "header %q", header)
		assert.False(t, got.isDefault, "header %q", header)
	}

	// A header naming no tenant is not adopted: resolution falls back to the
	// JWT/default path (the default tenant itself depends on the database).
	got = probe(slug + "-missing")
	assert.NotEqual(t, "header", got.source)
	assert.NotEqual(t, slug+"-missing", got.id)
}
