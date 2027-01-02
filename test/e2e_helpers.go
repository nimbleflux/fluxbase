//go:build integration && !no_e2e

// Package test provides testing utilities and helpers for Fluxbase e2e tests.
//
// The build tag excludes this file when the 'no_e2e' build tag is set (used by
// database and branching packages to avoid import cycles).
//
// # Test Contexts
//
// Two test contexts are available, each using a different database user:
//
//   - NewTestContext: Uses fluxbase_app user WITH BYPASSRLS privilege (RLS policies are NOT enforced)
//   - NewRLSTestContext: Uses fluxbase_rls_test user WITHOUT BYPASSRLS privilege (RLS policies ARE enforced)
//
// Using the correct context is critical for test correctness. Use NewRLSTestContext ONLY when explicitly
// testing Row-Level Security policies. For all other tests, use NewTestContext.
//
// # Helper Method Categories
//
// Context Creation:
//   - NewTestContext() - Standard context (with BYPASSRLS)
//   - NewRLSTestContext() - RLS testing context (no BYPASSRLS)
//
// User Management:
//   - CreateTestUser() - Create regular app user
//   - CreateDashboardAdminUser() - Create platform admin user
//
// Authentication:
//   - CreateClientKey() - Create client key (respects RLS)
//   - CreateServiceKey() - Create service key (bypasses RLS!)
//   - GenerateAnonKey() - Generate anonymous JWT token
//   - GetAuthToken() - Sign in and get JWT
//   - GetDashboardAuthToken() - Admin sign in
//
// Database Operations:
//   - ExecuteSQL() - Execute as fluxbase_app
//   - ExecuteSQLAsSuperuser() - Execute as postgres superuser
//   - QuerySQL() - Query as fluxbase_app
//   - QuerySQLAsSuperuser() - Query as postgres superuser
//   - QuerySQLAsRLSUser() - Query as fluxbase_rls_test with RLS enforced
//
// Email Testing:
//   - GetMailHogEmails() - Get all emails
//   - ClearMailHogEmails() - Clear all emails
//   - WaitForEmail() - Wait for specific email with timeout
//
// Schema Management:
//   - EnsureAuthSchema() - Ensure auth tables exist
//   - EnsureStorageSchema() - Ensure storage tables exist
//   - EnsureFunctionsSchema() - Ensure functions tables exist
//
// Utilities:
//   - WaitForCondition() - Poll until condition met or timeout
//   - CleanupStorageFiles() - Clean storage bucket
//   - CleanDatabase() - Truncate all tables
package test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/joho/godotenv"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"

	"github.com/nimbleflux/fluxbase/internal/api"
	"github.com/nimbleflux/fluxbase/internal/auth"
	"github.com/nimbleflux/fluxbase/internal/config"
	"github.com/nimbleflux/fluxbase/internal/database"
	"github.com/nimbleflux/fluxbase/internal/middleware"
	"github.com/nimbleflux/fluxbase/internal/pubsub"
	"github.com/nimbleflux/fluxbase/internal/ratelimit"
)

const (
	// defaultDBRetryAttempts is the number of times to retry database connection
	defaultDBRetryAttempts = 5
	// defaultDBHealthTimeout is the timeout for database health checks
	defaultDBHealthTimeout = 10 * time.Second
)

func init() {
	// Set test mode environment variable to disable GC goroutines in middleware
	// This prevents goroutine leaks in tests from Fiber's memory storage
	_ = os.Setenv("FLUXBASE_TEST_MODE", "1")
}

// connectTestDatabaseWithRetry attempts to connect to the test database with exponential backoff.
// This mirrors the retry logic used in the main application (cmd/fluxbase/main.go) to handle
// race conditions where the database container is running but not yet accepting connections.
func connectTestDatabaseWithRetry(cfg config.DatabaseConfig, maxAttempts int) (*database.Connection, error) {
	var db *database.Connection
	var err error

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		log.Debug().
			Int("attempt", attempt).
			Int("max_attempts", maxAttempts).
			Str("host", cfg.Host).
			Int("port", cfg.Port).
			Msg("Attempting to connect to test database...")

		db, err = database.NewConnection(cfg)
		if err == nil {
			// Connection successful, now verify health
			ctx, cancel := context.WithTimeout(context.Background(), defaultDBHealthTimeout)
			healthErr := db.Health(ctx)
			cancel()

			if healthErr == nil {
				log.Debug().Msg("Test database connection and health check successful")
				return db, nil
			}

			// Health check failed, close connection and retry
			db.Close()
			err = healthErr
		}

		// If this was the last attempt, return the error
		if attempt >= maxAttempts {
			break
		}

		// Calculate exponential backoff (1s, 2s, 4s, 8s, 16s)
		backoff := time.Duration(math.Pow(2, float64(attempt-1))) * time.Second
		log.Debug().
			Err(err).
			Int("attempt", attempt).
			Dur("retry_in", backoff).
			Msg("Test database connection failed, retrying...")
		time.Sleep(backoff)
	}

	return nil, fmt.Errorf("failed to connect to test database after %d attempts: %w", maxAttempts, err)
}

// E2ETestEmailPrefix is the prefix used for all e2e test emails.
// This allows easy identification and cleanup of test accounts.
const E2ETestEmailPrefix = "e2e-test-"

// E2ETestEmail generates a unique email address for e2e tests.
// The email uses a prefix that makes it easy to identify and clean up test accounts.
// Format: e2e-test-{uuid8}@example.com
func E2ETestEmail() string {
	return fmt.Sprintf("%s%s@example.com", E2ETestEmailPrefix, uuid.New().String()[:8])
}

// E2ETestEmailWithSuffix generates a unique email address with a descriptive suffix.
// Format: e2e-test-{suffix}-{uuid8}@example.com
func E2ETestEmailWithSuffix(suffix string) string {
	return fmt.Sprintf("%s%s-%s@example.com", E2ETestEmailPrefix, suffix, uuid.New().String()[:8])
}

// TestContext holds all testing dependencies including database connection,
// API server, Fiber app, and configuration.
//
// Always close the context with defer tc.Close() to ensure proper cleanup.
type TestContext struct {
	DB                *database.Connection
	Server            *api.Server
	App               *fiber.App
	Config            *config.Config
	T                 *testing.T
	isShared          bool          // True if this is the shared test context (don't close DB)
	superuserPool     *pgxpool.Pool // Pooled connection as postgres superuser
	rlsPool           *pgxpool.Pool // Pooled connection as fluxbase_rls_test user
	defaultTenant     string        // Cached default tenant ID for X-FB-Tenant header
	defaultTenantOnce sync.Once     // Guards defaultTenant initialization
}

// NewTestContext creates a test context using the fluxbase_app database user.
//
// Database User: fluxbase_app
// Privilege: Has BYPASSRLS (Row-Level Security policies are NOT enforced)
//
// Use this context for:
//   - General REST API testing
//   - Authentication flows
//   - Storage operations
//   - Any test where RLS should be bypassed
//
// Do NOT use for:
//   - Testing RLS policies (use NewRLSTestContext instead)
//
// Example:
//
//	func TestRESTAPI(t *testing.T) {
//	    tc := test.NewTestContext(t)
//	    defer tc.Close()
//
//	    resp := tc.NewRequest("GET", "/api/v1/tables/products").
//	        WithClientKey(tc.CreateClientKey("test", nil)).
//	        Send().
//	        AssertStatus(fiber.StatusOK)
//	}
//
// newTestContextInternal creates a test context WITHOUT checking shared context.
// This is used internally by InitSharedTestContext to avoid deadlock.
// It should NOT be called directly - use NewTestContext() or InitSharedTestContext() instead.
func newTestContextInternal(t *testing.T, cfg *config.Config) *TestContext {
	// Initialize logger level based on debug configuration
	// This must be done before any logging to ensure proper output level
	initTestLogger(cfg)

	// Log the database user being used for debugging
	log.Info().
		Str("db_user", cfg.Database.User).
		Str("db_admin_user", cfg.Database.AdminUser).
		Str("db_host", cfg.Database.Host).
		Str("db_database", cfg.Database.Database).
		Msg("Test database configuration")

	// Connect to test database with retry logic to handle CI race conditions
	// where the database container may be running but not yet accepting connections
	db, err := connectTestDatabaseWithRetry(cfg.Database, defaultDBRetryAttempts)
	require.NoError(t, err, "Failed to connect to test database after retries")

	// Run migrations BEFORE creating server so REST API can discover tables
	// Note: In CI, migrations are already applied by postgres user during database setup
	// The Migrate() function handles this case gracefully (returns ErrNoChange)
	// Skip migrations entirely to avoid permission issues when CI already ran them
	if os.Getenv("CI") == "" {
		// Only run migrations locally (not in CI)
		err = db.Migrate()
		require.NoError(t, err, "Failed to run migrations")
	}

	// Reset global rate limit store to ensure test isolation
	// This prevents stale data from previous tests affecting rate limiting
	if ratelimit.GlobalStore != nil {
		_ = ratelimit.GlobalStore.Close()
		ratelimit.GlobalStore = nil
	}

	// Reset global pub/sub to ensure test isolation
	// This prevents connection leaks from previous tests
	if pubsub.GlobalPubSub != nil {
		_ = pubsub.GlobalPubSub.Close()
		pubsub.GlobalPubSub = nil
	}

	// Create server (REST API will now see all migrated tables)
	server := api.NewServer(cfg, db, "test")

	tc := &TestContext{
		DB:     db,
		Server: server,
		App:    server.App(),
		Config: cfg,
		T:      t,
	}

	// Seed default system settings for feature flags.
	// Without these, RequireFeatureEnabled middleware returns 503 FEATURE_DISABLED.
	tc.EnsureSystemSettings()

	return tc
}

func NewTestContext(t *testing.T) *TestContext {
	// Use shared context to avoid creating multiple connection pools
	// If shared context is not initialized, fall back to creating a new one
	if IsSharedTestContextInitialized() {
		tc := GetSharedTestContext(t)
		// Reset global state at the beginning of each test (except the first)
		// This is done in GetSharedTestContext after the first call
		return tc
	}

	// Fallback: Create a new context if shared context is not initialized
	// This maintains backward compatibility with code that doesn't use TestMain
	cfg := GetTestConfig()
	return newTestContextInternal(t, cfg)
}

// NewRLSTestContext creates a test context using the fluxbase_rls_test database user.
//
// Database User: fluxbase_rls_test
// Privilege: Does NOT have BYPASSRLS (Row-Level Security policies ARE enforced)
//
// Use this context ONLY for:
//   - Testing RLS policies
//   - Verifying data isolation between users
//   - Testing security boundaries
//
// Do NOT use for:
//   - General API testing (use NewTestContext instead)
//   - Any test where RLS should be bypassed
//
// Example:
//
//	func TestRLSUserIsolation(t *testing.T) {
//	    tc := test.NewRLSTestContext(t)  // RLS policies will be enforced
//	    defer tc.Close()
//
//	    user1ID, token1 := tc.CreateTestUser("user1@example.com", "password123")
//	    user2ID, token2 := tc.CreateTestUser("user2@example.com", "password123")
//
//	    // Create task as user1
//	    tc.NewRequest("POST", "/api/v1/tables/tasks").
//	        WithAuth(token1).
//	        WithBody(map[string]interface{}{"title": "User 1 Task", "user_id": user1ID}).
//	        Send().
//	        AssertStatus(fiber.StatusCreated)
//
//	    // User2 should NOT see user1's task
//	    resp := tc.NewRequest("GET", "/api/v1/tables/tasks").
//	        WithAuth(token2).
//	        Send().
//	        AssertStatus(fiber.StatusOK)
//
//	    var tasks []map[string]interface{}
//	    resp.JSON(&tasks)
//	    require.Len(t, tasks, 0, "User 2 should not see User 1's private tasks")
//	}
func NewRLSTestContext(t *testing.T) *TestContext {
	// Always use shared RLS context to avoid creating multiple connection pools
	// GetSharedRLSTestContext internally uses sync.Once for thread-safe initialization
	// This eliminates the race condition that occurred with the check-then-fallback pattern
	tc := GetSharedRLSTestContext(t)

	// Reset RLS-specific state at the beginning of each test
	ResetRLSTestState(tc)

	return tc
}

var (
	// sharedTestContext protects the shared test context during concurrent access
	sharedTestContext          *TestContext
	sharedTestContextMu        sync.RWMutex
	sharedTestContextCallCount int // Track number of calls to reset state appropriately
)

var (
	// sharedRLSTestContext protects the shared RLS test context during concurrent access
	// RLS tests use fluxbase_rls_test user (without BYPASSRLS privilege) to test RLS policies
	sharedRLSTestContext          *TestContext
	sharedRLSTestContextOnce      sync.Once
	sharedRLSTestContextCallCount int   // Track number of calls to reset state appropriately
	sharedRLSTestContextInitErr   error // Store initialization error to propagate to callers
)

