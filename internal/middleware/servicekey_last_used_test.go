package middleware

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/nimbleflux/fluxbase/internal/database"
)

// lastUsedStub stands in for the background last_used_at write and counts the
// writes every key receives.
type lastUsedStub struct {
	mu     sync.Mutex
	counts map[string]int
	fail   atomic.Bool
}

func (s *lastUsedStub) Counts() map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]int, len(s.counts))
	for key, n := range s.counts {
		out[key] = n
	}
	return out
}

// stubLastUsedWrite swaps the service-key throttle for a fresh one and the
// background write for a counting stub, restoring both when the test ends.
func stubLastUsedWrite(t *testing.T) *lastUsedStub {
	t.Helper()
	stub := &lastUsedStub{counts: map[string]int{}}
	origThrottle, origWrite := serviceKeyLastUsed, writeServiceKeyLastUsed
	t.Cleanup(func() { serviceKeyLastUsed, writeServiceKeyLastUsed = origThrottle, origWrite })
	serviceKeyLastUsed = database.NewWriteThrottle(database.LastUsedWriteInterval)
	writeServiceKeyLastUsed = func(_ context.Context, _ *pgxpool.Pool, table, keyID string) error {
		stub.mu.Lock()
		defer stub.mu.Unlock()
		stub.counts[table+":"+keyID]++
		if stub.fail.Load() {
			return errors.New("database is unavailable")
		}
		return nil
	}
	return stub
}

// runWithLastUsedUpdate calls updateLastUsedAt once per request, with the given key.
func runWithLastUsedUpdate(t *testing.T, db *pgxpool.Pool, info *serviceKeyInfo, requests int) {
	t.Helper()
	app := fiber.New()
	app.Post("/touch", func(c fiber.Ctx) error {
		updateLastUsedAt(c, db, info)
		return c.SendStatus(fiber.StatusNoContent)
	})
	for range requests {
		resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/touch", nil))
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
	}
}

// settleLastUsed lets writes that were already spawned run before the caller
// counts them: after the last request returned, no further write can start.
func settleLastUsed() {
	time.Sleep(50 * time.Millisecond)
}

func TestUpdateLastUsedAt_WritesOncePerKeyPerInterval(t *testing.T) {
	stub := stubLastUsedWrite(t)
	authKey := &serviceKeyInfo{keyID: "key-1", lookupTable: "auth"}
	platformKey := &serviceKeyInfo{keyID: "key-1", lookupTable: "platform"}
	otherKey := &serviceKeyInfo{keyID: "key-2", lookupTable: "auth"}

	runWithLastUsedUpdate(t, nil, authKey, 20)
	runWithLastUsedUpdate(t, nil, platformKey, 20)
	runWithLastUsedUpdate(t, nil, otherKey, 20)
	settleLastUsed()

	// The table is part of the key: the same ID in the other table is another key.
	assert.Equal(t, map[string]int{
		"auth.service_keys:key-1":     1,
		"platform.service_keys:key-1": 1,
		"auth.service_keys:key-2":     1,
	}, stub.Counts(), "one write per key per interval, however hot the key")
}

func TestUpdateLastUsedAt_RetriesAFailedWriteOnTheNextRequest(t *testing.T) {
	stub := stubLastUsedWrite(t)
	stub.fail.Store(true)
	info := &serviceKeyInfo{keyID: "key-1", lookupTable: "auth"}
	const key = "auth.service_keys:key-1"

	runWithLastUsedUpdate(t, nil, info, 1)
	assert.Eventually(t, func() bool { return stub.Counts()[key] == 1 }, 5*time.Second, time.Millisecond,
		"the due write runs")
	assert.Eventually(t, func() bool {
		due := serviceKeyLastUsed.Allow(key)
		serviceKeyLastUsed.Forget(key)
		return due
	}, 5*time.Second, time.Millisecond, "a failed write must not count as recorded")

	stub.fail.Store(false)
	runWithLastUsedUpdate(t, nil, info, 1)
	assert.Eventually(t, func() bool { return stub.Counts()[key] == 2 }, 5*time.Second, time.Millisecond,
		"the next request retries the failed write")

	runWithLastUsedUpdate(t, nil, info, 5)
	settleLastUsed()
	assert.Equal(t, 2, stub.Counts()[key], "a succeeded write stops further writes in the interval")
}

