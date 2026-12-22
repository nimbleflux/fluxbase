package api

import (
	"errors"
	"fmt"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression: every foreign-key violation on the upload placeholder insert was
// reported as "bucket does not exist". A dashboard admin token used on the
// client storage API trips the owner foreign key (dashboard users are not
// application users), and the response pointed at a bucket that exists.
func TestUploadForeignKeyError(t *testing.T) {
	fk := func(constraint string) error {
		return fmt.Errorf("insert placeholder: %w", &pgconn.PgError{Code: pgForeignKeyViolationCode, ConstraintName: constraint})
	}

	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
		wantMsg    string
	}{
		{"bucket absent", fk(objectsBucketFK), fiber.StatusNotFound, ErrCodeNotFound, "bucket does not exist"},
		{"owner is not an application user", fk(objectsOwnerFK), fiber.StatusForbidden, ErrCodeAccessDenied, "cannot own objects"},
		{"unknown constraint", fk("objects_tenant_id_fkey"), fiber.StatusBadRequest, ErrCodeInvalidInput, "invalid upload request"},
		{"not a database error", errors.New("boom"), fiber.StatusBadRequest, ErrCodeInvalidInput, "invalid upload request"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			perr := uploadForeignKeyError(tt.err)
			require.NotNil(t, perr)
			assert.Equal(t, tt.wantStatus, perr.status)
			assert.Equal(t, tt.wantCode, perr.code)
			assert.Contains(t, perr.message, tt.wantMsg)
		})
	}
}
