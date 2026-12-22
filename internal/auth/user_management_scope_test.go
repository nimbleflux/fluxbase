package auth

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// UserManagementService lookups run with the service role, so the tenant
// predicate is what keeps a tenant-scoped caller inside their tenant.
func TestUserManagementService_GetEnrichedUserByIDForTenant(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	if sharedTestDB == nil {
		t.Skip("no shared test database")
	}
	ctx := context.Background()

	tenantA, tenantB := uuid.New(), uuid.New()
	userA, userB := uuid.New(), uuid.New()

	svc := NewUserManagementService(NewUserRepository(sharedTestDB), NewSessionRepository(sharedTestDB), NewPasswordHasher(), nil, "")
	cleanup := func() {
		_, _ = sharedTestDB.Exec(ctx, `DELETE FROM platform.tenant_memberships WHERE user_id IN ($1::uuid, $2::uuid)`, userA, userB)
		_, _ = sharedTestDB.Exec(ctx, `DELETE FROM auth.users WHERE id IN ($1::uuid, $2::uuid)`, userA, userB)
		_, _ = sharedTestDB.Exec(ctx, `DELETE FROM platform.tenants WHERE id IN ($1::uuid, $2::uuid)`, tenantA, tenantB)
	}
	cleanup()
	t.Cleanup(cleanup)

	for _, tenant := range []uuid.UUID{tenantA, tenantB} {
		_, err := sharedTestDB.Exec(ctx,
			`INSERT INTO platform.tenants (id, slug, name, status) VALUES ($1::uuid, $2, $2, 'active')`,
			tenant, "svc-scope-"+tenant.String()[:8])
		require.NoError(t, err)
	}
	for _, user := range []uuid.UUID{userA, userB} {
		_, err := sharedTestDB.Exec(ctx,
			`INSERT INTO auth.users (id, email, password_hash, email_verified, role) VALUES ($1::uuid, $2, '', true, 'authenticated')`,
			user, "svc-scope-"+user.String()[:8]+"@example.com")
		require.NoError(t, err)
	}
	_, err := sharedTestDB.Exec(ctx,
		`INSERT INTO platform.tenant_memberships (tenant_id, user_id, role) VALUES ($1::uuid, $2::uuid, 'tenant_member')`,
		tenantA, userA)
	require.NoError(t, err)

	t.Run("a member of the tenant is found", func(t *testing.T) {
		user, err := svc.GetEnrichedUserByIDForTenant(ctx, userA.String(), "app", tenantA.String())

		require.NoError(t, err)
		require.NotNil(t, user)
		assert.Equal(t, userA.String(), user.ID)
	})

	t.Run("a user of another tenant is not found", func(t *testing.T) {
		user, err := svc.GetEnrichedUserByIDForTenant(ctx, userB.String(), "app", tenantA.String())

		assert.ErrorIs(t, err, ErrUserNotFound)
		assert.Nil(t, user)
	})

	t.Run("a user of no tenant is not found", func(t *testing.T) {
		user, err := svc.GetEnrichedUserByIDForTenant(ctx, userB.String(), "app", tenantB.String())

		assert.ErrorIs(t, err, ErrUserNotFound)
		assert.Nil(t, user)
	})

	t.Run("without a tenant the lookup is unscoped", func(t *testing.T) {
		for _, id := range []uuid.UUID{userA, userB} {
			user, err := svc.GetEnrichedUserByID(ctx, id.String(), "app")

			require.NoError(t, err)
			assert.Equal(t, id.String(), user.ID)
		}
	})
}