// InitSharedTestContext initializes the shared test context.
// This should be called from TestMain before running tests.
//
// IMPORTANT: Tests should NOT call Close() on the shared context.
// The context will be cleaned up by TestMain during package teardown.
//
// Example:
//
//	func TestMain(m *testing.M) {
//	    test.InitSharedTestContext()
//	    code := m.Run()
//	    test.CleanupSharedTestContext()
//	    os.Exit(code)
//	}
func InitSharedTestContext() {
	sharedTestContextMu.Lock()
	defer sharedTestContextMu.Unlock()

	if sharedTestContext != nil {
		return // Already initialized
	}

	// Create a minimal test.T for initialization
	t := &testing.T{}

	// Create context directly using internal function to avoid deadlock
	// (NewTestContext would call IsSharedTestContextInitialized which would deadlock)
	cfg := GetTestConfig()
	sharedTestContext = newTestContextInternal(t, cfg)
	sharedTestContext.isShared = true // Mark as shared context
}

// CleanupSharedTestContext closes and cleans up the shared test context.
// This should be called from TestMain after running all tests.
//
// Example:
//
//	func TestMain(m *testing.M) {
//	    test.InitSharedTestContext()
//	    code := m.Run()
//	    test.CleanupSharedTestContext()
//	    os.Exit(code)
//	}
func CleanupSharedTestContext() {
	sharedTestContextMu.Lock()
	defer sharedTestContextMu.Unlock()

	if sharedTestContext != nil {
		sharedTestContext.Close()
		sharedTestContext = nil
	}
}

// GetSharedTestContext returns the shared test context for the package.
// This reuses a single database connection across all tests in the package.
//
// IMPORTANT: Tests should NOT call Close() on the returned context.
//
// Example:
//
//	func TestSomething(t *testing.T) {
//	    tc := test.GetSharedTestContext(t)
//	    // NO defer tc.Close() - shared connection
//	    // ... test code ...
//	}
func GetSharedTestContext(t *testing.T) *TestContext {
	sharedTestContextMu.Lock()
	defer sharedTestContextMu.Unlock()

	if sharedTestContext == nil {
		panic("shared test context not initialized. Call InitSharedTestContext first.")
	}

	// Reset global state on each call after the first to prevent cross-test interference
	// This handles rate limiting, pub/sub, and other global singletons
	if sharedTestContextCallCount > 0 {
		ResetGlobalTestState()
	}
	sharedTestContextCallCount++

	// Update the T field with the current test for proper error reporting
	sharedTestContext.T = t
	return sharedTestContext
}

// IsSharedTestContextInitialized returns true if the shared test context has been initialized.
func IsSharedTestContextInitialized() bool {
	sharedTestContextMu.RLock()
	defer sharedTestContextMu.RUnlock()
	return sharedTestContext != nil
}

// GetSharedTestContextUnsafe returns the shared test context without requiring testing.T.
// This is unsafe because it bypasses the test reset logic and should only be used
// from TestMain or other initialization code, not from individual tests.
func GetSharedTestContextUnsafe() *TestContext {
	sharedTestContextMu.RLock()
	defer sharedTestContextMu.RUnlock()
	return sharedTestContext
}

// ResetGlobalTestState resets global singleton state between tests.
//
// This prevents rate limiting and other cross-test interference while keeping
// the shared database connection intact. This is useful for integration tests
// that share a single connection across multiple tests.
func ResetGlobalTestState() {
	// Reset global rate limit store to prevent rate limit accumulation
	if ratelimit.GlobalStore != nil {
		log.Debug().Msg("ResetGlobalTestState: Closing global rate limit store")
		_ = ratelimit.GlobalStore.Close()
		ratelimit.GlobalStore = nil
	} else {
		log.Debug().Msg("ResetGlobalTestState: Global rate limit store is nil")
	}

	// Reset global pub/sub reference but DON'T close it
	// The server manages the pubsub lifecycle and will close it on shutdown
	// Closing it here causes double-close issues with listener pools
	if pubsub.GlobalPubSub != nil {
		log.Debug().Msg("ResetGlobalTestState: Clearing global pub/sub reference (server manages lifecycle)")
		pubsub.GlobalPubSub = nil
	} else {
		log.Debug().Msg("ResetGlobalTestState: Global pub/sub is nil")
	}
}

// InitSharedRLSTestContext initializes the shared RLS test context.
// This should be called from TestMain before running RLS tests.
//
// IMPORTANT: Tests should NOT call Close() on the shared context.
// The context will be cleaned up by TestMain during package teardown.
//
// The RLS test context uses fluxbase_rls_test user (without BYPASSRLS privilege)
// to properly test Row-Level Security policies.
//
// Example:
//
//	func TestMain(m *testing.M) {
//	    test.InitSharedRLSTestContext(&testing.T{})
//	    code := m.Run()
//	    test.CleanupSharedRLSTestContext()
//	    os.Exit(code)
//	}
func InitSharedRLSTestContext(t *testing.T) {
	sharedRLSTestContextOnce.Do(func() {
		defer func() {
			// Catch any panic during initialization and store as error
			if r := recover(); r != nil {
				sharedRLSTestContextInitErr = fmt.Errorf("panic during RLS context initialization: %v", r)
				log.Error().Interface("panic", r).Msg("Shared RLS test context initialization failed")
			}
		}()

		cfg := GetTestConfig()

		// Override database user to use RLS test user (without BYPASSRLS privilege)
		// NOTE: Do NOT override AdminUser - migrations need postgres superuser
		cfg.Database.User = "fluxbase_rls_test"
		cfg.Database.Password = "fluxbase_rls_test_password"

		// Log the database user being used for debugging
		log.Info().
			Str("db_user", cfg.Database.User).
			Str("db_admin_user", cfg.Database.AdminUser).
			Msg("Initializing shared RLS test context (user without BYPASSRLS)")

		// Create context directly using internal function
		sharedRLSTestContext = newTestContextInternal(t, cfg)
		sharedRLSTestContext.isShared = true // Mark as shared context
	})
}

// CleanupSharedRLSTestContext closes and cleans up the shared RLS test context.
// This should be called from TestMain after running all RLS tests.
//
// Example:
//
//	func TestMain(m *testing.M) {
//	    test.InitSharedRLSTestContext(&testing.T{})
//	    code := m.Run()
//	    test.CleanupSharedRLSTestContext()
//	    os.Exit(code)
//	}
func CleanupSharedRLSTestContext() {
	if sharedRLSTestContext != nil {
		sharedRLSTestContext.Close()
		sharedRLSTestContext = nil
	}
}

// GetSharedRLSTestContext returns the shared RLS test context.
// This reuses a single database connection across all RLS tests.
//
// IMPORTANT: Tests should NOT call Close() on the returned context.
//
// Example:
//
//	func TestRLS(t *testing.T) {
//	    tc := test.GetSharedRLSTestContext(t)
//	    // NO defer tc.Close() - shared connection
//	    test.ResetRLSTestState(tc) // Reset RLS-specific state
//	    // ... test code ...
//	}
func GetSharedRLSTestContext(t *testing.T) *TestContext {
	if sharedRLSTestContext == nil {
		InitSharedRLSTestContext(t)
	}

	// Check if initialization failed
	if sharedRLSTestContextInitErr != nil {
		t.Fatalf("Shared RLS test context initialization failed: %v", sharedRLSTestContextInitErr)
	}

	// Reset global state on each call after the first to prevent cross-test interference
	if sharedRLSTestContextCallCount > 0 {
		ResetGlobalTestState()
	}
	sharedRLSTestContextCallCount++

	// Update the T field with the current test for proper error reporting
	sharedRLSTestContext.T = t
	return sharedRLSTestContext
}

// IsSharedRLSTestContextInitialized returns true if the shared RLS test context has been initialized.
func IsSharedRLSTestContextInitialized() bool {
	return sharedRLSTestContext != nil
}

// ResetRLSTestState resets RLS-specific state between tests.
// This cleans up test data from previous RLS tests to prevent cross-test interference.
//
// IMPORTANT: This should be called at the start of each RLS test that uses the shared context.
//
// Example:
//
//	func TestStorageRLS_Something(t *testing.T) {
//	    tc := test.GetSharedRLSTestContext(t)
//	    test.ResetRLSTestState(tc)
//	    // ... test code ...
//	}
func ResetRLSTestState(tc *TestContext) {
	// Clean up test data from previous RLS test
	tc.ExecuteSQLAsSuperuser(`
		-- Delete test users (only e2e-test- and test- prefixes, not integration test users)
		DELETE FROM auth.users WHERE email LIKE 'e2e-test-%' OR email LIKE 'test-%@example.com' OR email LIKE 'test-%@test.com';

		-- Delete ALL storage objects (safe since this is a test database)
		DELETE FROM storage.objects;

		-- Delete ALL buckets (safe since this is a test database)
		DELETE FROM storage.buckets;

		-- Reset any RLS-specific settings
		DELETE FROM app.settings WHERE category = 'rls_test';
	`)
}

// Close cleans up test context resources
func (tc *TestContext) Close() {
	// For shared test context, only reset global state
	// Don't shut down server, close pubsub, or close database
	// These are managed by the shared context lifecycle in CleanupSharedTestContext()
	if tc.isShared {
		ResetGlobalTestState()
		return
	}

	// For non-shared contexts: check if shared context exists
	// If shared context exists, don't reset globals as they're managed by the shared context
	sharedExists := IsSharedTestContextInitialized()

	// Shutdown the server first to stop all background goroutines
	// The server now owns its rate limiter and pub/sub (not globals), so we can use Shutdown()
	if tc.Server != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tc.Server.Shutdown(ctx)
		time.Sleep(50 * time.Millisecond)
	}

	// Only reset global state if no shared context exists
	// This prevents clearing globals that the shared context relies on
	if !sharedExists {
		ResetGlobalTestState()

		// Close global pub/sub after test to prevent connection leaks
		// The PostgreSQL pub/sub holds a connection for LISTEN/NOTIFY
		if pubsub.GlobalPubSub != nil {
			_ = pubsub.GlobalPubSub.Close()
			pubsub.GlobalPubSub = nil
		}

		// Close pooled superuser and RLS connections
		if tc.superuserPool != nil {
			tc.superuserPool.Close()
			tc.superuserPool = nil
		}
		if tc.rlsPool != nil {
			tc.rlsPool.Close()
			tc.rlsPool = nil
		}

		// Then close the database connection
		if tc.DB != nil {
			tc.DB.Close()
		}
	}
}

// TestContextTx wraps a TestContext with a transaction for direct database queries.
//
// IMPORTANT: This provides transaction isolation ONLY for direct database queries
// made through txCtx.DB.Exec(), txCtx.DB.Query(), etc. HTTP requests made through
// the server (txCtx.NewRequest(), etc.) do NOT use this transaction because the
// server has its own connection pool.
//
// For HTTP API testing with transaction isolation, the server would need to use
// a connection that's bound to the test's transaction, which requires additional
// architecture changes.
//
// Use TestContextTx for:
//   - Direct database queries that need transaction isolation
//   - Testing database logic without affecting other tests
//   - Performance benchmarks (rollback is faster than truncate)
//
// Do NOT use TestContextTx for:
//   - HTTP API testing (use regular TestContext instead)
//   - Any test that makes requests through the server
type TestContextTx struct {
	*TestContext
	tx         pgx.Tx
	ctx        context.Context
	closed     bool
	testServer *api.Server // Test-mode server that uses the transaction
}

// BeginTestTx creates a new test context with a transaction.
// The transaction is automatically rolled back when the test completes.
//
// IMPORTANT: This now enables transaction isolation for HTTP API tests!
// HTTP requests made via NewRequest() will use the transaction.
//
// Usage:
//
//	func TestUserCreation(t *testing.T) {
//	    txCtx := test.BeginTestTx(t)
//	    defer txCtx.Close()
//
//	    resp := txCtx.NewRequest("POST", "/api/v1/auth/signup").
//	        WithBody(map[string]string{"email": "test@example.com"}).
//	        Send()
//
//	    assert.Equal(t, 201, resp.Status())
//	    // Transaction automatically rolled back - no cleanup needed!
//	}
func BeginTestTx(t *testing.T) *TestContextTx {
	t.Helper()

	// Get or create shared test context
	tc := GetSharedTestContext(t)

	// Begin transaction
	ctx := context.Background()
	tx, err := tc.DB.BeginTx(ctx)
	require.NoError(t, err, "Failed to begin test transaction")

	// Create a test server and inject the transaction via middleware
	testServer := api.NewServer(tc.Config, tc.DB, "dev")
	testServer.App().Use(middleware.TestTransactionMiddleware(tx))

	return &TestContextTx{
		TestContext: tc,
		tx:          tx,
		ctx:         ctx,
		closed:      false,
		testServer:  testServer, // Store the test server
	}
}

// Rollback rolls back the test transaction.
// This is called automatically by Close(), but can be called explicitly if needed.
func (tct *TestContextTx) Rollback() {
	if tct.closed {
		return
	}

	tct.closed = true
	_ = tct.tx.Rollback(tct.ctx)
}

// Commit commits the test transaction.
// This is rarely used in tests - most tests should rely on automatic rollback.
// Use this only when testing transaction commit behavior itself.
func (tct *TestContextTx) Commit() error {
	if tct.closed {
		return errors.New("transaction already closed")
	}

	tct.closed = true
	return tct.tx.Commit(tct.ctx)
}

