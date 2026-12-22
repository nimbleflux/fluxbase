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

	"github.com/nimbleflux/fluxbase/internal/auth"
	"github.com/nimbleflux/fluxbase/internal/config"
)

// Anonymous sign-in (Supabase parity: signInAnonymously) creates a real user
// identity without credentials, gated by auth.anonymous_signin_enabled.
func TestSignUpAnonymous(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}

	authService, db := newSecurityFixTestService(t)
	handler := NewAuthHandler(nil, authService, nil, "", "")

	app := newTestApp(t)
	app.Post("/auth/signup/anonymous", handler.SignUpAnonymous)

	post := func() (int, string) {
		req := httptest.NewRequest("POST", "/auth/signup/anonymous", strings.NewReader(`{"data": {"guest": true}}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true})
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		payload, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(payload)
	}

	status, body := post()
	require.Equal(t, fiber.StatusCreated, status, "body: %s", body)

	var resp struct {
		User struct {
			ID          string         `json:"id"`
			Email       string         `json:"email"`
			Role        string         `json:"role"`
			AppMetadata map[string]any `json:"app_metadata"`
		} `json:"user"`
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		// The SDK's AnonymousSignInResponse declares is_anonymous as required.
		IsAnonymous *bool `json:"is_anonymous"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &resp))

	t.Run("creates an anonymous identity with a session", func(t *testing.T) {
		require.NotEmpty(t, resp.User.ID)
		assert.True(t, strings.HasPrefix(resp.User.Email, "anon-"))
		assert.True(t, strings.HasSuffix(resp.User.Email, "@anonymous.invalid"))
		assert.Equal(t, "authenticated", resp.User.Role)
		assert.Equal(t, "anonymous", resp.User.AppMetadata["provider"])
		assert.Equal(t, true, resp.User.AppMetadata["is_anonymous"])
		assert.NotEmpty(t, resp.AccessToken)
		assert.NotEmpty(t, resp.RefreshToken)
	})

	t.Run("the response body carries is_anonymous", func(t *testing.T) {
		require.NotNil(t, resp.IsAnonymous, "is_anonymous must be present, not undefined")
		assert.True(t, *resp.IsAnonymous)
	})

	t.Run("the access token carries the is_anonymous claim", func(t *testing.T) {
		claims, err := authService.JWTManager().ValidateAccessToken(resp.AccessToken)
		require.NoError(t, err)
		assert.True(t, claims.IsAnonymous)
		assert.Equal(t, "authenticated", claims.Role)
		assert.Equal(t, true, claims.AppMetadata.(map[string]any)["is_anonymous"])
	})

	t.Run("the refresh token works and keeps the claim", func(t *testing.T) {
		refreshed, err := authService.RefreshToken(context.Background(), auth.RefreshTokenRequest{RefreshToken: resp.RefreshToken})
		require.NoError(t, err)
		claims, err := authService.JWTManager().ValidateAccessToken(refreshed.AccessToken)
		require.NoError(t, err)
		assert.True(t, claims.IsAnonymous, "the claim must survive a refresh")
	})

	t.Run("the flag can disable the endpoint", func(t *testing.T) {
		disabled := false
		cfg := &config.AuthConfig{AnonymousSigninEnabled: &disabled}
		cfg.JWTSecret = "test-secret-key-for-anonymous-disabled-0123456789"
		cfg.JWTExpiry = 15 * time.Minute
		cfg.RefreshExpiry = 7 * 24 * time.Hour
		cfg.PasswordMinLen = 8
		cfg.BcryptCost = 4
		cfg.SignupEnabled = true
		disabledSvc := auth.NewService(db, cfg, nil, "http://localhost:3000", nil)
		disabledApp := newTestApp(t)
		disabledApp.Post("/auth/signup/anonymous", NewAuthHandler(nil, disabledSvc, nil, "", "").SignUpAnonymous)

		req := httptest.NewRequest("POST", "/auth/signup/anonymous", nil)
		resp2, err := disabledApp.Test(req, fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true})
		require.NoError(t, err)
		defer func() { _ = resp2.Body.Close() }()
		payload, err := io.ReadAll(resp2.Body)
		require.NoError(t, err)
		assert.Equal(t, fiber.StatusForbidden, resp2.StatusCode, "body: %s", payload)
		assert.Contains(t, string(payload), "ANONYMOUS_SIGNIN_DISABLED")
	})

	// cleanup: the anonymous users created here
	_, err := db.Exec(t.Context(), `DELETE FROM auth.sessions WHERE user_id IN (SELECT id FROM auth.users WHERE email LIKE 'anon-%@anonymous.invalid')`)
	require.NoError(t, err)
	_, err = db.Exec(t.Context(), `DELETE FROM auth.users WHERE email LIKE 'anon-%@anonymous.invalid'`)
	require.NoError(t, err)
}
