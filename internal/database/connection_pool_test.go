package database

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/config"
)

// poolTestEnv reads a connection setting of the DB-backed CI job, or a
// fallback for a local database.
func poolTestEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// poolTestConfig is a pool configuration like the ones the server's
// services use, against the database the DB-backed CI job provisions.
func poolTestConfig(minConnections int32) config.DatabaseConfig {
	port, _ := strconv.Atoi(poolTestEnv("FLUXBASE_DATABASE_PORT", "5432"))
	return config.DatabaseConfig{
		Host:            poolTestEnv("FLUXBASE_DATABASE_HOST", "localhost"),
		Port:            port,
		User:            poolTestEnv("FLUXBASE_DATABASE_USER", "postgres"),
		Password:        poolTestEnv("FLUXBASE_DATABASE_PASSWORD", "postgres"),
		Database:        poolTestEnv("FLUXBASE_DATABASE_DATABASE", "fluxbase_test"),
		SSLMode:         "disable",
		MaxConnections:  5,
		MinConnections:  minConnections,
		MaxConnLifetime: 5 * time.Minute,
		MaxConnIdleTime: 5 * time.Minute,
		HealthCheck:     30 * time.Second,
	}
}

// openPoolForTest opens a Connection like the server does, and skips the
// test when there is no database.
func openPoolForTest(t *testing.T, minConnections int32) *Connection {
	t.Helper()

	if testing.Short() {
		t.Skip("DB-backed test skipped in -short mode")
	}
	conn, err := NewConnection(poolTestConfig(minConnections))
	if err != nil {
		t.Skipf("database unreachable: %v", err)
	}
	return conn
}

// TestRegisterConnectionTypes_NeverSucceedsWhenInterrupted covers the hook
// that runs on every new pooled connection. When its type-registration query
// is cut off, pgx closes the connection. Reporting success anyway would make
// pgxpool publish a closed connection, and the next caller to acquire it
// fails with "conn closed" before touching the database.
func TestRegisterConnectionTypes_NeverSucceedsWhenInterrupted(t *testing.T) {
	db := openPoolForTest(t, 0)
	t.Cleanup(db.Close)

	raw, err := pgx.Connect(context.Background(), db.config.RuntimeConnectionString())
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	err = registerConnectionTypes(ctx, raw)
	_ = raw.Close(context.Background())

	require.Error(t, err, "a connection whose setup was cut off must not be reported as ready")
}

// TestNewConnection_NeverHandsOutAClosedConnection is the regression guard
// for the DB-backed CI job's "conn closed" failures. A pool opens its minimum
// connections in the background. They were opened on a context that ended as
// soon as NewConnection returned, so a connection still setting itself up was
// cut off, and the pool then handed out the closed connection.
func TestNewConnection_NeverHandsOutAClosedConnection(t *testing.T) {
	// The window is a race, so the setup is repeated to give it a chance.
	for i := 0; i < 40; i++ {
		db := openPoolForTest(t, 2)

		acquired := make([]*pgxpool.Conn, 0, 3)
		for j := 0; j < 3; j++ {
			conn, err := db.Pool().Acquire(context.Background())
			require.NoError(t, err)
			acquired = append(acquired, conn)
		}
		for _, conn := range acquired {
			assert.False(t, conn.Conn().IsClosed(),
				"iteration %d: the pool handed out a closed connection", i)
			conn.Release()
		}
		db.Close()
	}
}