// Tx returns the underlying pgx.Tx for direct database operations.
// Use this when you need to execute queries directly within the transaction.
func (tct *TestContextTx) Tx() pgx.Tx {
	return tct.tx
}

// Close implements automatic cleanup - rolls back the transaction if not already committed/rolled back,
// and shuts down the test server to clean up background goroutines.
// This should be called via defer at the start of each test:
//
//	defer txCtx.Close()
func (tct *TestContextTx) Close() {
	// First, roll back or commit the transaction
	tct.Rollback()

	// Then, shut down the test server to clean up background goroutines
	// This is critical for tests that create a server - otherwise background
	// goroutines (rate limiter cleanup, pub/sub, webhook, realtime, MCP, etc.)
	// will keep running and prevent the test from completing
	if tct.testServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = tct.testServer.Shutdown(ctx)
	}
}

// NewRequest creates a new HTTP request using the test-mode server.
// This overrides the TestContext.NewRequest method to use the transaction-aware server.
func (tct *TestContextTx) NewRequest(method, path string) *APIRequest {
	// Use the testServer which has the transaction in its testTx field
	return &APIRequest{
		tc:      tct.TestContext, // Reference the base TestContext for other data
		method:  method,
		path:    path,
		headers: make(map[string]string),
		server:  tct.testServer, // Use the test-mode server
	}
}

// =============================================================================
// Test Context with Custom Dependencies
// =============================================================================

// TestContextOptions holds optional test context configuration for dependency injection.
// This allows tests to provide their own rate limiter and pub/sub instances
// instead of using the global singletons.
type TestContextOptions struct {
	RateLimiter ratelimit.Store
	PubSub      pubsub.PubSub
}

// NewTestContextWithOptions creates a test context with custom dependencies.
// Use this when you need test-specific rate limiter or pub/sub instances.
//
// Usage:
//
//	rateLimiter, pubSub := test.NewInMemoryDependencies()
//	tc := test.NewTestContextWithOptions(t, test.TestContextOptions{
//	    RateLimiter: rateLimiter,
//	    PubSub:      pubSub,
//	})
//	defer tc.Close()
func NewTestContextWithOptions(t *testing.T, opts TestContextOptions) *TestContext {
	t.Helper()

	cfg := GetTestConfig()

	// Set dependencies before creating server
	if opts.RateLimiter != nil {
		ratelimit.SetGlobalStore(opts.RateLimiter)
	}
	if opts.PubSub != nil {
		pubsub.GlobalPubSub = opts.PubSub
	}

	return newTestContextInternal(t, cfg)
}

// NewInMemoryDependencies creates test-specific in-memory dependencies.
// Each test gets its own isolated rate limiter and pub/sub.
//
// Returns:
//   - ratelimit.Store: In-memory rate limiter with 10-minute TTL
//   - pubsub.PubSub: Local in-memory pub/sub implementation
func NewInMemoryDependencies() (ratelimit.Store, pubsub.PubSub) {
	// Create fresh in-memory rate limiter for this test
	rateLimiter := ratelimit.NewMemoryStore(10 * time.Minute)

	// Create fresh local pub/sub for this test
	ps := pubsub.NewLocalPubSub()

	return rateLimiter, ps
}

// CleanDatabase truncates all tables in the test database
func (tc *TestContext) CleanDatabase() {
	ctx := context.Background()

	// Get all tables
	tables, err := tc.DB.Inspector().GetAllTables(ctx, "public")
	require.NoError(tc.T, err)

	// Truncate each table
	for _, table := range tables {
		_, err := tc.DB.Exec(ctx, fmt.Sprintf("TRUNCATE TABLE %s CASCADE", table.Name))
		require.NoError(tc.T, err)
	}

	// Also truncate logging.entries table if it exists
	// This cleans up log entries created during tests
	_, err = tc.DB.Exec(ctx, "TRUNCATE TABLE logging.entries CASCADE")
	// Don't fail if logging schema doesn't exist yet (e.g., during setup)
	if err != nil && !strings.Contains(err.Error(), "schema") {
		require.NoError(tc.T, err)
	}
}

// CleanupE2ETestUsers removes all users created by e2e tests.
// This identifies test accounts by looking for emails with the e2e-test- prefix.
func (tc *TestContext) CleanupE2ETestUsers() {
	ctx := context.Background()

	// Delete e2e test users from auth.users (cascade will handle sessions, etc.)
	_, err := tc.DB.Exec(ctx, fmt.Sprintf(
		"DELETE FROM auth.users WHERE email LIKE '%s%%@example.com'",
		E2ETestEmailPrefix,
	))
	if err != nil {
		log.Debug().Err(err).Msg("Failed to cleanup auth.users e2e test users")
	}

	// Delete e2e test users from platform.users
	_, err = tc.DB.Exec(ctx, fmt.Sprintf(
		"DELETE FROM platform.users WHERE email LIKE '%s%%@example.com'",
		E2ETestEmailPrefix,
	))
	if err != nil {
		log.Debug().Err(err).Msg("Failed to cleanup platform.users e2e test users")
	}

	// Clean up legacy test-* prefix emails (narrower than the old %@example.com pattern)
	// Only targets test- prefix used by E2E tests, not integration test emails (itest-*)
	_, _ = tc.DB.Exec(ctx, "DELETE FROM auth.users WHERE email LIKE 'test-%@example.com' OR email LIKE 'test-%@test.com'")
	_, _ = tc.DB.Exec(ctx, "DELETE FROM platform.users WHERE email LIKE 'test-%@example.com' OR email LIKE 'test-%@test.com'")
	_, _ = tc.DB.Exec(ctx, "DELETE FROM auth.magic_links WHERE email LIKE 'test-%@example.com' OR email LIKE 'test-%@test.com'")
}

// CleanupE2ETestUsersGlobal is a standalone function to clean up e2e test users.
// Use this in TestMain before running tests to ensure a clean state.
// It creates its own database connection and doesn't require a TestContext.
func CleanupE2ETestUsersGlobal(cfg *config.Config) {
	ctx := context.Background()

	db, err := database.NewConnection(cfg.Database)
	if err != nil {
		log.Debug().Err(err).Msg("Failed to connect to database for e2e user cleanup")
		return
	}
	defer db.Close()

	// Delete e2e test users from auth.users (cascade will handle sessions, etc.)
	_, err = db.Exec(ctx, "DELETE FROM auth.users WHERE email LIKE 'e2e-test-%@example.com'")
	if err != nil {
		log.Debug().Err(err).Msg("Failed to cleanup auth.users e2e test users")
	}

	// Delete e2e test users from platform.users
	_, err = db.Exec(ctx, "DELETE FROM platform.users WHERE email LIKE 'e2e-test-%@example.com'")
	if err != nil {
		log.Debug().Err(err).Msg("Failed to cleanup platform.users e2e test users")
	}

	// Clean up legacy test-* prefix emails (narrower than the old %@example.com pattern)
	_, _ = db.Exec(ctx, "DELETE FROM auth.users WHERE email LIKE 'test-%@example.com' OR email LIKE 'test-%@test.com'")
	_, _ = db.Exec(ctx, "DELETE FROM platform.users WHERE email LIKE 'test-%@example.com' OR email LIKE 'test-%@test.com'")
	_, _ = db.Exec(ctx, "DELETE FROM auth.magic_links WHERE email LIKE 'test-%@example.com' OR email LIKE 'test-%@test.com'")

	log.Info().Msg("Cleaned up e2e test users")
}

// CreateTestTable creates a table for testing
func (tc *TestContext) CreateTestTable(tableName, schema string) {
	ctx := context.Background()
	_, err := tc.DB.Exec(ctx, schema)
	require.NoError(tc.T, err)
}

