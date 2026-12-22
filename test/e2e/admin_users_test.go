package e2e

import (
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/test"
)

// TestAdminUsers_GetUserByID tests that GET /api/v1/admin/users/:id answers
// with the one requested user, and only to a caller allowed to see them.
//
// The lookup runs with the service role, so the scope the handler derives from
// the request is what keeps a tenant-scoped caller inside their tenant. A
// scoped caller here is an instance admin inspecting one tenant via an
// explicit X-FB-Tenant override, the same scope rule the list endpoint has
// always applied. (These routes take JWTs only — UnifiedAuthMiddleware — which
// is also how the SDK's admin.getUserById reaches them: a service key there is
// a pre-signed service_role JWT.)
func TestAdminUsers_GetUserByID(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test")
	}
	tc := test.NewTestContext(t)
	defer tc.Close()

	tenantA := "a7a70000-0000-4000-8000-00000000000a"
	tenantB := "b7b70000-0000-4000-8000-00000000000b"
	for _, tenant := range []struct{ id, slug string }{{tenantA, "get-user-tenant-a"}, {tenantB, "get-user-tenant-b"}} {
		tc.ExecuteSQLAsSuperuser(`INSERT INTO platform.tenants (id, slug, name, status) VALUES ($1::uuid, $2, $2, 'active') ON CONFLICT (id) DO NOTHING`, tenant.id, tenant.slug)
	}

	userA, _ := tc.CreateTestUserDirect(test.E2ETestEmail(), "testpassword123")
	userB, _ := tc.CreateTestUserDirect(test.E2ETestEmail(), "testpassword123")
	for _, membership := range []struct{ tenant, user string }{{tenantA, userA}, {tenantB, userB}} {
		tc.ExecuteSQLAsSuperuser(`INSERT INTO platform.tenant_memberships (tenant_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'tenant_member')`, membership.tenant, membership.user)
	}

	instanceAdminID, instanceAdminToken := tc.CreateDashboardAdminUser("get-user-instance-admin@example.com", "testpassword123")

	defer func() {
		tc.ExecuteSQLAsSuperuser(`DELETE FROM platform.tenant_admin_assignments WHERE user_id = $1::uuid`, instanceAdminID)
		tc.ExecuteSQLAsSuperuser(`DELETE FROM platform.users WHERE id = $1::uuid`, instanceAdminID)
		tc.ExecuteSQLAsSuperuser(`DELETE FROM platform.tenant_memberships WHERE user_id IN ($1::uuid, $2::uuid)`, userA, userB)
		tc.ExecuteSQLAsSuperuser(`DELETE FROM auth.sessions WHERE user_id IN ($1::uuid, $2::uuid)`, userA, userB)
		tc.ExecuteSQLAsSuperuser(`DELETE FROM auth.users WHERE id IN ($1::uuid, $2::uuid)`, userA, userB)
		tc.ExecuteSQLAsSuperuser(`DELETE FROM platform.tenants WHERE id IN ($1::uuid, $2::uuid)`, tenantA, tenantB)
	}()

	getUser := func(bearerToken, tenantHeader, userID string) (*test.APIResponse, map[string]any) {
		req := tc.NewRequest("GET", "/api/v1/admin/users/"+userID).WithHeader("Authorization", "Bearer "+bearerToken)
		if tenantHeader != "" {
			req = req.WithHeader("X-FB-Tenant", tenantHeader)
		}
		resp := req.Send()
		var body map[string]any
		resp.JSON(&body)
		return resp, body
	}

	t.Run("an instance admin gets one object, not a list", func(t *testing.T) {
		resp, body := getUser(instanceAdminToken, "", userA)

		resp.AssertStatus(fiber.StatusOK)
		assert.Equal(t, userA, body["id"], "body: %s", string(resp.Body()))
		assert.Contains(t, body, "email")
		assert.NotContains(t, body, "users", "the whole list used to come back from this route")
	})

	t.Run("with a tenant override the admin sees only that tenant's users", func(t *testing.T) {
		resp, body := getUser(instanceAdminToken, tenantA, userA)
		resp.AssertStatus(fiber.StatusOK)
		assert.Equal(t, userA, body["id"], "body: %s", string(resp.Body()))

		resp, body = getUser(instanceAdminToken, tenantA, userB)
		resp.AssertStatus(fiber.StatusNotFound)
		assert.NotContains(t, body, "email", "body: %s", string(resp.Body()))
	})

	t.Run("a malformed id is refused", func(t *testing.T) {
		resp, _ := getUser(instanceAdminToken, "", "not-a-uuid")

		resp.AssertStatus(fiber.StatusBadRequest)
	})

	require.NotEqual(t, userA, userB)
}
