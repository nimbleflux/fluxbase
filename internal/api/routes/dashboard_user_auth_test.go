package routes

import (
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sentinelLimiter answers 429 so a test can tell a limited route from an
// unlimited one by the response alone.
func sentinelLimiter(c fiber.Ctx) error {
	return fiber.ErrTooManyRequests
}

// The public dashboard sign-in routes that check a credential must all sit
// behind a rate limiter. /2fa/verify was the exception: it had no limiter, so
// a six-digit code could be guessed without any throttle.
func TestDashboardUserAuth_CredentialRoutesAreRateLimited(t *testing.T) {
	deps := &DashboardUserAuthDeps{
		LoginLimiter:         sentinelLimiter,
		TwoFALimiter:         sentinelLimiter,
		RefreshLimiter:       sentinelLimiter,
		PasswordResetLimiter: sentinelLimiter,
		Login:                usersNoop,
		RefreshToken:         usersNoop,
		VerifyTOTP:           usersNoop,
		RequestPasswordReset: usersNoop,
		ConfirmPasswordReset: usersNoop,
	}

	group := BuildDashboardUserAuthRoutes(deps)
	require.NotNil(t, group)

	expected := map[string]string{
		"POST /login":                  "LoginLimiter",
		"POST /2fa/verify":             "TwoFALimiter",
		"POST /refresh":                "RefreshLimiter",
		"POST /password/reset":         "PasswordResetLimiter",
		"POST /password/reset/confirm": "PasswordResetLimiter",
	}

	found := map[string]*Route{}
	for i := range group.Routes {
		route := &group.Routes[i]
		found[route.Method+" "+route.Path] = route
	}

	for key, limiterName := range expected {
		route, ok := found[key]
		require.True(t, ok, "route %s not found", key)
		assert.True(t, route.Public, "%s must stay reachable before sign-in", key)

		var limited bool
		for _, mw := range route.Middlewares {
			if mw.Name == limiterName && mw.Handler != nil {
				limited = true
			}
		}
		assert.True(t, limited, "%s must be protected by the %s middleware", key, limiterName)
	}
}

// The limiter is optional at construction time (tests and embedders may omit
// it); in that case the route is still registered.
func TestDashboardUserAuth_TwoFAVerifyRegisteredWithoutLimiter(t *testing.T) {
	group := BuildDashboardUserAuthRoutes(&DashboardUserAuthDeps{VerifyTOTP: usersNoop})

	for _, route := range group.Routes {
		if route.Method == "POST" && route.Path == "/2fa/verify" {
			assert.Empty(t, route.Middlewares)
			return
		}
	}
	t.Fatal("POST /2fa/verify not registered")
}