// DropTestTable drops a test table
func (tc *TestContext) DropTestTable(tableName string) {
	ctx := context.Background()
	_, err := tc.DB.Exec(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %s CASCADE", tableName))
	require.NoError(tc.T, err)
}

// getEnvOrDefault gets an environment variable or returns a default value
func getEnvOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

// GetTestConfig returns a test configuration
func GetTestConfig() *config.Config {
	// Load .env file if it exists (for local development)
	// Use Overload() to override existing environment variables (e.g., from devcontainer)
	// Ignore errors since .env may not exist in CI
	_ = godotenv.Overload()
	_ = godotenv.Overload("../.env") // Try parent directory for test subdirectories

	// Allow environment variables to override defaults for CI
	dbHost := getEnvOrDefault("FLUXBASE_DATABASE_HOST", "postgres")
	dbUser := getEnvOrDefault("FLUXBASE_DATABASE_USER", "fluxbase_app")
	dbAdminUser := getEnvOrDefault("FLUXBASE_DATABASE_ADMIN_USER", "postgres")
	dbPassword := getEnvOrDefault("FLUXBASE_DATABASE_PASSWORD", "fluxbase_app_password")
	dbAdminPassword := getEnvOrDefault("FLUXBASE_DATABASE_ADMIN_PASSWORD", "postgres")
	// Use FLUXBASE_TEST_DATABASE if set (CI), otherwise always use fluxbase_go_e2e.
	// We intentionally do NOT fall back to FLUXBASE_DATABASE_DATABASE because
	// .env may set it to fluxbase_dev for the running server.
	dbDatabase := getEnvOrDefault("FLUXBASE_TEST_DATABASE", "fluxbase_go_e2e")
	smtpHost := getEnvOrDefault("FLUXBASE_EMAIL_SMTP_HOST", "mailhog")
	s3Endpoint := getEnvOrDefault("FLUXBASE_STORAGE_S3_ENDPOINT", "minio:9000")
	functionsDir := getEnvOrDefault("FLUXBASE_FUNCTIONS_FUNCTIONS_DIR", "")

	return &config.Config{
		Server: config.ServerConfig{
			Address:      ":8081",
			ReadTimeout:  15 * time.Second,
			WriteTimeout: 15 * time.Second,
			IdleTimeout:  60 * time.Second,
			BodyLimit:    10 * 1024 * 1024,
		},
		Database: config.DatabaseConfig{
			Host:            dbHost,
			Port:            5432,
			User:            dbUser,          // Runtime user (configurable via env)
			AdminUser:       dbAdminUser,     // Admin user for migrations (configurable via env)
			Password:        dbPassword,      // Runtime password (configurable via env)
			AdminPassword:   dbAdminPassword, // Admin password (configurable via env)
			Database:        dbDatabase,
			SSLMode:         "disable",
			MaxConnections:  3,                // Minimal pool for sequential E2E tests (PostgreSQL has 400 max connections)
			MinConnections:  0,                // No warm connections — release immediately
			MaxConnLifetime: 2 * time.Minute,  // Shorter lifetime to release connections faster
			MaxConnIdleTime: 30 * time.Second, // Release idle connections quickly
			HealthCheck:     15 * time.Second, // Must be < MaxConnIdleTime
		},
		Auth: config.AuthConfig{
			JWTSecret:        "test-secret-key-for-testing-only",
			JWTExpiry:        15 * time.Minute,
			RefreshExpiry:    7 * 24 * time.Hour,
			PasswordMinLen:   8,
			BcryptCost:       4, // Reduced for test speed (4=~5ms vs 10=~100ms per hash, 20x faster)
			SignupEnabled:    true,
			MagicLinkEnabled: true,
			TOTPIssuer:       "Fluxbase", // Default TOTP issuer for 2FA
		},
		Security: config.SecurityConfig{
			SetupToken:                  "test-setup-token-for-e2e-testing",
			EnableGlobalRateLimit:       false,
			AdminSetupRateLimit:         5, // Low enough to test rate limiting (max 5 attempts)
			AdminSetupRateWindow:        15 * time.Minute,
			AdminLoginRateLimit:         10000, // Increased for parallel test execution
			AdminLoginRateWindow:        1 * time.Minute,
			AuthLoginRateLimit:          10000, // Very high for integration tests
			AuthLoginRateWindow:         15 * time.Minute,
			AuthSignupRateLimit:         10000, // Very high for integration tests
			AuthSignupRateWindow:        15 * time.Minute,
			AuthPasswordResetRateLimit:  10000, // Very high for integration tests
			AuthPasswordResetRateWindow: 15 * time.Minute,
			Auth2FARateLimit:            10000, // Very high for integration tests
			Auth2FARateWindow:           5 * time.Minute,
			AuthRefreshRateLimit:        10000, // Very high for integration tests
			AuthRefreshRateWindow:       1 * time.Minute,
			AuthMagicLinkRateLimit:      10000, // Very high for integration tests
			AuthMagicLinkRateWindow:     15 * time.Minute,
		},
		Realtime: config.RealtimeConfig{
			Enabled:        false, // Disabled for most tests
			MaxConnections: 1000,
		},
		Storage: config.StorageConfig{
			Provider:      "local",
			LocalPath:     "/tmp/fluxbase-test-storage",
			MaxUploadSize: 100 * 1024 * 1024, // 100MB
			S3Endpoint:    s3Endpoint,
			S3AccessKey:   "minioadmin",
			S3SecretKey:   "minioadmin",
			S3Bucket:      "fluxbase-test",
			S3Region:      "us-east-1",
		},
		Email: config.EmailConfig{
			Enabled:     true,
			SMTPHost:    smtpHost,
			SMTPPort:    1025,
			FromAddress: "test@fluxbase.test",
			FromName:    "Fluxbase Test",
		},
		Functions: config.FunctionsConfig{
			Enabled:            true,
			FunctionsDir:       functionsDir,
			AutoLoadOnBoot:     false,
			DefaultTimeout:     30,
			MaxTimeout:         300,
			DefaultMemoryLimit: 128,
			MaxMemoryLimit:     1024,
		},
		Jobs: config.JobsConfig{
			Enabled:                 true,
			JobsDir:                 "",
			AutoLoadOnBoot:          false,
			EmbeddedWorkerCount:     0,
			DefaultMaxDuration:      5 * time.Minute,
			MaxMaxDuration:          1 * time.Hour,
			DefaultProgressTimeout:  5 * time.Minute,
			PollInterval:            1 * time.Second,
			WorkerHeartbeatInterval: 10 * time.Second,
		},
		API: config.APIConfig{
			MaxPageSize:     1000,
			MaxTotalResults: 10000,
			DefaultPageSize: 1000,
		},
		Admin: config.AdminConfig{
			Enabled: true, // Enable admin dashboard for e2e tests
		},
		GraphQL: config.GraphQLConfig{
			Enabled:       true,
			MaxDepth:      10,
			MaxComplexity: 1000,
			Introspection: true,
		},
		Scaling: config.ScalingConfig{
			DisableScheduler: true, // Disable functions/RPC schedulers for tests to avoid connection issues
			DisableRealtime:  true, // Disable realtime listener for tests to avoid connection issues
		},
		MCP: config.MCPConfig{
			Enabled:         true,
			BasePath:        "/mcp",
			SessionTimeout:  30 * time.Minute,
			MaxMessageSize:  10 * 1024 * 1024,
			RateLimitPerMin: 100,
			OAuth: config.MCPOAuthConfig{
				Enabled:            true,
				DCREnabled:         true,
				TokenExpiry:        1 * time.Hour,
				RefreshTokenExpiry: 168 * time.Hour,
			},
		},
		Tenants: config.TenantsConfig{
			Enabled: true,
		},
		Migrations: config.MigrationsConfig{
			Enabled:         true,
			AllowedIPRanges: []string{"0.0.0.0/0"}, // Allow all IPs in tests
		},
		EncryptionKey:      "test-encryption-key-32-bytes!!!!", // Exactly 32 bytes for AES-256
		EncryptionKeyBytes: []byte("test-encryption-key-32-bytes!!!!"),
		Debug:              getTestDebugMode(),
	}
}

// getTestDebugMode returns the debug mode for tests based on environment variable.
// FLUXBASE_LOG_LEVEL=debug enables debug mode, anything else sets info mode.
// Default is info mode for cleaner test output.
func getTestDebugMode() bool {
	logLevel := os.Getenv("FLUXBASE_LOG_LEVEL")
	return logLevel == "debug" || logLevel == "DEBUG"
}

// NewTestContextWithDebug creates a test context with debug mode enabled.
// This is useful for tests that need debug features like private IP webhook URLs.
func NewTestContextWithDebug(t *testing.T) *TestContext {
	cfg := GetTestConfig()
	cfg.Debug = true // Force debug mode on
	return newTestContextInternal(t, cfg)
}

// EnablePrivateIPsForWebhooks enables private IP addresses (like 127.0.0.1) for webhook tests.
// This is needed because httptest.NewServer() uses localhost which is blocked by default.
func (tc *TestContext) EnablePrivateIPsForWebhooks() {
	if tc.Server != nil {
		triggerSvc := tc.Server.Webhook.Trigger
		if triggerSvc != nil {
			triggerSvc.EnablePrivateIPs()
		}
	}
}

// initTestLogger initializes the global zerolog logger with appropriate level.
// This should be called early in test setup to ensure proper log output.
func initTestLogger(cfg *config.Config) {
	// Set global log level based on debug configuration
	if cfg.Debug {
		zerolog.SetGlobalLevel(zerolog.DebugLevel)
	} else {
		zerolog.SetGlobalLevel(zerolog.InfoLevel)
	}
}

// APIRequest is a helper for making HTTP requests to the test server
type APIRequest struct {
	tc      *TestContext
	method  string
	path    string
	body    interface{}
	headers map[string]string
	server  *api.Server // Optional: use specific server instead of tc.Server
}

// NewAPIRequest creates a new API request builder
func (tc *TestContext) NewRequest(method, path string) *APIRequest {
	return &APIRequest{
		tc:      tc,
		method:  method,
		path:    path,
		headers: make(map[string]string),
	}
}

// WithBody sets the request body
func (r *APIRequest) WithBody(body interface{}) *APIRequest {
	r.body = body
	return r
}

// WithHeader sets a request header
func (r *APIRequest) WithHeader(key, value string) *APIRequest {
	r.headers[key] = value
	return r
}

// WithAuth sets the Authorization header with Bearer token (JWT).
//
// This is an alias for WithBearerToken for backward compatibility.
//
// Use for: User authentication with JWT tokens
// RLS: Respects RLS policies for the authenticated user
//
// Example:
//
//	userID, token := tc.CreateTestUser("user@example.com", "password123")
//	resp := tc.NewRequest("GET", "/api/v1/auth/user").
//	    WithAuth(token).
//	    Send()
func (r *APIRequest) WithAuth(token string) *APIRequest {
	return r.WithBearerToken(token)
}

// WithBearerToken sets the Authorization header with a Bearer token (JWT).
//
// Header Set: Authorization: Bearer {token}
// Use for: User authentication with JWT tokens
// RLS: Respects RLS policies for the authenticated user
//
// Example:
//
//	userID, token := tc.CreateTestUser("user@example.com", "password123")
//	resp := tc.NewRequest("GET", "/api/v1/tables/tasks").
//	    WithBearerToken(token).
//	    Send()
func (r *APIRequest) WithBearerToken(token string) *APIRequest {
	r.headers["Authorization"] = "Bearer " + token
	return r
}

// WithClientKey sets the X-Client-Key header for client key authentication.
//
// Header Set: X-Client-Key: {clientKey}
// Use for: Project-level client key authentication
// RLS: Respects RLS policies
//
// Example:
//
//	clientKey := tc.CreateClientKey("My Client Key", []string{"read", "write"})
//	resp := tc.NewRequest("GET", "/api/v1/tables/products").
//	    WithClientKey(clientKey).
//	    Send()
func (r *APIRequest) WithClientKey(clientKey string) *APIRequest {
	r.headers["X-Client-Key"] = clientKey
	return r
}

// WithAPIKey is deprecated. Use WithClientKey instead.
// This method is kept for backwards compatibility.
func (r *APIRequest) WithAPIKey(apiKey string) *APIRequest {
	return r.WithClientKey(apiKey)
}

// WithServiceKey sets the X-Service-Key header for service role authentication.
//
// ⚠️ WARNING: Service keys BYPASS RLS POLICIES!
//
// Header Set: X-Service-Key: {serviceKey}
// Use for: Admin operations, bypassing RLS
// RLS: BYPASSES all RLS policies (full database access)
//
// Only use service keys for:
//   - Administrative operations
//   - System-level tasks
//   - Operations that need to bypass RLS
//
// Example:
//
//	serviceKey := tc.CreateServiceKey("Admin Service Key")
//	resp := tc.NewRequest("DELETE", "/api/v1/admin/users/"+userID).
//	    WithServiceKey(serviceKey).
//	    Send()
func (r *APIRequest) WithServiceKey(serviceKey string) *APIRequest {
	r.headers["X-Service-Key"] = serviceKey
	return r
}

// Unauthenticated explicitly marks this request as unauthenticated by removing all auth headers.
//
// Use for:
//   - Testing authentication failures
//   - Testing public endpoints
//   - Making intent explicit in tests
//
// Note: This is the default behavior, but using this method makes test intent clearer.
//
// Example:
//
//	resp := tc.NewRequest("GET", "/api/v1/auth/user").
//	    Unauthenticated().
//	    Send().
//	    AssertStatus(fiber.StatusUnauthorized)
func (r *APIRequest) Unauthenticated() *APIRequest {
	// Remove any authentication headers that may have been set
	delete(r.headers, "Authorization")
	delete(r.headers, "X-Client-Key")
	delete(r.headers, "X-Service-Key")
	return r
}

// WithDefaultTenant sets the X-FB-Tenant header to the default tenant ID.
// Use this when you need to explicitly target the default tenant (e.g., multi-tenant tests).
//
// Example:
//
//	resp := tc.NewRequest("GET", "/api/v1/admin/schemas").
//	    WithAuth(token).
//	    WithDefaultTenant().
//	    Send()
func (r *APIRequest) WithDefaultTenant() *APIRequest {
	tenantID := r.tc.GetDefaultTenantID()
	r.headers["X-FB-Tenant"] = tenantID
	return r
}

// GetDefaultTenantID returns the default tenant ID, caching the result.
// If no default tenant exists (e.g., in CI where only bootstrap SQL runs), it creates one.
// Uses sync.Once to prevent data races when called concurrently.
func (tc *TestContext) GetDefaultTenantID() string {
	tc.defaultTenantOnce.Do(func() {
		var id string
		err := tc.DB.Pool().QueryRow(
			context.Background(),
			"SELECT id::text FROM platform.tenants WHERE is_default = true LIMIT 1",
		).Scan(&id)
		if err == nil {
			tc.defaultTenant = id
			return
		}

		// No default tenant exists — create one (CI doesn't seed default tenant)
		require.NoError(tc.T, tc.DB.Pool().QueryRow(
			context.Background(),
			"INSERT INTO platform.tenants (slug, name, is_default) VALUES ('default', 'Default', true) RETURNING id::text",
		).Scan(&id), "Failed to create default tenant")

		tc.defaultTenant = id
	})
	return tc.defaultTenant
}

// Send executes the request and returns the response
func (r *APIRequest) Send() *APIResponse {
	var bodyReader io.Reader

	if r.body != nil {
		bodyBytes, err := json.Marshal(r.body)
		require.NoError(r.tc.T, err)
		bodyReader = bytes.NewReader(bodyBytes)

		// Auto-set content type if not already set
		if _, ok := r.headers["Content-Type"]; !ok {
			r.headers["Content-Type"] = "application/json"
		}
	}

	req := httptest.NewRequest(r.method, r.path, bodyReader)

	// Set headers
	for key, value := range r.headers {
		req.Header.Set(key, value)
	}

	// Execute request with 15 second timeout (to accommodate race detector slowness)
	// Use test-mode server if provided (for transaction isolation)
	var resp *http.Response
	var err error
	if r.server != nil {
		resp, err = r.server.App().Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
	} else {
		resp, err = r.tc.App.Test(req, fiber.TestConfig{Timeout: 15 * time.Second})
	}
	require.NoError(r.tc.T, err)

	return &APIResponse{
		tc:       r.tc,
		Response: resp,
	}
}

// APIResponse wraps an HTTP response with helper methods
type APIResponse struct {
	tc       *TestContext
	Response *http.Response
	body     []byte // cached body
}

// Status returns the HTTP status code
func (r *APIResponse) Status() int {
	return r.Response.StatusCode
}

// Body returns the response body as bytes
func (r *APIResponse) Body() []byte {
	if r.body == nil {
		body, err := io.ReadAll(r.Response.Body)
		require.NoError(r.tc.T, err)
		r.body = body
	}
	return r.body
}

// JSON unmarshals the response body into the provided interface
func (r *APIResponse) JSON(v interface{}) {
	err := json.Unmarshal(r.Body(), v)
	require.NoError(r.tc.T, err)
}

// AssertStatus asserts the HTTP status code
func (r *APIResponse) AssertStatus(expectedStatus int) *APIResponse {
	require.Equal(r.tc.T, expectedStatus, r.Status(),
		"Expected status %d but got %d. Body: %s", expectedStatus, r.Status(), string(r.Body()))
	return r
}

// AssertJSON asserts that the response contains JSON matching the expected value
func (r *APIResponse) AssertJSON(expected interface{}) *APIResponse {
	var actual interface{}
	r.JSON(&actual)
	require.Equal(r.tc.T, expected, actual)
	return r
}

// AssertContains asserts that the response body contains the given substring
func (r *APIResponse) AssertContains(substring string) *APIResponse {
	require.Contains(r.tc.T, string(r.Body()), substring)
	return r
}

// Header returns a response header value
func (r *APIResponse) Header(key string) string {
	return r.Response.Header.Get(key)
}

// AssertHeader asserts that a response header has the expected value
func (r *APIResponse) AssertHeader(key, expectedValue string) *APIResponse {
	require.Equal(r.tc.T, expectedValue, r.Header(key))
	return r
}

// TestDataBuilder helps create test data easily
type TestDataBuilder struct {
	tc        *TestContext
	tableName string
	rows      []map[string]interface{}
}

// NewTestData creates a new test data builder
func (tc *TestContext) NewTestData(tableName string) *TestDataBuilder {
	return &TestDataBuilder{
		tc:        tc,
		tableName: tableName,
		rows:      make([]map[string]interface{}, 0),
	}
}

// Row adds a row to be inserted
func (b *TestDataBuilder) Row(data map[string]interface{}) *TestDataBuilder {
	b.rows = append(b.rows, data)
	return b
}

// Insert inserts all rows into the database
func (b *TestDataBuilder) Insert() {
	for _, row := range b.rows {
		body, _ := json.Marshal(row)
		req := httptest.NewRequest("POST", fmt.Sprintf("/api/rest/%s", b.tableName), bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")

		resp, err := b.tc.App.Test(req, fiber.TestConfig{Timeout: 5 * time.Second, FailOnTimeout: false})
		require.NoError(b.tc.T, err)
		require.Equal(b.tc.T, fiber.StatusCreated, resp.StatusCode,
			"Failed to insert test data into %s", b.tableName)
	}
}

// WaitForCondition polls a condition function until it returns true or timeout occurs.
//
// Parameters:
//   - timeout: Maximum time to wait
//   - checkInterval: Time between condition checks
//   - condition: Function that returns true when condition is met
//
// Returns: true if condition met within timeout, false if timeout occurred
//
// Use this instead of time.Sleep() to make tests more reliable and faster.
//
// Example:
//
//	// Wait for webhook to be delivered (max 5 seconds, check every 100ms)
//	success := tc.WaitForCondition(5*time.Second, 100*time.Millisecond, func() bool {
//	    results := tc.QuerySQL("SELECT COUNT(*) FROM webhook_events WHERE webhook_id = $1", webhookID)
//	    return results[0]["count"].(int64) > 0
//	})
//	require.True(t, success, "Webhook should be delivered within 5 seconds")
func (tc *TestContext) WaitForCondition(timeout time.Duration, checkInterval time.Duration, condition func() bool) bool {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(checkInterval)
	}

	return false
}

// ExecuteSQL executes raw SQL as the fluxbase_app database user.
//
// Use for:
//   - Test data setup
//   - Table truncation
//   - Schema modifications
//
// RLS: If using NewTestContext, RLS is bypassed (BYPASSRLS privilege).
// If using NewRLSTestContext, RLS is enforced.
//
// Example:
//
//	tc.ExecuteSQL("TRUNCATE TABLE products CASCADE")
//	tc.ExecuteSQL("INSERT INTO products (name, price) VALUES ($1, $2)", "Test Product", 29.99)
func (tc *TestContext) ExecuteSQL(sql string, args ...interface{}) {
	ctx := context.Background()
	_, err := tc.DB.Exec(ctx, sql, args...)
	require.NoError(tc.T, err)
}

// ExecuteSQLAsSuperuser executes raw SQL as the postgres superuser.
//
// Database User: postgres (superuser)
// Privilege: Full database access, always bypasses RLS
//
// Use for:
//   - Setting up test data that violates RLS policies
//   - Granting permissions
//   - Creating schemas
//   - Administrative operations
//
// Example:
//
//	// Insert task for user without going through RLS
//	tc.ExecuteSQLAsSuperuser(`
//	    INSERT INTO tasks (user_id, title, description)
//	    VALUES ($1, 'Admin Created Task', 'Created by superuser')
//	`, userID)

// getSuperuserPool returns a pooled connection as the postgres superuser.
// The pool is lazily initialized on first call and reused across subsequent calls.
func (tc *TestContext) getSuperuserPool(ctx context.Context) (*pgxpool.Pool, error) {
	if tc.superuserPool != nil {
		return tc.superuserPool, nil
	}

	// Honor the admin credentials used by the rest of the harness so local
	// runs against a non-default superuser work; CI sets these to
	// postgres/postgres, matching the previous hardcoded values.
	superuser := getEnvOrDefault("FLUXBASE_DATABASE_ADMIN_USER", "postgres")
	superuserPassword := getEnvOrDefault("FLUXBASE_DATABASE_ADMIN_PASSWORD", "postgres")

	connStr := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable pool_max_conns=2",
		tc.Config.Database.Host, tc.Config.Database.Port, superuser, superuserPassword, tc.Config.Database.Database)

	config, err := pgxpool.ParseConfig(connStr)
	if err != nil {
		return nil, fmt.Errorf("failed to parse superuser pool config: %w", err)
	}

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("failed to create superuser pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("failed to ping superuser pool: %w", err)
	}

	tc.superuserPool = pool
	return pool, nil
}

