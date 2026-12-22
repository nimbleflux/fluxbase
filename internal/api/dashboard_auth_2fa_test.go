package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/auth"
)

// newDashboard2FATestHandler returns a VerifyTOTP handler with a real JWT
// manager and no auth service. The service is only consulted after the
// challenge token has been validated, so a 503 here means the request passed
// the challenge check and nothing else.
func newDashboard2FATestHandler(t *testing.T) (*DashboardAuthHandler, *auth.JWTManager) {
	t.Helper()

	jwtManager, err := auth.NewJWTManager("test-dashboard-jwt-secret-at-least-32!", 15*time.Minute, 7*24*time.Hour)
	require.NoError(t, err)
	handler := NewDashboardAuthHandler(nil, jwtManager, nil, nil, nil, "https://example.com", nil, nil)
	return handler, jwtManager
}

// postDashboard2FA sends a JSON body to VerifyTOTP and returns the status and
// the error message produced by the application error envelope.
func postDashboard2FA(t *testing.T, handler *DashboardAuthHandler, body any) (int, string) {
	t.Helper()

	app := fiber.New(fiber.Config{
		ErrorHandler: func(c fiber.Ctx, err error) error {
			code := fiber.StatusInternalServerError
			var fiberErr *fiber.Error
			if errors.As(err, &fiberErr) {
				code = fiberErr.Code
			}
			return c.Status(code).JSON(fiber.Map{"error": err.Error()})
		},
	})
	app.Post("/dashboard/auth/2fa/verify", handler.VerifyTOTP)

	payload, err := json.Marshal(body)
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodPost, "/dashboard/auth/2fa/verify", bytes.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")

	resp, err := app.Test(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	var envelope struct {
		Error string `json:"error"`
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&envelope))
	return resp.StatusCode, envelope.Error
}

// A user id and a code used to be enough to mint an administrator session, so
// the second factor could be verified without ever proving the password.
func TestDashboardVerifyTOTP_RejectsRequestsWithoutChallengeToken(t *testing.T) {
	handler, _ := newDashboard2FATestHandler(t)

	status, message := postDashboard2FA(t, handler, map[string]any{
		"user_id": uuid.NewString(),
		"code":    "123456",
	})

	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Contains(t, message, "mfa_token")
}

// A challenge issued for an app-user sign-in must not unlock the dashboard,
// whose 2FA endpoint mints an administrator session.
func TestDashboardVerifyTOTP_RejectsChallengeIssuedForAppUserSignIn(t *testing.T) {
	handler, jwtManager := newDashboard2FATestHandler(t)
	token, _, err := jwtManager.GenerateMFAPendingToken(uuid.NewString(), auth.MFAPendingPurpose2FA)
	require.NoError(t, err)

	status, message := postDashboard2FA(t, handler, map[string]any{"mfa_token": token, "code": "123456"})

	assert.Equal(t, http.StatusUnauthorized, status)
	assert.Contains(t, message, "challenge token")
}

func TestDashboardVerifyTOTP_RejectsMalformedChallengeToken(t *testing.T) {
	handler, _ := newDashboard2FATestHandler(t)

	status, _ := postDashboard2FA(t, handler, map[string]any{"mfa_token": "not-a-token", "code": "123456"})

	assert.Equal(t, http.StatusUnauthorized, status)
}

// The user is taken from the signed challenge; a different user id in the body
// is a mismatch, not an instruction.
func TestDashboardVerifyTOTP_RejectsChallengeForDifferentUser(t *testing.T) {
	handler, jwtManager := newDashboard2FATestHandler(t)
	token, _, err := jwtManager.GenerateMFAPendingToken(uuid.NewString(), auth.MFAPendingPurposeDashboard2FA)
	require.NoError(t, err)

	status, message := postDashboard2FA(t, handler, map[string]any{
		"mfa_token": token,
		"user_id":   uuid.NewString(),
		"code":      "123456",
	})

	assert.Equal(t, http.StatusBadRequest, status)
	assert.Contains(t, message, "does not match")
}

func TestDashboardVerifyTOTP_RejectsMissingCode(t *testing.T) {
	handler, jwtManager := newDashboard2FATestHandler(t)
	token, _, err := jwtManager.GenerateMFAPendingToken(uuid.NewString(), auth.MFAPendingPurposeDashboard2FA)
	require.NoError(t, err)

	status, _ := postDashboard2FA(t, handler, map[string]any{"mfa_token": token})

	assert.Equal(t, http.StatusBadRequest, status)
}

// With a valid dashboard challenge the request proceeds to code verification.
// The body's user_id stays optional for backward compatibility.
func TestDashboardVerifyTOTP_ValidChallengeProceedsToVerification(t *testing.T) {
	handler, jwtManager := newDashboard2FATestHandler(t)
	token, _, err := jwtManager.GenerateMFAPendingToken(uuid.NewString(), auth.MFAPendingPurposeDashboard2FA)
	require.NoError(t, err)

	status, message := postDashboard2FA(t, handler, map[string]any{"mfa_token": token, "code": "123456"})

	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Contains(t, message, "Auth service not initialized")
}
