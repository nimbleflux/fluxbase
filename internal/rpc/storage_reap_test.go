package rpc

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/config"
	"github.com/nimbleflux/fluxbase/internal/database"
)

// reapTestDB connects to the test database as the app user for the DB-backed
// storage tests. Same contract as the internal/ai tests: skipped in -short
// mode, and skipped when no PostgreSQL answers via FLUXBASE_DATABASE_*. The
// declarative schema has to be applied already (CI's test-go-db job does
// that; locally run make test-setup-db first).
func reapTestDB(t *testing.T) *database.Connection {
	t.Helper()
	if testing.Short() {
		t.Skip("DB-backed test skipped in -short mode")
	}

	cfg := config.DatabaseConfig{
		Host:            reapTestEnv("FLUXBASE_DATABASE_HOST", "postgres"),
		Port:            reapTestEnvInt("FLUXBASE_DATABASE_PORT", 5432),
		User:            reapTestEnv("FLUXBASE_DATABASE_USER", "postgres"),
		Password:        reapTestEnv("FLUXBASE_DATABASE_PASSWORD", "postgres"),
		Database:        reapTestEnv("FLUXBASE_TEST_DATABASE", "fluxbase_test"),
		SSLMode:         reapTestEnv("FLUXBASE_DATABASE_SSLMODE", "disable"),
		MaxConnections:  4,
		MaxConnLifetime: time.Hour,
		MaxConnIdleTime: time.Minute,
		HealthCheck:     time.Minute,
	}
	conn, err := database.NewConnection(cfg)
	if err != nil {
		t.Skipf("DB-backed test skipped: database unreachable (%v)", err)
	}
	t.Cleanup(conn.Close)
	return conn
}

func reapTestEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func reapTestEnvInt(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}
	return def
}

func TestStorage_ReapInterruptedExecutions(t *testing.T) {
	conn := reapTestDB(t)
	ctx := context.Background() // No tenant in it, like the context module Init passes at boot
	storage := NewStorage(conn)
	const grace = 60 * time.Second

	// The reap at boot is not scoped to one tenant, so every case is seeded twice.
	tenants := []string{uuid.NewString(), uuid.NewString()}
	cases := []struct {
		name       string
		status     string
		message    *string
		createdAgo time.Duration
		startedAgo *time.Duration // nil leaves started_at empty, as for a queued execution
		reaped     bool
	}{
		{"running for five minutes", string(StatusRunning), nil, 5 * time.Minute, reapDuration(5 * time.Minute), true},
		{"pending for five minutes", string(StatusPending), nil, 5 * time.Minute, nil, true},
		{"running for ten seconds", string(StatusRunning), nil, 10 * time.Second, reapDuration(10 * time.Second), false},
		{"pending for ten seconds", string(StatusPending), nil, 10 * time.Second, nil, false},
		{"completed an hour ago", string(StatusCompleted), nil, time.Hour, reapDuration(time.Hour), false},
		{"failed an hour ago", string(StatusFailed), reapString("Query execution failed: boom"), time.Hour, reapDuration(time.Hour), false},
	}

	// rows[i] holds the ids of case i, one per tenant.
	rows := make([][]string, len(cases))
	t.Cleanup(func() {
		var ids []string
		for _, caseIDs := range rows {
			ids = append(ids, caseIDs...)
		}
		if len(ids) > 0 {
			if _, err := conn.Pool().Exec(context.Background(), "DELETE FROM rpc.executions WHERE id::text = ANY($1)", ids); err != nil {
				t.Logf("cleanup: failed to delete seeded executions: %v", err)
			}
		}
	})

	for _, tenantID := range tenants {
		for i, tc := range cases {
			var id string
			// The casts are what tell PostgreSQL the parameters are intervals;
			// an untyped operand is assumed to have the type of the other one.
			err := conn.Pool().QueryRow(ctx, `
				INSERT INTO rpc.executions (procedure_name, status, error_message, tenant_id, created_at, started_at)
				VALUES ('reap-test', $1, $2, $3::uuid, now() - $4::interval, now() - $5::interval)
				RETURNING id`,
				tc.status, tc.message, tenantID, tc.createdAgo, tc.startedAgo,
			).Scan(&id)
			require.NoError(t, err)
			rows[i] = append(rows[i], id)
		}
	}

	reaped, err := storage.ReapInterruptedExecutions(ctx, grace)
	require.NoError(t, err)
	// One UPDATE covers every tenant. It may also catch stale rows that other
	// packages left in the shared CI database, so the count is a lower bound.
	assert.GreaterOrEqual(t, reaped, int64(len(tenants)*2))

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for tenantIdx, id := range rows[i] {
				label := fmt.Sprintf("tenant %d", tenantIdx)
				var status string
				var message *string
				var completedAt *time.Time
				err := conn.Pool().QueryRow(ctx,
					`SELECT status, error_message, completed_at FROM rpc.executions WHERE id = $1`, id,
				).Scan(&status, &message, &completedAt)
				require.NoError(t, err)

				if tc.reaped {
					assert.Equal(t, string(StatusFailed), status, label)
					require.NotNil(t, message, label)
					assert.Equal(t, interruptedExecutionError, *message, label)
					assert.NotNil(t, completedAt, label)
					continue
				}
				assert.Equal(t, tc.status, status, label)
				assert.Equal(t, tc.message, message, label)
				assert.Nil(t, completedAt, label)
			}
		})
	}
}

func reapDuration(d time.Duration) *time.Duration {
	return &d
}

func reapString(s string) *string {
	return &s
}
