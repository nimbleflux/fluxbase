package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/config"
)

func TestHashPasswordResetToken(t *testing.T) {
	tests := []struct {
		name  string
		token string
	}{
		{"standard token", "reset123token456"},
		{"long token", "very-long-password-reset-token-with-many-characters"},
		{"short token", "xyz"},
		{"empty token", ""},
		{"special characters", "reset!@#$%^&*()"},
		{"unicode token", "reset-密码-token"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hash := hashPasswordResetToken(tt.token)

			// Verify hash is not empty
			assert.NotEmpty(t, hash)

			// Verify hash is base64 URL encoded
			_, err := base64.URLEncoding.DecodeString(hash)
			assert.NoError(t, err)

			// Verify hash is deterministic
			hash2 := hashPasswordResetToken(tt.token)
			assert.Equal(t, hash, hash2)
		})
	}
}

func TestHashPasswordResetToken_SHA256(t *testing.T) {
	token := "test-password-reset-token"
	hash := hashPasswordResetToken(token)

	// Manually compute SHA-256
	expectedHash := sha256.Sum256([]byte(token))
	expectedBase64 := base64.URLEncoding.EncodeToString(expectedHash[:])

	assert.Equal(t, expectedBase64, hash)
}

func TestHashPasswordResetToken_DifferentTokens(t *testing.T) {
	token1 := "reset1"
	token2 := "reset2"

	hash1 := hashPasswordResetToken(token1)
	hash2 := hashPasswordResetToken(token2)

	assert.NotEqual(t, hash1, hash2)
}

func TestHashPasswordResetToken_CaseSensitive(t *testing.T) {
	token1 := "ResetToken"
	token2 := "resettoken"

	hash1 := hashPasswordResetToken(token1)
	hash2 := hashPasswordResetToken(token2)

	assert.NotEqual(t, hash1, hash2)
}

func TestGeneratePasswordResetToken_Success(t *testing.T) {
	token, err := GeneratePasswordResetToken()

	require.NoError(t, err)
	assert.NotEmpty(t, token)

	// Verify token is base64 URL encoded
	decoded, err := base64.URLEncoding.DecodeString(token)
	assert.NoError(t, err)
	assert.Equal(t, 32, len(decoded), "token should be 32 bytes when decoded")
}

func TestGeneratePasswordResetToken_Uniqueness(t *testing.T) {
	tokens := make(map[string]bool)
	iterations := 100

	for i := 0; i < iterations; i++ {
		token, err := GeneratePasswordResetToken()
		require.NoError(t, err)

		assert.False(t, tokens[token], "tokens should be unique")
		tokens[token] = true
	}

	assert.Len(t, tokens, iterations)
}

func TestGeneratePasswordResetToken_URLSafe(t *testing.T) {
	for i := 0; i < 50; i++ {
		token, err := GeneratePasswordResetToken()
		require.NoError(t, err)

		// URL-safe base64 should not contain + or /
		assert.NotContains(t, token, "+")
		assert.NotContains(t, token, "/")
	}
}

func TestPasswordResetToken_Integration(t *testing.T) {
	// Generate token
	token, err := GeneratePasswordResetToken()
	require.NoError(t, err)

	// Hash it
	hash := hashPasswordResetToken(token)

	// Verify properties
	assert.NotEqual(t, token, hash)
	assert.True(t, len(hash) > 40)

	// Verify same token produces same hash
	hash2 := hashPasswordResetToken(token)
	assert.Equal(t, hash, hash2)

	// Verify hash is URL-safe
	_, err = base64.URLEncoding.DecodeString(hash)
	assert.NoError(t, err)
}

func TestPasswordResetToken_SecurityProperties(t *testing.T) {
	// Verify avalanche effect: small change in input = large change in hash
	token1 := "reset1"
	token2 := "reset2"

	hash1 := hashPasswordResetToken(token1)
	hash2 := hashPasswordResetToken(token2)

	// Count different characters
	diffCount := 0
	minLen := len(hash1)
	if len(hash2) < minLen {
		minLen = len(hash2)
	}
	for i := 0; i < minLen; i++ {
		if hash1[i] != hash2[i] {
			diffCount++
		}
	}

	percentDifferent := float64(diffCount) / float64(minLen) * 100
	assert.True(t, percentDifferent > 40, "small input change should cause large hash change")
}