// getRLSPool returns a pooled connection as the fluxbase_rls_test user.
// The pool is lazily initialized on first call and reused across subsequent calls.
func (tc *TestContext) getRLSPool(ctx context.Context) (*pgxpool.Pool, error) {
	if tc.rlsPool != nil {
		return tc.rlsPool, nil
	}

	connStr := fmt.Sprintf("host=%s port=%d user=fluxbase_rls_test password=fluxbase_rls_test_password dbname=%s sslmode=disable pool_max_conns=2",
		tc.Config.Database.Host, tc.Config.Database.Port, tc.Config.Database.Database)

	config, err := pgxpool.ParseConfig(connStr)
	if err != nil {
		return nil, fmt.Errorf("failed to parse RLS pool config: %w", err)
	}

	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("failed to create RLS pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("failed to ping RLS pool: %w", err)
	}

	tc.rlsPool = pool
	return pool, nil
}

func (tc *TestContext) ExecuteSQLAsSuperuser(sql string, args ...interface{}) {
	ctx := context.Background()

	pool, err := tc.getSuperuserPool(ctx)
	require.NoError(tc.T, err, "Failed to get superuser pool")

	statements := splitSQLStatements(sql)
	paramRE := regexp.MustCompile(`\$[1-9][0-9]*`)
	for _, stmt := range statements {
		if len(args) > 0 && paramRE.MatchString(stmt) {
			_, err = pool.Exec(ctx, stmt, args...)
		} else {
			_, err = pool.Exec(ctx, stmt)
		}
		require.NoError(tc.T, err, "Failed to execute SQL as superuser")
	}
}

