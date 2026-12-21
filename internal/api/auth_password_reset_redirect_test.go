package api

import (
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

// resetEmailSender satisfies the reset service's "is mail configured" check.
// No mail is ever sent: the requester below has no account.
type resetEmailSender struct{ auth.EmailService }

func (resetEmailSender) IsConfigured() bool { return true }

// A reset link carries the token that sets a new password, so a request may
// only send it to the public base URL, a CORS origin or an origin from
// auth.allowed_redirect_origins. Allowed origins reach the usual response,
// which does not reveal whether the account exists.
func TestRequestPasswordReset_RedirectOrigin(t *testing.T) {
	authService := auth.NewService(newSecurityFixTestDB(t), &config.AuthConfig{
		JWTSecret:              "test-secret-key-for-redirect-origin-tests-0123456789",
		AllowedRedirectOrigins: []string{"https://admin.example.com"},
	}, resetEmailSender{}, "https://api.example.com", nil, auth.WithRedirectOrigins("https://app.example.com:3000"))
	handler := NewAuthHandler(nil, authService, nil, "", "")

	app := newTestApp(t)
	app.Post("/auth/password/reset", handler.RequestPasswordReset)

	testCases := []struct {
		name       string
		redirectTo string
		wantCode   string // "" when the request is answered 200
	}{
		{"the public base URL", "https://api.example.com/reset-password", ""},
		{"an origin from the config list", "https://admin.example.com/reset", ""},
		{"a CORS origin", "https://app.example.com:3000/reset", ""},
		{"another host", "https://evil.example/reset", "REDIRECT_URL_NOT_ALLOWED"},
		{"a CORS host without its port", "https://app.example.com/reset", "REDIRECT_URL_NOT_ALLOWED"},
		{"a host ending in the base host", "https://api.example.com.evil.example/reset", "REDIRECT_URL_NOT_ALLOWED"},
		{"not http(s)", "ftp://api.example.com/reset", "INVALID_REDIRECT_URL"},
		{"the base host as userinfo", "https://api.example.com@evil.example/reset", "INVALID_REDIRECT_URL"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(map[string]string{"email": "redirect-origin-test@example.invalid", "redirect_to": tc.redirectTo})
			require.NoError(t, err)
			req := httptest.NewRequest("POST", "/auth/password/reset", strings.NewReader(string(body)))
			req.Header.Set("Content-Type", "application/json")

			// An unknown account makes the service pause, to blur the timing.
			resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second, FailOnTimeout: true})
			require.NoError(t, err)
			defer resp.Body.Close()
			payload, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			if tc.wantCode == "" {
				assert.Equal(t, fiber.StatusOK, resp.StatusCode, "body: %s", payload)
				return
			}
			assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode, "body: %s", payload)
			var got map[string]any
			require.NoError(t, json.Unmarshal(payload, &got), "body: %s", payload)
			assert.Equal(t, tc.wantCode, got["code"], "body: %s", payload)
		})
	}
}

func TestResetRedirectOrigins_SkipsWildcard(t *testing.T) {
	cfg := &config.Config{}
	cfg.CORS.AllowedOrigins = []string{"https://app.example.com", " * ", "https://www.example.com"}

	assert.Equal(t, []string{"https://app.example.com", "https://www.example.com"}, resetRedirectOrigins(cfg))
}
