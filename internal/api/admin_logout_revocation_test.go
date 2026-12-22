package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/nimbleflux/fluxbase/internal/auth"
	"github.com/nimbleflux/fluxbase/internal/config"
)

// A dashboard refresh token is stateless: the refresh flow consults no
// session, so logout has to revoke it explicitly or it keeps minting access
// tokens until its own expiry. These tests cover the round trip through the
// real handlers: refresh works, logout revokes the refresh token from the
// cookie (or an equivalent body field), refresh is refused afterwards.
func TestAdminLogout_RevokesTheRefreshToken(t *testing.T) {
	authService, db := newSecurityFixTestService(t)

	dashboardAuth := auth.NewDashboardAuthService(db, authService.JWTManager(), "test")
	dashboardAuth.SetTokenBlacklistService(authService.TokenBlacklistService())
	handler := NewAdminAuthHandler(authService, auth.NewUserRepository(db), dashboardAuth, auth.NewSystemSettingsService(db), &config.Config{})

	app := newTestApp(t)
	app.Post("/api/v1/admin/logout", handler.AdminLogout)
	app.Post("/api/v1/admin/refresh", handler.AdminRefreshToken)

	post := func(path, body string, header string, headerValue string) (int, string) {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if header != "" {
			req.Header.Set(header, headerValue)
		}
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		payload, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(payload)
	}

	// Dashboard tokens are owned by platform.users rows; the refresh endpoint
	// resolves the caller there.
	const platformID = "33333333-4444-4555-8666-777777777777"
	ctx := context.Background()
	hashed, err := bcrypt.GenerateFromPassword([]byte("testpassword123"), bcrypt.DefaultCost)
	require.NoError(t, err)
	_, err = db.Exec(ctx, `
		INSERT INTO platform.users (id, email, password_hash, role, email_verified, is_active)
		VALUES ($1::uuid, $2, $3, 'instance_admin', true, true)`,
		platformID, "logout-revocation-admin@example.com", string(hashed))
	require.NoError(t, err)

	minted := make(map[string]string) // jti -> token, for cleanup
	mintRefresh := func(sessionID string) string {
		token, claims, err := authService.JWTManager().GenerateRefreshToken(
			platformID, "logout-revocation-admin@example.com", "instance_admin", sessionID, nil, nil)
		require.NoError(t, err)
		minted[claims.ID] = token
		return token
	}
	t.Cleanup(func() {
		for jti := range minted {
			_, _ = db.Exec(ctx, `DELETE FROM auth.token_blacklist WHERE token_jti = $1`, jti)
		}
		_, _ = db.Exec(ctx, `DELETE FROM platform.sessions WHERE user_id = $1::uuid`, platformID)
		_, _ = db.Exec(ctx, `DELETE FROM platform.users WHERE id = $1::uuid`, platformID)
	})

	accessToken, _, err := authService.JWTManager().GenerateAccessToken(platformID, "logout-revocation-admin@example.com", "instance_admin", nil, nil)
	require.NoError(t, err)
	require.NotNil(t, accessToken)

	refreshStatus := func(refreshToken string) (int, string) {
		body, err := json.Marshal(map[string]string{"refresh_token": refreshToken})
		require.NoError(t, err)
		return post("/api/v1/admin/refresh", string(body), "", "")
	}

	refreshToken := mintRefresh("session-logout-test")

	t.Run("refresh works before logout", func(t *testing.T) {
		status, body := refreshStatus(refreshToken)
		assert.Equal(t, fiber.StatusOK, status, "body: %s", body)
	})

	t.Run("logout with the refresh token in the cookie", func(t *testing.T) {
		req := httptest.NewRequest("POST", "/api/v1/admin/logout", nil)
		req.Header.Set("Authorization", "Bearer "+accessToken)
		req.Header.Set("Cookie", adminRefreshCookieName+"="+refreshToken)
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		payload, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		assert.Equal(t, fiber.StatusOK, resp.StatusCode, "body: %s", payload)
	})

	t.Run("refresh is refused after logout", func(t *testing.T) {
		status, body := refreshStatus(refreshToken)
		assert.Equal(t, fiber.StatusUnauthorized, status, "body: %s", body)
	})

	t.Run("logout accepts the refresh token in the body too", func(t *testing.T) {
		second := mintRefresh("session-logout-test-2")

		body, err := json.Marshal(map[string]string{"refresh_token": second})
		require.NoError(t, err)
		status, respBody := post("/api/v1/admin/logout", string(body), "Authorization", "Bearer "+accessToken)
		assert.Equal(t, fiber.StatusOK, status, "body: %s", respBody)

		status, respBody = refreshStatus(second)
		assert.Equal(t, fiber.StatusUnauthorized, status, "body: %s", respBody)
	})
}
