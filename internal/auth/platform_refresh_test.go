package auth

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A dashboard refresh token is stateless — the refresh flow consults no
// session — so without revocation checking it kept minting access tokens
// after logout until its own expiry. Dashboard tokens are owned by
// platform.users rows, which the blacklist's revoked_by column cannot
// reference; the entry must still be kept (the JTI is what checks match).
func TestDashboardAuthService_RefreshToken_RevokedToken(t *testing.T) {
	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}
	if sharedTestDB == nil {
		t.Skip("no shared test database")
	}
	ctx := context.Background()

	jwtManager, err := NewJWTManagerWithConfig("test-secret-key-for-refresh-revocation-tests-0123456789", time.Hour, time.Hour, 0, 0)
	require.NoError(t, err)

	// The owner is a platform.users UUID, like every dashboard token.
	const platformUserID = "11111111-2222-4333-8444-555555555555"
	refreshToken, claims, err := jwtManager.GenerateRefreshToken(
		platformUserID, "admin@example.com", "instance_admin", "session-1", nil, nil)
	require.NoError(t, err)

	blacklist := NewTokenBlacklistService(NewTokenBlacklistRepository(sharedTestDB), jwtManager)
	t.Cleanup(func() {
		_, _ = sharedTestDB.Exec(ctx, `DELETE FROM auth.token_blacklist WHERE token_jti = $1`, claims.ID)
	})

	t.Run("a live refresh token mints an access token", func(t *testing.T) {
		svc := NewDashboardAuthService(sharedTestDB, jwtManager, "test")
		svc.SetTokenBlacklistService(blacklist)

		resp, err := svc.RefreshToken(ctx, refreshToken)

		require.NoError(t, err)
		assert.NotEmpty(t, resp.AccessToken)
	})

	t.Run("a revoked refresh token is refused", func(t *testing.T) {
		svc := NewDashboardAuthService(sharedTestDB, jwtManager, "test")
		svc.SetTokenBlacklistService(blacklist)
		require.NoError(t, blacklist.RevokeToken(ctx, refreshToken, "logout"))

		resp, err := svc.RefreshToken(ctx, refreshToken)

		assert.ErrorIs(t, err, ErrTokenBlacklisted)
		assert.Nil(t, resp)
	})

	t.Run("without a blacklist service the flow is unchanged", func(t *testing.T) {
		svc := NewDashboardAuthService(sharedTestDB, jwtManager, "test")

		resp, err := svc.RefreshToken(ctx, refreshToken)

		require.NoError(t, err)
		assert.NotEmpty(t, resp.AccessToken)
	})
}