func TestPasswordResetErrors(t *testing.T) {
	t.Run("ErrPasswordResetTokenNotFound", func(t *testing.T) {
		assert.NotNil(t, ErrPasswordResetTokenNotFound)
		assert.Contains(t, ErrPasswordResetTokenNotFound.Error(), "not found")
	})

	t.Run("ErrPasswordResetTokenExpired", func(t *testing.T) {
		assert.NotNil(t, ErrPasswordResetTokenExpired)
		assert.Contains(t, ErrPasswordResetTokenExpired.Error(), "expired")
	})

	t.Run("ErrPasswordResetTokenUsed", func(t *testing.T) {
		assert.NotNil(t, ErrPasswordResetTokenUsed)
		assert.Contains(t, ErrPasswordResetTokenUsed.Error(), "used")
	})

	t.Run("ErrSMTPNotConfigured", func(t *testing.T) {
		assert.NotNil(t, ErrSMTPNotConfigured)
		assert.Contains(t, ErrSMTPNotConfigured.Error(), "SMTP")
	})

	t.Run("ErrEmailSendFailed", func(t *testing.T) {
		assert.NotNil(t, ErrEmailSendFailed)
		assert.Contains(t, ErrEmailSendFailed.Error(), "email")
	})

	t.Run("ErrInvalidRedirectURL", func(t *testing.T) {
		assert.NotNil(t, ErrInvalidRedirectURL)
		assert.Contains(t, ErrInvalidRedirectURL.Error(), "redirect")
	})

	t.Run("ErrPasswordResetTooSoon", func(t *testing.T) {
		assert.NotNil(t, ErrPasswordResetTooSoon)
		assert.Contains(t, ErrPasswordResetTooSoon.Error(), "too recently")
	})
}

func TestPasswordResetToken_Struct(t *testing.T) {
	t.Run("creates token with all fields", func(t *testing.T) {
		now := time.Now()
		usedAt := now.Add(-time.Hour)

		token := &PasswordResetToken{
			ID:        "token-123",
			UserID:    "user-456",
			TokenHash: "hashed-value",
			ExpiresAt: now.Add(time.Hour),
			UsedAt:    &usedAt,
			CreatedAt: now,
		}

		assert.Equal(t, "token-123", token.ID)
		assert.Equal(t, "user-456", token.UserID)
		assert.Equal(t, "hashed-value", token.TokenHash)
		assert.True(t, token.ExpiresAt.After(now))
		assert.NotNil(t, token.UsedAt)
		assert.Equal(t, now, token.CreatedAt)
	})

	t.Run("creates token without UsedAt", func(t *testing.T) {
		token := &PasswordResetToken{
			ID:        "token-789",
			UserID:    "user-abc",
			TokenHash: "hash-xyz",
			ExpiresAt: time.Now().Add(time.Hour),
			CreatedAt: time.Now(),
		}

		assert.Nil(t, token.UsedAt)
	})

	t.Run("zero value", func(t *testing.T) {
		var token PasswordResetToken
		assert.Empty(t, token.ID)
		assert.Empty(t, token.UserID)
		assert.Empty(t, token.TokenHash)
		assert.Nil(t, token.UsedAt)
		assert.True(t, token.ExpiresAt.IsZero())
		assert.True(t, token.CreatedAt.IsZero())
	})
}

func TestPasswordResetTokenWithPlaintext_Struct(t *testing.T) {
	t.Run("embeds PasswordResetToken", func(t *testing.T) {
		now := time.Now()
		tokenWithPlaintext := &PasswordResetTokenWithPlaintext{
			PasswordResetToken: PasswordResetToken{
				ID:        "token-embed",
				UserID:    "user-embed",
				TokenHash: "hash-embed",
				ExpiresAt: now.Add(time.Hour),
				CreatedAt: now,
			},
			PlaintextToken: "plaintext-secret-token",
		}

		// Embedded fields accessible directly
		assert.Equal(t, "token-embed", tokenWithPlaintext.ID)
		assert.Equal(t, "user-embed", tokenWithPlaintext.UserID)
		assert.Equal(t, "hash-embed", tokenWithPlaintext.TokenHash)
		assert.Equal(t, "plaintext-secret-token", tokenWithPlaintext.PlaintextToken)
	})

	t.Run("zero value", func(t *testing.T) {
		var token PasswordResetTokenWithPlaintext
		assert.Empty(t, token.ID)
		assert.Empty(t, token.PlaintextToken)
	})
}

func TestNewPasswordResetRepository(t *testing.T) {
	t.Run("creates with nil db", func(t *testing.T) {
		repo := NewPasswordResetRepository(nil)
		require.NotNil(t, repo)
		assert.Nil(t, repo.db)
	})
}