// middlewareTestPool opens the pool the DB-backed middleware tests use. The
// address is fixed at localhost:5432 like the rest of the package's tests.
func middlewareTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	if testing.Short() {
		t.Skip("Skipping DB-backed middleware test in short mode")
	}
	host := os.Getenv("FLUXBASE_DATABASE_HOST")
	if host == "" {
		host = os.Getenv("DB_HOST")
	}
	if host == "" {
		host = "localhost"
	}
	user := os.Getenv("FLUXBASE_DATABASE_USER")
	if user == "" {
		user = "fluxbase_app"
	}
	password := os.Getenv("FLUXBASE_DATABASE_PASSWORD")
	if password == "" {
		password = "fluxbase_app_password"
	}
	name := os.Getenv("FLUXBASE_TEST_DATABASE")
	if name == "" {
		name = "fluxbase"
	}

	cfg, err := pgxpool.ParseConfig("postgres://" + user + ":" + password + "@" + host + ":5432/" + name + "?sslmode=disable")
	require.NoError(t, err)
	cfg.MinConns = 0
	cfg.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := pool.Ping(ctx); err != nil {
		t.Skipf("test database is not reachable: %v", err)
	}
	return pool
}

func TestMigrationsValidateServiceKeyWithScope_PersistsLastUsedOncePerInterval(t *testing.T) {
	pool := middlewareTestPool(t)
	origThrottle := serviceKeyLastUsed
	t.Cleanup(func() { serviceKeyLastUsed = origThrottle })
	serviceKeyLastUsed = database.NewWriteThrottle(database.LastUsedWriteInterval)

	// A legacy sk_ key with the scope the migrations API requires.
	secret := "sk_" + "last-used-throttle-test-0001"
	hash, err := bcrypt.GenerateFromPassword([]byte(secret), bcrypt.MinCost)
	require.NoError(t, err)
	prefix := secret[:16]
	ctx := context.Background()
	_, err = pool.Exec(ctx, `INSERT INTO auth.service_keys (name, key_hash, key_prefix, scopes) VALUES ($1, $2, $3, $4)`,
		"test-last-used-throttle", string(hash), prefix, []string{"migrations:write"})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM auth.service_keys WHERE key_prefix = $1`, prefix) })

	app := fiber.New()
	app.Post("/check", func(c fiber.Ctx) error {
		if !migrationsValidateServiceKeyWithScope(c, pool, secret, "migrations:write") {
			return c.SendStatus(fiber.StatusUnauthorized)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
	use := func() {
		resp, err := app.Test(httptest.NewRequest(http.MethodPost, "/check", nil))
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, fiber.StatusNoContent, resp.StatusCode)
	}
	lastUsed := func() *time.Time {
		var at *time.Time
		require.NoError(t, pool.QueryRow(ctx, `SELECT last_used_at FROM auth.service_keys WHERE key_prefix = $1`, prefix).Scan(&at))
		return at
	}

	use()
	require.Eventually(t, func() bool { return lastUsed() != nil }, 5*time.Second, 10*time.Millisecond,
		"the first use is persisted")

	// A recognisable value: a second write in the same interval would replace it.
	stale := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err = pool.Exec(ctx, `UPDATE auth.service_keys SET last_used_at = $1 WHERE key_prefix = $2`, stale, prefix)
	require.NoError(t, err)

	use()
	settleLastUsed()

	require.NotNil(t, lastUsed())
	assert.True(t, lastUsed().Equal(stale), "a second use inside the interval is not written")
}
