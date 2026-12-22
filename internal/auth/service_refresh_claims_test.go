package auth

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRefreshToken_ReissuesFromTheUserRow covers the promise the anonymous
// conversion makes: the is_anonymous claim disappears on the next refresh.
//
// The rotated tokens used to copy email and metadata from the refresh token
// being rotated. A converted identity therefore kept is_anonymous and the
// synthetic anon address, and because the rotated refresh token carried the
// same claims it handed them to every later refresh as well.
func TestRefreshToken_ReissuesFromTheUserRow(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping database test in short mode")
	}
	service := newSelfUpdateTestService(t)
	ctx := context.Background()

	anon, err := service.SignInAnonymously(ctx, SignInAnonymouslyRequest{})
	require.NoError(t, err)

	before, err := service.jwtManager.ValidateAccessToken(anon.AccessToken)
	require.NoError(t, err)
	require.True(t, before.IsAnonymous, "the session starts anonymous")
	t.Cleanup(func() { _, _ = sharedTestDB.Exec(ctx, `DELETE FROM auth.users WHERE id = $1::uuid`, before.UserID) })

	newEmail := "converted-" + uuid.New().String()[:8] + "@example.com"
	password := "Converted-Password-1"
	_, err = service.UpdateSelfUser(ctx, before.UserID, UpdateSelfUserRequest{Email: &newEmail, Password: &password})
	require.NoError(t, err)

	// refresh runs one refresh and returns the claims of the new access
	// token and of the rotated refresh token.
	refresh := func(t *testing.T, refreshToken string) (*RefreshTokenResponse, *TokenClaims, *TokenClaims) {
		t.Helper()
		resp, err := service.RefreshToken(ctx, RefreshTokenRequest{RefreshToken: refreshToken})
		require.NoError(t, err)

		access, err := service.jwtManager.ValidateAccessToken(resp.AccessToken)
		require.NoError(t, err)

		rotated, err := service.jwtManager.ValidateRefreshToken(resp.RefreshToken)
		require.NoError(t, err)
		return resp, access, rotated
	}

	assertCurrent := func(t *testing.T, access, rotated *TokenClaims) {
		t.Helper()
		assert.Equal(t, newEmail, access.Email)
		assert.False(t, access.IsAnonymous, "is_anonymous must not survive the conversion")
		assert.Equal(t, newEmail, rotated.Email, "the rotated refresh token is the source of the next refresh")
	}

	first, access, rotated := refresh(t, anon.RefreshToken)
	assertCurrent(t, access, rotated)

	// The rotation above replaced the session's refresh token, so a replay of
	// the original is rejected and only the rotated one can continue the session.
	_, again, rotatedAgain := refresh(t, first.RefreshToken)
	assertCurrent(t, again, rotatedAgain)
}