// ExecuteSQLAsSuperuserWithError executes SQL as the superuser and returns
// the raw error instead of failing the test.
func (tc *TestContext) ExecuteSQLAsSuperuserWithError(sql string, args ...interface{}) error {
	ctx := context.Background()

	pool, err := tc.getSuperuserPool(ctx)
	if err != nil {
		return err
	}

	statements := splitSQLStatements(sql)
	paramRE := regexp.MustCompile(`\$[1-9][0-9]*`)
	for _, stmt := range statements {
		if len(args) > 0 && paramRE.MatchString(stmt) {
			_, err = pool.Exec(ctx, stmt, args...)
		} else {
			_, err = pool.Exec(ctx, stmt)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// splitSQLStatements splits a multi-statement SQL string into individual statements.
// It handles semicolons inside dollar-quoted strings and strips whitespace.
func splitSQLStatements(sql string) []string {
	var statements []string
	var current strings.Builder
	inDollarQuote := false
	dollarTag := ""

	for i := 0; i < len(sql); i++ {
		if !inDollarQuote && i+1 < len(sql) && sql[i] == '$' {
			tagStart := i
			j := i + 1
			for j < len(sql) && (sql[j] == '_' || (sql[j] >= 'a' && sql[j] <= 'z') || (sql[j] >= 'A' && sql[j] <= 'Z') || (sql[j] >= '0' && sql[j] <= '9')) {
				j++
			}
			if j >= i+1 && j < len(sql) && sql[j] == '$' {
				dollarTag = sql[tagStart : j+1]
				inDollarQuote = true
				current.WriteString(sql[tagStart : j+1])
				i = j
				continue
			}
		} else if inDollarQuote && len(dollarTag) > 0 {
			if i+len(dollarTag) <= len(sql) && sql[i:i+len(dollarTag)] == dollarTag {
				current.WriteString(dollarTag)
				i += len(dollarTag) - 1
				inDollarQuote = false
				dollarTag = ""
				continue
			}
		}

		if sql[i] == ';' && !inDollarQuote {
			stmt := strings.TrimSpace(current.String())
			if stmt != "" {
				statements = append(statements, stmt)
			}
			current.Reset()
		} else {
			current.WriteByte(sql[i])
		}
	}

	stmt := strings.TrimSpace(current.String())
	if stmt != "" {
		statements = append(statements, stmt)
	}

	return statements
}

// ExecuteSQLWithRLSContext executes SQL with RLS context set up (role and JWT claims).
// This simulates how the API handler sets up the RLS context for database operations.
//
// Parameters:
//   - userID: The user's ID (used in request.jwt.claims)
//   - role: The user's application role (e.g., "admin", "user", "authenticated")
//   - sql: The SQL to execute
//   - args: Arguments for the SQL query
//
// Example:
//
//	tc.ExecuteSQLWithRLSContext(userID, "admin", `
//	    INSERT INTO tasks (user_id, title) VALUES ($1, 'My Task')
//	`, userID)
func (tc *TestContext) ExecuteSQLWithRLSContext(userID, role, sql string, args ...interface{}) {
	err := tc.TryExecuteSQLWithRLSContext(userID, role, sql, args...)
	require.NoError(tc.T, err, "Failed to execute SQL with RLS context")
}

// TryExecuteSQLWithRLSContext executes SQL with RLS context and returns any error.
// This is useful for testing RLS violations where you expect the query to fail.
func (tc *TestContext) TryExecuteSQLWithRLSContext(userID, role, sql string, args ...interface{}) error {
	ctx := context.Background()

	// Start a transaction
	tx, err := tc.DB.Pool().Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Set the database role to 'authenticated' (mapped from application role)
	_, err = tx.Exec(ctx, "SET LOCAL ROLE authenticated")
	if err != nil {
		return fmt.Errorf("failed to SET LOCAL ROLE: %w", err)
	}

	// Set up JWT claims (simulating what the API does)
	jwtClaims := fmt.Sprintf(`{"sub":"%s","role":"%s","user_id":"%s"}`, userID, role, userID)
	_, err = tx.Exec(ctx, "SELECT set_config('request.jwt.claims', $1, true)", jwtClaims)
	if err != nil {
		return fmt.Errorf("failed to set request.jwt.claims: %w", err)
	}

	// Execute the SQL
	_, err = tx.Exec(ctx, sql, args...)
	if err != nil {
		return err // Return the SQL error directly (e.g., RLS violation)
	}

	// Commit the transaction
	err = tx.Commit(ctx)
	if err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// QuerySQLWithRLSContext executes a query with RLS context set up and returns results.
// This simulates how the API handler sets up the RLS context for database queries.
//
// Parameters:
//   - userID: The user's ID (used in request.jwt.claims)
//   - role: The user's application role (e.g., "admin", "user", "authenticated")
//   - sql: The SQL query to execute
//   - args: Arguments for the SQL query
//
// Returns a slice of maps representing the query results.
func (tc *TestContext) QuerySQLWithRLSContext(userID, role, sql string, args ...interface{}) []map[string]interface{} {
	ctx := context.Background()

	// Start a transaction
	tx, err := tc.DB.Pool().Begin(ctx)
	require.NoError(tc.T, err, "Failed to begin transaction")
	defer func() { _ = tx.Rollback(ctx) }()

	// Set the database role to 'authenticated'
	_, err = tx.Exec(ctx, "SET LOCAL ROLE authenticated")
	require.NoError(tc.T, err, "Failed to SET LOCAL ROLE")

	// Set up JWT claims
	jwtClaims := fmt.Sprintf(`{"sub":"%s","role":"%s","user_id":"%s"}`, userID, role, userID)
	_, err = tx.Exec(ctx, "SELECT set_config('request.jwt.claims', $1, true)", jwtClaims)
	require.NoError(tc.T, err, "Failed to set request.jwt.claims")

	// Execute the query
	rows, err := tx.Query(ctx, sql, args...)
	require.NoError(tc.T, err, "Failed to execute query with RLS context")
	defer rows.Close()

	results := make([]map[string]interface{}, 0)
	for rows.Next() {
		values, err := rows.Values()
		require.NoError(tc.T, err)

		row := make(map[string]interface{})
		for i, col := range rows.FieldDescriptions() {
			row[string(col.Name)] = convertPgTypeToGoType(values[i])
		}
		results = append(results, row)
	}

	return results
}

// QuerySQL executes a SQL query and returns results with PostgreSQL types converted to Go types.
//
// PostgreSQL types are automatically converted:
//   - NUMERIC → float64
//   - TIMESTAMP → time.Time
//   - UUID → string
//   - TEXT → string
//   - BOOLEAN → bool
//
// This makes test assertions straightforward without dealing with pgtype.* types.
func (tc *TestContext) QuerySQL(sql string, args ...interface{}) []map[string]interface{} {
	ctx := context.Background()
	rows, err := tc.DB.Query(ctx, sql, args...)
	require.NoError(tc.T, err)
	defer rows.Close()

	results := make([]map[string]interface{}, 0)

	for rows.Next() {
		values, err := rows.Values()
		require.NoError(tc.T, err)

		row := make(map[string]interface{})
		for i, col := range rows.FieldDescriptions() {
			// Convert pgtype values to standard Go types for easier testing
			row[string(col.Name)] = convertPgTypeToGoType(values[i])
		}

		results = append(results, row)
	}

	return results
}

// convertPgTypeToGoType converts PostgreSQL driver types to standard Go types for testing.
// This makes test assertions much easier by avoiding pgtype.* types.
func convertPgTypeToGoType(v interface{}) interface{} {
	if v == nil {
		return nil
	}

	// Handle UUID byte array (from pgx v5 rows.Values())
	if bytes, ok := v.([16]uint8); ok {
		// Convert UUID bytes to standard string format (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx)
		return fmt.Sprintf("%x-%x-%x-%x-%x",
			bytes[0:4],
			bytes[4:6],
			bytes[6:8],
			bytes[8:10],
			bytes[10:16])
	}

	// Handle common pgtype conversions
	switch val := v.(type) {
	case pgtype.Numeric:
		// Convert NUMERIC to float64
		if !val.Valid {
			return nil
		}
		f, err := val.Float64Value()
		if err == nil {
			return f.Float64
		}
		// Fallback to string representation if float conversion fails
		return val.Int.String()
	case pgtype.Text:
		if !val.Valid {
			return nil
		}
		return val.String
	case pgtype.Bool:
		if !val.Valid {
			return nil
		}
		return val.Bool
	case pgtype.UUID:
		if !val.Valid {
			return nil
		}
		// Convert UUID bytes to standard string format (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx)
		return fmt.Sprintf("%x-%x-%x-%x-%x",
			val.Bytes[0:4],
			val.Bytes[4:6],
			val.Bytes[6:8],
			val.Bytes[8:10],
			val.Bytes[10:16])
	case pgtype.Timestamp:
		if !val.Valid {
			return nil
		}
		return val.Time
	case pgtype.Timestamptz:
		if !val.Valid {
			return nil
		}
		return val.Time
	default:
		// Return as-is for types that don't need conversion
		return v
	}
}

// QuerySQLAsSuperuser executes a SQL query as postgres superuser (bypasses RLS)
// This is useful for verifying test data that should not be visible through RLS
func (tc *TestContext) QuerySQLAsSuperuser(sql string, args ...interface{}) []map[string]interface{} {
	ctx := context.Background()

	pool, err := tc.getSuperuserPool(ctx)
	require.NoError(tc.T, err, "Failed to get superuser pool")

	rows, err := pool.Query(ctx, sql, args...)
	require.NoError(tc.T, err, "Failed to query as superuser")
	defer rows.Close()

	results := make([]map[string]interface{}, 0)

	for rows.Next() {
		values, err := rows.Values()
		require.NoError(tc.T, err)

		row := make(map[string]interface{})
		for i, col := range rows.FieldDescriptions() {
			// Convert pgtype values to standard Go types for easier testing
			row[string(col.Name)] = convertPgTypeToGoType(values[i])
		}

		results = append(results, row)
	}

	return results
}

// QuerySQLAsRLSUser executes a SQL query as the fluxbase_rls_test user with RLS enforced
// This simulates a regular authenticated user with a specific user_id and role
//
// Parameters:
//   - sql: The SQL query to execute
//   - userID: The user ID to set in RLS context (will be set as app.user_id)
//   - args: Optional query arguments
//
// The RLS context is set with:
//   - app.user_id = userID parameter
//   - app.role = 'authenticated'
//
// Use this to test that RLS policies correctly restrict data access.
//
// Example:
//
//	// Test that user1 cannot see user2's records
//	records := tc.QuerySQLAsRLSUser(`SELECT * FROM tasks WHERE user_id = $1`, user1ID, user2ID)
//	require.Len(t, records, 0, "User1 should not see User2's tasks")
func (tc *TestContext) QuerySQLAsRLSUser(sql string, userID string, args ...interface{}) []map[string]interface{} {
	ctx := context.Background()

	pool, err := tc.getRLSPool(ctx)
	require.NoError(tc.T, err, "Failed to get RLS pool")

	// Begin a transaction to set RLS context
	tx, err := pool.Begin(ctx)
	require.NoError(tc.T, err, "Failed to begin transaction")
	defer func() { _ = tx.Rollback(ctx) }()

	// Restrict to authenticated role so service_role admin policies don't apply
	_, err = tx.Exec(ctx, "SET LOCAL ROLE authenticated")
	require.NoError(tc.T, err, "Failed to set role to authenticated")

	// Set RLS context variables (these affect RLS policy checks)
	// Set request.jwt.claims with user ID and role
	jwtClaims := fmt.Sprintf(`{"sub":"%s","role":"authenticated"}`, userID)
	_, err = tx.Exec(ctx, "SELECT set_config('request.jwt.claims', $1, true)", jwtClaims)
	require.NoError(tc.T, err, "Failed to set request.jwt.claims")

	// Execute the query with RLS context applied
	rows, err := tx.Query(ctx, sql, args...)
	require.NoError(tc.T, err, "Failed to query as RLS user")
	defer rows.Close()

	results := make([]map[string]interface{}, 0)

	for rows.Next() {
		values, err := rows.Values()
		require.NoError(tc.T, err)

		row := make(map[string]interface{})
		for i, col := range rows.FieldDescriptions() {
			// Convert pgtype values to standard Go types for easier testing
			row[string(col.Name)] = convertPgTypeToGoType(values[i])
		}

		results = append(results, row)
	}

	// Commit transaction (though we're only reading)
	err = tx.Commit(ctx)
	require.NoError(tc.T, err, "Failed to commit transaction")

	return results
}

// QuerySQLAsTenant executes a query with tenant context set, using the fluxbase_rls_test user.
// This simulates a tenant-scoped database query where RLS policies filter by tenant_id.
//
// Parameters:
//   - tenantID: The tenant ID to set as app.current_tenant_id
//   - sql: The SQL query to execute
//   - args: Optional query arguments
//
// The RLS context is set with:
//   - app.current_tenant_id = tenantID (for has_tenant_access checks)
//   - request.jwt.claims = minimal claims with service_role (to pass authenticated checks)
//
// Use this to test that tenant-scoped RLS policies correctly isolate data between tenants.
//
// Example:
//
//	// Test that tenant1 cannot see tenant2's records
//	records := tc.QuerySQLAsTenant(tenant1ID, `SELECT * FROM logging.entries`)
//	for _, r := range records {
//	    require.Equal(t, tenant1ID, r["tenant_id"])
//	}
func (tc *TestContext) QuerySQLAsTenant(tenantID, sql string, args ...interface{}) []map[string]interface{} {
	ctx := context.Background()

	pool, err := tc.getRLSPool(ctx)
	require.NoError(tc.T, err, "Failed to get RLS pool")

	// Begin a transaction to set tenant context
	tx, err := pool.Begin(ctx)
	require.NoError(tc.T, err, "Failed to begin transaction")
	defer func() { _ = tx.Rollback(ctx) }()

	// Set tenant context variable
	_, err = tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenantID)
	require.NoError(tc.T, err, "Failed to set app.current_tenant_id")

	// Set JWT claims with 'authenticated' role (not service_role) so that
	// RLS policies checking current_user_role() = 'service_role' do NOT pass.
	// This ensures the tenant RLS policy is the active filter.
	jwtClaims := `{"sub":"00000000-0000-0000-0000-000000000000","role":"authenticated"}`
	_, err = tx.Exec(ctx, "SELECT set_config('request.jwt.claims', $1, true)", jwtClaims)
	require.NoError(tc.T, err, "Failed to set request.jwt.claims")

	// Execute the query
	rows, err := tx.Query(ctx, sql, args...)
	require.NoError(tc.T, err, "Failed to query as tenant")
	defer rows.Close()

	results := make([]map[string]interface{}, 0)
	for rows.Next() {
		values, err := rows.Values()
		require.NoError(tc.T, err)

		row := make(map[string]interface{})
		for i, col := range rows.FieldDescriptions() {
			row[string(col.Name)] = convertPgTypeToGoType(values[i])
		}
		results = append(results, row)
	}

	err = tx.Commit(ctx)
	require.NoError(tc.T, err, "Failed to commit transaction")

	return results
}

// QuerySQLAsTenantService queries with tenant context and 'tenant_service' JWT role.
// Use this for tables whose RLS policies require current_user_role() IN ('instance_admin', 'tenant_service')
// in addition to has_tenant_access(tenant_id), such as auth.service_keys.
func (tc *TestContext) QuerySQLAsTenantService(tenantID, sql string, args ...interface{}) []map[string]interface{} {
	ctx := context.Background()

	pool, err := tc.getRLSPool(ctx)
	require.NoError(tc.T, err, "Failed to get RLS pool")

	tx, err := pool.Begin(ctx)
	require.NoError(tc.T, err, "Failed to begin transaction")
	defer func() { _ = tx.Rollback(ctx) }()

	_, err = tx.Exec(ctx, "SELECT set_config('app.current_tenant_id', $1, true)", tenantID)
	require.NoError(tc.T, err, "Failed to set app.current_tenant_id")

	jwtClaims := `{"sub":"00000000-0000-0000-0000-000000000000","role":"tenant_service"}`
	_, err = tx.Exec(ctx, "SELECT set_config('request.jwt.claims', $1, true)", jwtClaims)
	require.NoError(tc.T, err, "Failed to set request.jwt.claims")

	rows, err := tx.Query(ctx, sql, args...)
	require.NoError(tc.T, err, "Failed to query as tenant service")
	defer rows.Close()

	results := make([]map[string]interface{}, 0)
	for rows.Next() {
		values, err := rows.Values()
		require.NoError(tc.T, err)

		row := make(map[string]interface{})
		for i, col := range rows.FieldDescriptions() {
			row[string(col.Name)] = convertPgTypeToGoType(values[i])
		}
		results = append(results, row)
	}

	err = tx.Commit(ctx)
	require.NoError(tc.T, err, "Failed to commit transaction")

	return results
}

// RunMigrations runs database migrations
func (tc *TestContext) RunMigrations() {
	err := tc.DB.Migrate()
	require.NoError(tc.T, err, "Failed to run migrations")
}

// CreateTestUser creates a test user with email and password, returns userID and JWT token
func (tc *TestContext) CreateTestUser(email, password string) (userID, token string) {
	// First, signup the user
	signupResp := tc.NewRequest("POST", "/api/v1/auth/signup").
		WithBody(map[string]interface{}{
			"email":    email,
			"password": password,
		}).
		Send().
		AssertStatus(fiber.StatusCreated)

	var signupResult map[string]interface{}
	signupResp.JSON(&signupResult)

	// Extract user ID and token
	if user, ok := signupResult["user"].(map[string]interface{}); ok {
		if id, ok := user["id"].(string); ok {
			userID = id
		}
	}

	if accessToken, ok := signupResult["access_token"].(string); ok {
		token = accessToken
	}

	require.NotEmpty(tc.T, userID, "User ID not returned from signup")
	require.NotEmpty(tc.T, token, "Access token not returned from signup")

	return userID, token
}

// CreateTestUserWithRole creates a test user with a specific role, returns userID and JWT token
func (tc *TestContext) CreateTestUserWithRole(email, password, role string) (userID, token string) {
	// Create the user normally
	userID, token = tc.CreateTestUser(email, password)

	// Update the user's role in the database as superuser
	tc.ExecuteSQLAsSuperuser(`
		UPDATE auth.users
		SET role = $1
		WHERE id = $2
	`, role, userID)

	// Invalidate the old token and create a new session with the updated role
	// This ensures the JWT contains the correct role
	tc.ExecuteSQLAsSuperuser(`
		DELETE FROM auth.sessions WHERE user_id = $1
	`, userID)

	// Login again to get a token with the updated role
	loginResp := tc.NewRequest("POST", "/api/v1/auth/signin").
		WithBody(map[string]interface{}{
			"email":    email,
			"password": password,
		}).
		Send().
		AssertStatus(fiber.StatusOK)

	var loginResult map[string]interface{}
	loginResp.JSON(&loginResult)

	if accessToken, ok := loginResult["access_token"].(string); ok {
		token = accessToken
	}

	require.NotEmpty(tc.T, token, "Access token not returned from signin")

	return userID, token
}

// CreateTestUserDirect creates a test user directly in the database and generates a JWT token.
// This bypasses the auth API endpoints, making it suitable for RLS tests where the test user
// (fluxbase_rls_test) doesn't have permission to SET LOCAL ROLE service_role.
//
// Use this method when:
//   - Running RLS tests with NewRLSTestContext
//   - You need to create users without triggering auth API flows
//
// The method:
//  1. Generates a UUID for the user
//  2. Hashes the password with bcrypt
//  3. Inserts the user directly into auth.users as superuser
//  4. Generates a JWT token using the configured secret
func (tc *TestContext) CreateTestUserDirect(email, password string) (userID, token string) {
	return tc.CreateTestUserDirectWithRole(email, password, "authenticated")
}

// CreateTestUserDirectWithRole creates a test user directly in the database with a specific role.
// See CreateTestUserDirect for details on when to use this method.
func (tc *TestContext) CreateTestUserDirectWithRole(email, password, role string) (userID, token string) {
	ctx := context.Background()

	// Generate user ID
	userID = uuid.New().String()

	// Hash the password
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	require.NoError(tc.T, err, "Failed to hash password")

	// Insert user directly in database as superuser (bypassing RLS)
	tc.ExecuteSQLAsSuperuser(`
		INSERT INTO auth.users (id, email, password_hash, email_verified, role, created_at)
		VALUES ($1, $2, $3, true, $4, NOW())
	`, userID, email, string(hashedPassword), role)

	// Generate JWT token using the configured secret
	jwtManager, err := auth.NewJWTManager(
		tc.Config.Auth.JWTSecret,
		tc.Config.Auth.JWTExpiry,
		tc.Config.Auth.RefreshExpiry,
	)
	require.NoError(tc.T, err, "Failed to create JWT manager")

	accessToken, _, err := jwtManager.GenerateAccessToken(userID, email, role, nil, nil)
	require.NoError(tc.T, err, "Failed to generate access token")

	// Also create a session record so the token is valid
	// The sessions table uses access_token_hash, not access_token
	// For testing, we just need any unique hash
	sessionID := uuid.New().String()
	tokenHash := uuid.New().String() // Using UUID as a simple unique hash for tests
	tc.ExecuteSQLAsSuperuser(`
		INSERT INTO auth.sessions (id, user_id, access_token_hash, expires_at, created_at)
		VALUES ($1, $2, $3, NOW() + interval '1 hour', NOW())
	`, sessionID, userID, tokenHash)

	_ = ctx // silence unused variable warning

	return userID, accessToken
}

// CreateDashboardAdminUser creates a Fluxbase dashboard admin user (platform administrator)
// and returns userID and token. This is different from app users in auth.users.
func (tc *TestContext) CreateDashboardAdminUser(email, password string) (userID, token string) {
	ctx := context.Background()

	// Try the initial setup endpoint (creates first admin user)
	setupResp := tc.NewRequest("POST", "/api/v1/admin/setup").
		WithBody(map[string]interface{}{
			"email":       email,
			"password":    password,
			"name":        "Admin User",
			"setup_token": tc.Config.Security.SetupToken,
		}).
		Send()

	// If setup already done or successful, extract token
	if setupResp.Status() == fiber.StatusCreated || setupResp.Status() == fiber.StatusOK {
		var result map[string]interface{}
		setupResp.JSON(&result)

		if user, ok := result["user"].(map[string]interface{}); ok {
			if id, ok := user["id"].(string); ok {
				userID = id
			}
		}

		if accessToken, ok := result["access_token"].(string); ok {
			token = accessToken
			return userID, token
		}
	}

	// If setup was already done, create user directly in database using bcrypt
	// Use Go's bcrypt package to match what the Login function expects
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		require.NoError(tc.T, err, "Failed to hash password")
	}

	// Insert dashboard user with bcrypt hash using superuser pool
	// This is necessary for RLS test contexts where the test user doesn't have BYPASSRLS
	pool, err := tc.getSuperuserPool(ctx)
	require.NoError(tc.T, err, "Failed to get superuser pool for dashboard admin creation")

	err = pool.QueryRow(ctx,
		`INSERT INTO platform.users (email, password_hash, full_name, role, email_verified)
		 VALUES ($1, $2, $3, 'instance_admin', true)
		 ON CONFLICT (email) DO UPDATE
		 SET password_hash = EXCLUDED.password_hash
		 RETURNING id`,
		email, string(passwordHash), "Admin User").Scan(&userID)
	if err != nil {
		require.NoError(tc.T, err, "Failed to create dashboard admin user")
	}

	// Get token by signing in
	token = tc.GetDashboardAuthToken(email, password)

	require.NotEmpty(tc.T, userID, "Dashboard admin user ID not created")
	require.NotEmpty(tc.T, token, "Dashboard admin token not created")

	return userID, token
}

// GetDashboardAuthToken signs in with email/password for dashboard users and returns JWT token
func (tc *TestContext) GetDashboardAuthToken(email, password string) string {
	resp := tc.NewRequest("POST", "/api/v1/admin/login").
		WithBody(map[string]interface{}{
			"email":    email,
			"password": password,
		}).
		Send()

	// Check if login succeeded
	if resp.Status() != fiber.StatusOK {
		tc.T.Logf("Dashboard login failed with status %d, body: %s", resp.Status(), string(resp.Body()))
		require.Equal(tc.T, fiber.StatusOK, resp.Status(), "Dashboard login should succeed")
	}

	var result map[string]interface{}
	resp.JSON(&result)

	token, ok := result["access_token"].(string)
	require.True(tc.T, ok, "access_token not found in dashboard login response")
	require.NotEmpty(tc.T, token, "access_token is empty")

	return token
}

// GetAuthToken signs in with email/password and returns JWT token
func (tc *TestContext) GetAuthToken(email, password string) string {
	resp := tc.NewRequest("POST", "/api/v1/auth/signin").
		WithBody(map[string]interface{}{
			"email":    email,
			"password": password,
		}).
		Send().
		AssertStatus(fiber.StatusOK)

	var result map[string]interface{}
	resp.JSON(&result)

	token, ok := result["access_token"].(string)
	require.True(tc.T, ok, "access_token not found in signin response")
	require.NotEmpty(tc.T, token, "access_token is empty")

	return token
}

// EnsureAuthSchema ensures auth schema and tables exist
// Note: auth schema is already created by migrations, so we only ensure tables exist
func (tc *TestContext) EnsureAuthSchema() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Verify database connection is alive before proceeding with retry logic
	// This prevents "conn closed" errors in CI environments where connection
	// pool may close idle connections during slow test setup
	const maxRetries = 3
	var err error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		err = tc.DB.Health(ctx)
		if err == nil {
			// Connection is alive, proceed
			break
		}

		if attempt < maxRetries {
			// Log the failure and retry with exponential backoff
			backoff := time.Duration(1<<uint(attempt-1)) * time.Second // 1s, 2s, 4s
			log.Warn().
				Err(err).
				Int("attempt", attempt).
				Dur("backoff", backoff).
				Msg("Database health check failed, retrying...")
			time.Sleep(backoff)
		}
	}
	require.NoError(tc.T, err, "Database connection health check failed after %d attempts", maxRetries)

	// In CI, log connection pool stats for diagnostics
	if os.Getenv("CI") != "" {
		stats := tc.DB.Stats()
		log.Debug().
			Int32("idle_conns", stats.IdleConns()).
			Int32("acquired_conns", stats.AcquiredConns()).
			Int32("total_conns", stats.TotalConns()).
			Int32("max_conns", stats.MaxConns()).
			Msg("Connection pool stats after health check (CI)")
	}

	// Note: Don't create auth schema here - it's already created by migrations
	// The RLS test user only has USAGE and CREATE on auth schema (for tables),
	// not permission to create the schema itself
	queries := []string{
		`CREATE TABLE IF NOT EXISTS auth.users (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			email TEXT UNIQUE NOT NULL,
			encrypted_password TEXT,
			email_confirmed_at TIMESTAMPTZ,
			confirmation_token TEXT,
			confirmation_sent_at TIMESTAMPTZ,
			recovery_token TEXT,
			recovery_sent_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS auth.sessions (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			user_id UUID REFERENCES auth.users(id) ON DELETE CASCADE,
			refresh_token TEXT NOT NULL,
			expires_at TIMESTAMPTZ NOT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS auth.webhook_monitored_tables (
			schema_name TEXT NOT NULL,
			table_name TEXT NOT NULL,
			webhook_count BIGINT DEFAULT 0,
			PRIMARY KEY (schema_name, table_name)
		)`,
	}

	for _, query := range queries {
		_, err := tc.DB.Exec(ctx, query)
		require.NoError(tc.T, err, "Failed to ensure auth tables exist")
	}
}

