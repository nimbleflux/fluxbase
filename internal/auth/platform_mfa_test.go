package auth

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
)

// wrongTOTPCode returns a six-digit code that is not valid for secret right now.
func wrongTOTPCode(t *testing.T, secret string) string {
	t.Helper()

	current, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	for _, candidate := range []string{"000000", "111111", "222222"} {
		if candidate != current {
			return candidate
		}
	}
	t.Fatal("no wrong code available")
	return ""
}

// insertTOTPUser creates a platform user with TOTP enabled and returns its ID.
// The row is removed when the test ends.
func insertTOTPUser(t *testing.T, secret string) uuid.UUID {
	t.Helper()

	if testing.Short() {
		t.Skip("Skipping integration test in short mode")
	}

	hash, err := bcrypt.GenerateFromPassword([]byte("correct-horse-battery-staple"), bcrypt.MinCost)
	require.NoError(t, err)

	var userID uuid.UUID
	err = sharedTestDB.QueryRow(context.Background(), `
		INSERT INTO platform.users (email, password_hash, full_name, role, email_verified, totp_enabled, totp_secret)
		VALUES ($1, $2, '2FA Test', 'instance_admin', TRUE, TRUE, $3)
		RETURNING id
	`, "totp-"+uuid.NewString()+"@example.com", string(hash), secret).Scan(&userID)
	require.NoError(t, err)

	t.Cleanup(func() {
		_, _ = sharedTestDB.Exec(context.Background(), `DELETE FROM platform.users WHERE id = $1`, userID)
	})
	return userID
}

// A 2FA code must not be guessable online: failures lock the account on the
// same threshold as failed passwords, and a valid code is then refused.
func TestDashboardVerifyTOTP_LocksAccountAfterRepeatedFailures(t *testing.T) {
	svc := NewDashboardAuthService(sharedTestDB, nil, "FluxbaseTest")

	key, err := totp.Generate(totp.GenerateOpts{Issuer: "FluxbaseTest", AccountName: "lockout@example.com"})
	require.NoError(t, err)
	secret := key.Secret()
	userID := insertTOTPUser(t, secret)
	ctx := context.Background()

	// Failures one to four are rejected without locking the account.
	for i := 1; i <= 4; i++ {
		err := svc.VerifyTOTP(ctx, userID, wrongTOTPCode(t, secret))
		require.Error(t, err, "failure %d should be rejected", i)
		assert.NotErrorIs(t, err, ErrDashboardAccountLocked, "failure %d must not lock the account", i)
	}

	// A valid code still signs in and resets the counter.
	validCode, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	require.NoError(t, svc.VerifyTOTP(ctx, userID, validCode), "a valid code below the threshold must sign in")

	for i := 1; i <= 4; i++ {
		err := svc.VerifyTOTP(ctx, userID, wrongTOTPCode(t, secret))
		require.Error(t, err, "failure %d should be rejected", i)
		assert.NotErrorIs(t, err, ErrDashboardAccountLocked, "failure %d must not lock the account", i)
	}

	// The fifth failure is what locks the account; the threshold compares the
	// count before the increment, exactly like the password lockout in Login.
	// That call is still reported as a bad code.
	err = svc.VerifyTOTP(ctx, userID, wrongTOTPCode(t, secret))
	require.Error(t, err)
	assert.NotErrorIs(t, err, ErrDashboardAccountLocked)

	// From now on even the correct code is refused.
	validCode, err = totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	assert.ErrorIs(t, svc.VerifyTOTP(ctx, userID, validCode), ErrDashboardAccountLocked,
		"a valid code must not bypass the lockout")

	// Once the lock has expired the account unlocks automatically.
	_, err = sharedTestDB.Exec(ctx, `
		UPDATE platform.users SET locked_until = NOW() - INTERVAL '1 minute' WHERE id = $1
	`, userID)
	require.NoError(t, err)
	validCode, err = totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	assert.NoError(t, svc.VerifyTOTP(ctx, userID, validCode), "an expired lock must not keep the account locked")
}

func TestDashboardVerifyTOTP_BackupCodeIsSingleUse(t *testing.T) {
	svc := NewDashboardAuthService(sharedTestDB, nil, "FluxbaseTest")

	key, err := totp.Generate(totp.GenerateOpts{Issuer: "FluxbaseTest", AccountName: "backup@example.com"})
	require.NoError(t, err)
	userID := insertTOTPUser(t, key.Secret())
	ctx := context.Background()

	hashedBackup, err := bcrypt.GenerateFromPassword([]byte("backup-code-1"), bcrypt.MinCost)
	require.NoError(t, err)
	_, err = sharedTestDB.Exec(ctx, `UPDATE platform.users SET backup_codes = $2 WHERE id = $1`,
		userID, []string{string(hashedBackup)})
	require.NoError(t, err)

	require.NoError(t, svc.VerifyTOTP(ctx, userID, "backup-code-1"), "a valid backup code must sign in")

	var remaining []string
	err = sharedTestDB.QueryRow(ctx, `SELECT backup_codes FROM platform.users WHERE id = $1`, userID).Scan(&remaining)
	require.NoError(t, err)
	assert.Empty(t, remaining, "a used backup code must be removed")

	assert.Error(t, svc.VerifyTOTP(ctx, userID, "backup-code-1"), "a backup code must not be reusable")
}

func TestDashboardVerifyTOTP_RejectsUserWithoutTOTPEnabled(t *testing.T) {
	svc := NewDashboardAuthService(sharedTestDB, nil, "FluxbaseTest")

	key, err := totp.Generate(totp.GenerateOpts{Issuer: "FluxbaseTest", AccountName: "disabled@example.com"})
	require.NoError(t, err)
	secret := key.Secret()
	userID := insertTOTPUser(t, secret)
	ctx := context.Background()

	// A stale secret must not be honoured once 2FA is disabled.
	_, err = sharedTestDB.Exec(ctx, `UPDATE platform.users SET totp_enabled = FALSE WHERE id = $1`, userID)
	require.NoError(t, err)

	code, err := totp.GenerateCode(secret, time.Now())
	require.NoError(t, err)
	assert.Error(t, svc.VerifyTOTP(ctx, userID, code))
}
