package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Handler-level regression tests: the role gates must run before the service
// dependency, so a nil service cleanly discriminates blocked requests
// (400/403) from requests the gate lets through (503: service unavailable).

func newInviteTestApp(t *testing.T, role string, isInstanceAdmin bool, tenantID string) *fiber.App {
	t.Helper()
	app := newTestApp(t)
	app.Use(func(c fiber.Ctx) error {
		c.Locals("user_id", "00000000-0000-0000-0000-000000000001")
		c.Locals("user_role", role)
		c.Locals("is_instance_admin", isInstanceAdmin)
		c.Locals("tenant_id", tenantID)
		return c.Next()
	})
	return app
}

// newJSONRequest builds a POST with a JSON body and content type (Fiber's
// binder only parses the body when Content-Type is set).
func newJSONRequest(target, body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestInviteUser_TenantAdminCannotMintPrivilegedAppRoles(t *testing.T) {
	app := newInviteTestApp(t, "tenant_admin", false, "11111111-1111-1111-1111-111111111111")
	app.Post("/users/invite", func(c fiber.Ctx) error {
		return (&UserManagementHandler{}).InviteUser(c)
	})

	// role=instance_admin in an auth.users account makes sign-in mint a
	// platform-trusted JWT — unassignable for every caller (400).
	resp, err := app.Test(newJSONRequest("/users/invite", `{"email":"a@b.example","role":"instance_admin"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)

	// role=admin elevates an app account to admin-route access — assignable
	// only by instance-level callers (403 for a tenant_admin).
	resp, err = app.Test(newJSONRequest("/users/invite", `{"email":"a@b.example","role":"admin"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)

	// role=service_role bypasses all admin-route role checks.
	resp, err = app.Test(newJSONRequest("/users/invite", `{"email":"a@b.example","role":"service_role"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)

	// ?type=platform previously defaulted the role to instance_admin.
	resp, err = app.Test(newJSONRequest("/users/invite?type=platform", `{"email":"a@b.example","role":"instance_admin"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)
}

func TestInviteUser_TenantAdminPlainAppUserAllowedThroughGate(t *testing.T) {
	app := newInviteTestApp(t, "tenant_admin", false, "11111111-1111-1111-1111-111111111111")
	app.Post("/users/invite", func(c fiber.Ctx) error {
		return (&UserManagementHandler{}).InviteUser(c)
	})

	// Gate passes; the nil service then yields 503 (not 4xx).
	resp, err := app.Test(newJSONRequest("/users/invite", `{"email":"a@b.example","role":"authenticated"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusServiceUnavailable, resp.StatusCode)

	// ?type=platform with no role now defaults to dashboard_user.
	resp, err = app.Test(newJSONRequest("/users/invite?type=platform", `{"email":"a@b.example"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusServiceUnavailable, resp.StatusCode)
}

func TestInviteUser_InstanceAdminMayMintDashboardRoles(t *testing.T) {
	app := newInviteTestApp(t, "instance_admin", true, "")
	app.Post("/users/invite", func(c fiber.Ctx) error {
		return (&UserManagementHandler{}).InviteUser(c)
	})

	resp, err := app.Test(newJSONRequest("/users/invite?type=platform", `{"email":"a@b.example","role":"instance_admin"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	// Gate passes for a legitimate instance_admin → 503 (nil service).
	assert.Equal(t, fiber.StatusServiceUnavailable, resp.StatusCode)
}

func TestCreateInvitation_TenantAdminCannotMintInstanceAdmin(t *testing.T) {
	app := newInviteTestApp(t, "tenant_admin", false, "11111111-1111-1111-1111-111111111111")
	app.Post("/invitations", func(c fiber.Ctx) error {
		return (&InvitationHandler{}).CreateInvitation(c)
	})

	// the only previous gate blocked role=tenant_admin while letting the
	// same caller mint role=instance_admin.
	resp, err := app.Test(newJSONRequest("/invitations", `{"email":"a@b.example","role":"instance_admin"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)

	resp, err = app.Test(newJSONRequest("/invitations", `{"email":"a@b.example","role":"tenant_admin"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)
}

func TestCreateInvitation_TenantAdminDashboardUserAllowedThroughGate(t *testing.T) {
	app := newInviteTestApp(t, "tenant_admin", false, "11111111-1111-1111-1111-111111111111")
	app.Post("/invitations", func(c fiber.Ctx) error {
		return (&InvitationHandler{}).CreateInvitation(c)
	})

	resp, err := app.Test(newJSONRequest("/invitations", `{"email":"a@b.example","role":"dashboard_user"}`))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	assert.Equal(t, fiber.StatusServiceUnavailable, resp.StatusCode)
}

func TestCreateInvitation_InstanceAdminAnyDashboardRoleThroughGate(t *testing.T) {
	app := newInviteTestApp(t, "instance_admin", true, "")
	app.Post("/invitations", func(c fiber.Ctx) error {
		return (&InvitationHandler{}).CreateInvitation(c)
	})

	for _, role := range []string{"instance_admin", "tenant_admin", "dashboard_user"} {
		resp, err := app.Test(newJSONRequest("/invitations", `{"email":"a@b.example","role":"`+role+`"}`))
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		assert.Equal(t, fiber.StatusServiceUnavailable, resp.StatusCode, "role %s should pass the gate", role)
	}
}