// EnsureStorageSchema ensures storage schema and tables exist
// This schema must match internal/database/schema/schemas/storage.sql
// Note: In most cases, bootstrap + declarative schema will have already created these tables.
// This function only creates them if they don't exist (for isolated test environments).
func (tc *TestContext) EnsureStorageSchema() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Verify database connection is alive before proceeding with retry logic
	// This prevents "conn closed" errors in CI environments where connection
	// pool may close idle connections during slow test setup
	const maxRetries = 3
	var err error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		err = tc.DB.Health(ctx)
		if err == nil {
			// Connection is alive, proceed
			break
		}

		if attempt < maxRetries {
			// Log the failure and retry with exponential backoff
			backoff := time.Duration(1<<uint(attempt-1)) * time.Second // 1s, 2s, 4s
			log.Warn().
				Err(err).
				Int("attempt", attempt).
				Dur("backoff", backoff).
				Msg("Database health check failed in EnsureStorageSchema, retrying...")
			time.Sleep(backoff)
		}
	}
	require.NoError(tc.T, err, "Database connection health check failed after %d attempts", maxRetries)

	queries := []string{
		`CREATE SCHEMA IF NOT EXISTS storage`,
		`CREATE TABLE IF NOT EXISTS storage.buckets (
			id TEXT PRIMARY KEY,
			name TEXT UNIQUE NOT NULL,
			public BOOLEAN DEFAULT false,
			allowed_mime_types TEXT[],
			max_file_size BIGINT,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS storage.objects (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			bucket_id TEXT REFERENCES storage.buckets(id) ON DELETE CASCADE,
			path TEXT NOT NULL,
			mime_type TEXT,
			size BIGINT,
			metadata JSONB,
			owner_id UUID REFERENCES auth.users(id) ON DELETE SET NULL,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW(),
			UNIQUE(bucket_id, path)
		)`,
	}

	for _, query := range queries {
		_, err := tc.DB.Exec(ctx, query)
		require.NoError(tc.T, err, "Failed to create storage schema")
	}
}

// EnsureFunctionsSchema ensures functions schema and tables exist
func (tc *TestContext) EnsureFunctionsSchema() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Verify database connection is alive before proceeding with retry logic
	// This prevents "conn closed" errors in CI environments where connection
	// pool may close idle connections during slow test setup
	const maxRetries = 3
	var err error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		err = tc.DB.Health(ctx)
		if err == nil {
			// Connection is alive, proceed
			break
		}

		if attempt < maxRetries {
			// Log the failure and retry with exponential backoff
			backoff := time.Duration(1<<uint(attempt-1)) * time.Second // 1s, 2s, 4s
			log.Warn().
				Err(err).
				Int("attempt", attempt).
				Dur("backoff", backoff).
				Msg("Database health check failed in EnsureFunctionsSchema, retrying...")
			time.Sleep(backoff)
		}
	}
	require.NoError(tc.T, err, "Database connection health check failed after %d attempts", maxRetries)

	queries := []string{
		`CREATE SCHEMA IF NOT EXISTS functions`,
		`CREATE TABLE IF NOT EXISTS functions.functions (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			name TEXT UNIQUE NOT NULL,
			body TEXT NOT NULL,
			enabled BOOLEAN DEFAULT true,
			timeout_ms INTEGER DEFAULT 5000,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW()
		)`,
	}

	for _, query := range queries {
		_, err := tc.DB.Exec(ctx, query)
		require.NoError(tc.T, err, "Failed to create functions schema")
	}
}

// EnsureSystemSettings seeds default system settings into the database so that
// the settings cache can find them. Without these rows, feature flags like
// app.functions.enabled default to false and the RequireFeatureEnabled middleware
// blocks all requests with 503 FEATURE_DISABLED.
func (tc *TestContext) EnsureSystemSettings() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err := tc.DB.Health(ctx)
	require.NoError(tc.T, err, "Database health check failed in EnsureSystemSettings")

	settings := map[string]bool{
		"app.functions.enabled":   true,
		"app.storage.enabled":     true,
		"app.realtime.enabled":    true,
		"app.ai.enabled":          true,
		"app.rpc.enabled":         true,
		"app.jobs.enabled":        true,
		"app.auth.signup_enabled": true,
		"app.migrations.enabled":  true,
	}

	for key, value := range settings {
		// The settings cache reads value as setting.Value["value"].(bool),
		// so we must store {"value": true/false} format, not plain booleans.
		valJSON := `{"value": false}`
		if value {
			valJSON = `{"value": true}`
		}
		// Use ON CONFLICT with partial index predicate (WHERE user_id IS NULL)
		// instead of constraint name, as partial unique indexes cannot be
		// referenced by constraint name in ON CONFLICT ON CONSTRAINT.
		// Use superuser pool to bypass RLS on app.settings.
		tc.ExecuteSQLAsSuperuser(`
			INSERT INTO app.settings (key, value, category)
			VALUES ($1, $2::jsonb, 'system')
			ON CONFLICT (key) WHERE user_id IS NULL DO UPDATE SET value = $2::jsonb
		`, key, valJSON)
	}
}