func TestNewPasswordResetService(t *testing.T) {
	t.Run("creates with all nil dependencies", func(t *testing.T) {
		svc := NewPasswordResetService(nil, nil, nil, time.Hour, "https://example.com")
		require.NotNil(t, svc)
		assert.Nil(t, svc.repo)
		assert.Nil(t, svc.userRepo)
		assert.Nil(t, svc.emailSender)
		assert.Equal(t, time.Hour, svc.tokenExpiry)
		assert.Equal(t, "https://example.com", svc.baseURL)
	})

	t.Run("creates with custom token expiry", func(t *testing.T) {
		expiry := 30 * time.Minute
		svc := NewPasswordResetService(nil, nil, nil, expiry, "")
		assert.Equal(t, expiry, svc.tokenExpiry)
	})

	t.Run("creates with custom base URL", func(t *testing.T) {
		baseURL := "https://custom.example.com/reset"
		svc := NewPasswordResetService(nil, nil, nil, time.Hour, baseURL)
		assert.Equal(t, baseURL, svc.baseURL)
	})
}

func TestPasswordResetService_RequestPasswordReset_NoSMTP(t *testing.T) {
	t.Run("returns error when email sender is nil", func(t *testing.T) {
		svc := NewPasswordResetService(nil, nil, nil, time.Hour, "https://example.com")

		err := svc.RequestPasswordReset(context.TODO(), "test@example.com", "")
		assert.ErrorIs(t, err, ErrSMTPNotConfigured)
	})
}

func TestPasswordResetService_RequestPasswordReset_InvalidRedirectURL(t *testing.T) {
	// Create a mock email sender
	mockSender := &mockPasswordResetEmailSender{}
	svc := NewPasswordResetService(nil, nil, mockSender, time.Hour, "https://example.com")

	// Test invalid redirect URLs that should be rejected before user lookup.
	// Note: Valid URLs would proceed to user lookup and panic with nil userRepo,
	// so we only test the invalid cases here.
	testCases := []struct {
		name       string
		redirectTo string
	}{
		{"ftp URL is invalid", "ftp://example.com/reset"},
		{"relative path is invalid", "/reset-password"},
		{"no scheme is invalid", "example.com/reset"},
		{"invalid URL syntax", "://invalid"},
		{"javascript URL is invalid", "javascript:alert(1)"},
		{"data URL is invalid", "data:text/html,<h1>hi</h1>"},
		{"userinfo is invalid", "https://example.com@evil.example/reset"},
		{"host only is invalid", "https://"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := svc.RequestPasswordReset(context.TODO(), "test@example.com", tc.redirectTo)
			assert.ErrorIs(t, err, ErrInvalidRedirectURL)
		})
	}
}

func TestRedirectOrigin(t *testing.T) {
	testCases := []struct {
		name string
		raw  string
		want string
	}{
		{"https origin", "https://app.example.com/reset-password", "https://app.example.com"},
		{"lower-cases scheme and host", "HTTPS://APP.Example.com/x", "https://app.example.com"},
		{"drops the default https port", "https://app.example.com:443", "https://app.example.com"},
		{"drops the default http port", "http://localhost:80", "http://localhost"},
		{"keeps a non-default port", "http://localhost:3000/reset?x=1#top", "http://localhost:3000"},
		{"keeps an explicit port on an allowed host", "https://app.example.com:8443", "https://app.example.com:8443"},
		{"brackets an IPv6 host", "https://[2001:db8::1]/", "https://[2001:db8::1]"},
		{"brackets an IPv6 host with a port", "http://[::1]:3000", "http://[::1]:3000"},
		{"ignores surrounding whitespace", "  https://app.example.com\n", "https://app.example.com"},
		{"empty", "", ""},
		{"relative path", "/reset-password", ""},
		{"no scheme", "app.example.com", ""},
		{"ftp", "ftp://app.example.com", ""},
		{"javascript", "javascript:alert(1)", ""},
		{"data", "data:text/html,<h1>hi</h1>", ""},
		{"host only", "https://", ""},
		{"userinfo", "https://app.example.com@evil.example/reset", ""},
		{"malformed", "://invalid", ""},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, redirectOrigin(tc.raw))
		})
	}
}