// EnsureRLSTestTables ensures test tables for RLS testing exist with proper policies
func (tc *TestContext) EnsureRLSTestTables() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Verify database connection is alive before proceeding
	err := tc.DB.Health(ctx)
	require.NoError(tc.T, err, "Database connection health check failed")

	queries := []string{
		// Ensure uuid-ossp extension is available for uuid_generate_v4()
		`CREATE EXTENSION IF NOT EXISTS "uuid-ossp"`,

		// Drop existing tasks table to ensure clean schema (fixes RLS test failures)
		`DROP TABLE IF EXISTS public.tasks CASCADE`,

		// Create tasks table for RLS testing
		`CREATE TABLE public.tasks (
			id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
			user_id UUID REFERENCES auth.users(id) ON DELETE CASCADE,
			title TEXT NOT NULL,
			description TEXT,
			completed BOOLEAN DEFAULT FALSE,
			is_public BOOLEAN DEFAULT FALSE,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW()
		)`,

		// Enable RLS on tasks table
		`ALTER TABLE public.tasks ENABLE ROW LEVEL SECURITY`,
		`ALTER TABLE public.tasks FORCE ROW LEVEL SECURITY`,

		// Drop existing policies if they exist (for idempotency)
		`DROP POLICY IF EXISTS tasks_select_own ON public.tasks`,
		`DROP POLICY IF EXISTS tasks_insert_own ON public.tasks`,
		`DROP POLICY IF EXISTS tasks_update_own ON public.tasks`,
		`DROP POLICY IF EXISTS tasks_delete_own ON public.tasks`,

		// CREATE policies for tasks table
		// SELECT: Users can see their own tasks or public tasks
		`CREATE POLICY tasks_select_own ON public.tasks
			FOR SELECT
			USING (user_id = auth.current_user_id() OR is_public = true)`,

		// INSERT: Authenticated users can insert tasks
		`CREATE POLICY tasks_insert_own ON public.tasks
			FOR INSERT
			WITH CHECK (user_id = auth.current_user_id())`,

		// UPDATE: Users can update their own tasks
		`CREATE POLICY tasks_update_own ON public.tasks
			FOR UPDATE
			USING (user_id = auth.current_user_id())`,

		// DELETE: Users can delete their own tasks
		`CREATE POLICY tasks_delete_own ON public.tasks
			FOR DELETE
			USING (user_id = auth.current_user_id())`,

		// Grant permissions on tasks table to authenticated role
		// The authenticated role is used by logged-in users in e2e tests
		`GRANT USAGE ON SCHEMA public TO authenticated`,
		`GRANT ALL ON TABLE public.tasks TO authenticated`,
	}

	// Use pooled superuser connection to create tables and policies
	// This is necessary because the RLS test user doesn't have table ownership permissions
	pool, err := tc.getSuperuserPool(ctx)
	require.NoError(tc.T, err, "Failed to get superuser pool for table creation")

	for _, query := range queries {
		_, err := pool.Exec(ctx, query)
		require.NoError(tc.T, err, "Failed to create RLS test tables: %v", err)
	}

	// Invalidate the schema cache to ensure the new table schema is picked up
	// This is critical when tests run in parallel and the tasks table is dropped/recreated
	if tc.Server != nil {
		schemaCache := tc.Server.Schema.Cache
		if schemaCache != nil {
			schemaCache.Invalidate()
		}
	}
}

// MailHogMessage represents an email message from MailHog
type MailHogMessage struct {
	ID   string `json:"ID"`
	From struct {
		Mailbox string `json:"Mailbox"`
		Domain  string `json:"Domain"`
	} `json:"From"`
	To []struct {
		Mailbox string `json:"Mailbox"`
		Domain  string `json:"Domain"`
	} `json:"To"`
	Content struct {
		Headers map[string][]string `json:"Headers"`
		Body    string              `json:"Body"`
	} `json:"Content"`
	Created time.Time `json:"Created"`
}

// MailHogResponse represents the MailHog API response
type MailHogResponse struct {
	Total    int              `json:"total"`
	Count    int              `json:"count"`
	Start    int              `json:"start"`
	Messages []MailHogMessage `json:"items"`
}

// GetMailHogEmails queries the MailHog API for sent emails
func (tc *TestContext) GetMailHogEmails() ([]MailHogMessage, error) {
	// Query MailHog API
	mailhogURL := "http://mailhog:8025/api/v2/messages"

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(mailhogURL)
	if err != nil {
		return nil, fmt.Errorf("failed to query MailHog: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("MailHog returned status %d", resp.StatusCode)
	}

	var mailhogResp MailHogResponse
	if err := json.NewDecoder(resp.Body).Decode(&mailhogResp); err != nil {
		return nil, fmt.Errorf("failed to decode MailHog response: %w", err)
	}

	return mailhogResp.Messages, nil
}

// ClearMailHogEmails deletes all emails from MailHog
func (tc *TestContext) ClearMailHogEmails() error {
	mailhogURL := "http://mailhog:8025/api/v1/messages"

	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequest(http.MethodDelete, mailhogURL, nil)
	if err != nil {
		return fmt.Errorf("failed to create delete request: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("failed to delete MailHog messages: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("MailHog delete returned status %d", resp.StatusCode)
	}

	return nil
}

// CleanupStorageFiles deletes test files from local and MinIO storage
func (tc *TestContext) CleanupStorageFiles() {
	// Clean up local storage
	if tc.Config.Storage.Provider == "local" || tc.Config.Storage.LocalPath != "" {
		localPath := tc.Config.Storage.LocalPath
		if localPath != "" && localPath != "/" {
			_ = os.RemoveAll(localPath)
		}
	}

	// Clean up MinIO storage - no cleanup needed for now
	// S3 buckets are ephemeral in test environment

	// Also clean up storage metadata from database
	ctx := context.Background()
	_, _ = tc.DB.Exec(ctx, "TRUNCATE TABLE storage.objects CASCADE")
	_, _ = tc.DB.Exec(ctx, "TRUNCATE TABLE storage.buckets CASCADE")

	// Restore default buckets after cleanup
	_, _ = tc.DB.Exec(ctx, `
		INSERT INTO storage.buckets (id, name, public) VALUES
			('public', 'public', true),
			('temp-files', 'temp-files', false),
			('user-uploads', 'user-uploads', false)
		ON CONFLICT (id) DO NOTHING
	`)
}

// WaitForEmail waits for an email to arrive in MailHog matching a filter
func (tc *TestContext) WaitForEmail(timeout time.Duration, filter func(MailHogMessage) bool) *MailHogMessage {
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		emails, err := tc.GetMailHogEmails()
		if err == nil {
			for _, email := range emails {
				if filter(email) {
					return &email
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}

	return nil
}

// CreateClientKey creates a test client key and returns the plaintext key for use in tests
func (tc *TestContext) CreateClientKey(name string, scopes []string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Verify database connection is alive before proceeding with retry logic
	// This prevents "conn closed" errors in CI environments where connection
	// pool may close idle connections during slow test setup
	const maxRetries = 3
	var healthErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		healthErr = tc.DB.Health(ctx)
		if healthErr == nil {
			// Connection is alive, proceed
			break
		}

		if attempt < maxRetries {
			// Log the failure and retry with exponential backoff
			backoff := time.Duration(1<<uint(attempt-1)) * time.Second // 1s, 2s, 4s
			log.Warn().
				Err(healthErr).
				Int("attempt", attempt).
				Dur("backoff", backoff).
				Msg("Database health check failed in CreateClientKey, retrying...")
			time.Sleep(backoff)
		}
	}
	require.NoError(tc.T, healthErr, "Database connection health check failed after %d attempts", maxRetries)

	// Create client key service (nil settings cache for tests - allows all user keys)
	clientKeyService := auth.NewClientKeyService(tc.DB, nil)

	// Generate client key with provided scopes
	// Use default scopes if none provided (read/write for tables, storage, functions)
	if len(scopes) == 0 {
		scopes = []string{"*"} // All scopes for testing
	}

	keyWithPlaintext, err := clientKeyService.GenerateClientKey(
		ctx,
		name,
		nil, // no description
		nil, // no user association
		scopes,
		1000, // high rate limit for tests
		nil,  // no expiration
	)
	require.NoError(tc.T, err, "Failed to create client key")
	require.NotEmpty(tc.T, keyWithPlaintext.PlaintextKey, "Client key plaintext is empty")

	return keyWithPlaintext.PlaintextKey
}

// CreateAPIKey is deprecated. Use CreateClientKey instead.
// This method is kept for backwards compatibility.
func (tc *TestContext) CreateAPIKey(name string, scopes []string) string {
	return tc.CreateClientKey(name, scopes)
}

// CreateServiceKey creates a test service key and returns the plaintext key for use in tests
// Service keys have elevated privileges and bypass RLS
func (tc *TestContext) CreateServiceKey(name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Verify database connection is alive before proceeding with retry logic
	// This prevents "conn closed" errors in CI environments where connection
	// pool may close idle connections during slow test setup
	const maxRetries = 3
	var healthErr error
	for attempt := 1; attempt <= maxRetries; attempt++ {
		healthErr = tc.DB.Health(ctx)
		if healthErr == nil {
			// Connection is alive, proceed
			break
		}

		if attempt < maxRetries {
			// Log the failure and retry with exponential backoff
			backoff := time.Duration(1<<uint(attempt-1)) * time.Second // 1s, 2s, 4s
			log.Warn().
				Err(healthErr).
				Int("attempt", attempt).
				Dur("backoff", backoff).
				Msg("Database health check failed in CreateServiceKey, retrying...")
			time.Sleep(backoff)
		}
	}
	require.NoError(tc.T, healthErr, "Database connection health check failed after %d attempts", maxRetries)

	// Generate random key bytes
	keyBytes := make([]byte, 32)
	_, err := rand.Read(keyBytes)
	require.NoError(tc.T, err, "Failed to generate random bytes")

	// Format as service key with sk_test_ prefix
	plaintextKey := "sk_test_" + base64.URLEncoding.EncodeToString(keyBytes)

	// Extract prefix (first 16 chars for identification to ensure uniqueness)
	// This includes "sk_test_" plus some random chars to avoid collisions
	keyPrefix := plaintextKey[:16]

	// Hash with bcrypt (cost 10 for tests, faster than production cost 12)
	keyHash, err := bcrypt.GenerateFromPassword([]byte(plaintextKey), 10)
	require.NoError(tc.T, err, "Failed to hash service key")

	// Insert into auth.service_keys table.
	// Use ON CONFLICT to handle duplicate names when tenant_id is NULL
	// (partial unique index auth_service_keys_name_tenant_null_unique).
	// On conflict, update the key hash and prefix so the returned key is valid.
	query := `
		INSERT INTO auth.service_keys (name, description, key_hash, key_prefix, enabled)
		VALUES ($1, $2, $3, $4, true)
		ON CONFLICT (name) WHERE (tenant_id IS NULL)
		DO UPDATE SET key_hash = EXCLUDED.key_hash, key_prefix = EXCLUDED.key_prefix, description = EXCLUDED.description
		RETURNING id
	`

	var keyID uuid.UUID
	err = tc.DB.QueryRow(
		ctx, query,
		name,
		"Test service key for "+name,
		string(keyHash),
		keyPrefix,
	).Scan(&keyID)
	if err != nil {
		// Fallback: use superuser pool to bypass RLS when tc.DB is an
		// RLS-enforced connection (e.g. fluxbase_rls_test user).
		pool, poolErr := tc.getSuperuserPool(ctx)
		if poolErr != nil {
			require.NoError(tc.T, err, "Failed to insert service key (superuser fallback also failed: %v)", poolErr)
		}
		err = pool.QueryRow(
			ctx, query,
			name,
			"Test service key for "+name,
			string(keyHash),
			keyPrefix,
		).Scan(&keyID)
	}
	require.NoError(tc.T, err, "Failed to insert service key")
	require.NotEmpty(tc.T, keyID, "Service key ID is empty")

	return plaintextKey
}

// GenerateAnonKey generates an anonymous JWT token (anon key) for testing
// Anon keys are JWT tokens with role="anon" that allow anonymous access
func (tc *TestContext) GenerateAnonKey() string {
	// Create JWT manager using test config
	jwtManager, err := auth.NewJWTManager(
		tc.Config.Auth.JWTSecret,
		tc.Config.Auth.JWTExpiry,
		tc.Config.Auth.RefreshExpiry,
	)
	require.NoError(tc.T, err, "Failed to create JWT manager")

	// Generate anonymous access token with random user ID
	userID := uuid.New().String()
	token, err := jwtManager.GenerateAnonymousAccessToken(userID)
	require.NoError(tc.T, err, "Failed to generate anon key")
	require.NotEmpty(tc.T, token, "Anon key should not be empty")
	return token
}

// CreateUser creates a regular app user (auth.users) and returns userID and JWT token
// This is an alias for CreateTestUser for clarity
func (tc *TestContext) CreateUser(email, password string) (userID, token string) {
	return tc.CreateTestUser(email, password)
}

// WithJSON is a convenience method to set the request body as JSON
func (r *APIRequest) WithJSON(data interface{}) *APIRequest {
	return r.WithBody(data)
}

// RandomEmail generates a random email address for testing to avoid conflicts
func RandomEmail() string {
	return fmt.Sprintf("test-%s@example.com", uuid.New().String()[:8])
}

// WaitForWebhookServiceReady waits for the webhook trigger service to be ready.
// This ensures the LISTEN subscription is established before triggering events.
// Returns true if ready within timeout, false otherwise.
func (tc *TestContext) WaitForWebhookServiceReady(timeout time.Duration) bool {
	triggerService := tc.Server.Webhook.Trigger
	if triggerService == nil {
		return false
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	return triggerService.WaitForReady(ctx) == nil
}