func TestPasswordResetService_IsRedirectOriginAllowed(t *testing.T) {
	svc := NewPasswordResetService(nil, nil, &mockPasswordResetEmailSender{}, time.Hour, "https://api.example.com/")
	svc.AddRedirectOrigins("HTTPS://App.Example.com:8443/", "https://app.example.com:8443", "bogus")

	testCases := []struct {
		name       string
		redirectTo string
		allowed    bool
	}{
		{"the public base URL", "https://api.example.com/reset-password", true},
		{"base URL in other case with its default port", "HTTPS://API.EXAMPLE.COM:443/auth/reset-password", true},
		{"an added origin", "https://app.example.com:8443/reset", true},
		{"another host", "https://evil.example/reset", false},
		{"a subdomain of an allowed host", "https://www.app.example.com:8443/", false},
		{"a host ending in an allowed host", "https://evil-app.example.com:8443/", false},
		{"an allowed host without its port", "https://app.example.com/", false},
		{"an allowed host over http", "http://app.example.com:8443/", false},
		{"the base host on another port", "https://api.example.com:8443/", false},
		{"the base host over http", "http://api.example.com/", false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			origin := redirectOrigin(tc.redirectTo)
			require.NotEmpty(t, origin)
			assert.Equal(t, tc.allowed, svc.isRedirectOriginAllowed(origin))
		})
	}

	assert.Equal(t, []string{"https://api.example.com", "https://app.example.com:8443"}, svc.redirectOrigins,
		"the added origin is normalised and listed once; a bogus entry is dropped")

	t.Run("a wildcard allows any origin", func(t *testing.T) {
		svc.AddRedirectOrigins("*")

		assert.True(t, svc.isRedirectOriginAllowed(redirectOrigin("https://evil.example/reset")))
	})

	t.Run("AllowRedirectOrigins replaces the list", func(t *testing.T) {
		svc.AllowRedirectOrigins("https://only.example.com")

		assert.False(t, svc.isRedirectOriginAllowed("https://api.example.com"))
		assert.True(t, svc.isRedirectOriginAllowed("https://only.example.com"))
	})
}

func TestPasswordResetService_RequestPasswordReset_DisallowedRedirectURL(t *testing.T) {
	// With nil repositories the user lookup panics, so an error proves the
	// origin was checked first. Before the allowlist any absolute URL reached
	// the lookup, and the reset link then carried the token to that host.
	svc := NewPasswordResetService(nil, nil, &mockPasswordResetEmailSender{}, time.Hour, "https://api.example.com")

	err := svc.RequestPasswordReset(context.TODO(), "victim@example.com", "https://evil.example/reset")

	assert.ErrorIs(t, err, ErrRedirectURLNotAllowed)
}

func TestNewService_PasswordResetRedirectOrigins(t *testing.T) {
	cfg := &config.AuthConfig{
		JWTSecret:              "test-secret-key-for-redirect-origin-tests-0123456789",
		AllowedRedirectOrigins: []string{"https://admin.example.com"},
	}

	svc := NewService(nil, cfg, nil, "https://api.example.com", nil,
		WithRedirectOrigins("https://app.example.com:3000", "  https://other.example.com "),
	)
	reset := svc.PasswordResetService()

	for _, origin := range []string{"https://api.example.com", "https://admin.example.com", "https://app.example.com:3000", "https://other.example.com"} {
		assert.True(t, reset.isRedirectOriginAllowed(origin), "%s should be allowed", origin)
	}
	assert.False(t, reset.isRedirectOriginAllowed("https://evil.example"))
}

// mockPasswordResetEmailSender implements EmailService for testing.
// The mutex keeps field writes race-free when tests fire concurrent
// RequestPasswordReset calls (e.g. TestPasswordWorkflow_ConcurrentRequests).
type mockPasswordResetEmailSender struct {
	mu        sync.Mutex
	sentTo    string
	sentToken string
	sentLink  string
	sendError error
}

func (m *mockPasswordResetEmailSender) SendPasswordReset(ctx context.Context, to, token, link string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sentTo = to
	m.sentToken = token
	m.sentLink = link
	return m.sendError
}

func (m *mockPasswordResetEmailSender) SendMagicLink(ctx context.Context, to, token, link string) error {
	return m.sendError
}

func (m *mockPasswordResetEmailSender) SendVerificationEmail(ctx context.Context, to, token, link string) error {
	return m.sendError
}

func (m *mockPasswordResetEmailSender) SendInvitationEmail(ctx context.Context, to, inviterName, inviteLink string) error {
	return m.sendError
}

func (m *mockPasswordResetEmailSender) Send(ctx context.Context, to, subject, body string) error {
	return m.sendError
}

func (m *mockPasswordResetEmailSender) IsConfigured() bool {
	return true
}

func TestPasswordResetEmailSenderInterface(t *testing.T) {
	t.Run("mock implements interface", func(t *testing.T) {
		var sender EmailService = &mockPasswordResetEmailSender{}
		assert.NotNil(t, sender)
	})

	t.Run("mock captures sent values", func(t *testing.T) {
		mock := &mockPasswordResetEmailSender{}
		err := mock.SendPasswordReset(context.TODO(), "user@test.com", "token123", "https://link.com")

		assert.NoError(t, err)
		assert.Equal(t, "user@test.com", mock.sentTo)
		assert.Equal(t, "token123", mock.sentToken)
		assert.Equal(t, "https://link.com", mock.sentLink)
	})

	t.Run("mock returns configured error", func(t *testing.T) {
		expectedErr := errors.New("send failed")
		mock := &mockPasswordResetEmailSender{sendError: expectedErr}

		err := mock.SendPasswordReset(context.TODO(), "user@test.com", "token", "link")
		assert.Equal(t, expectedErr, err)
	})
}
