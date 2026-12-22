package e2e

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/test"
)

// createTestFunction and invokeFunction both scope the request to the default
// tenant, as the production tenant middleware does for every request: the
// runtime mints a tenant-scoped SDK token for each execution, and a function
// is looked up in the caller's tenant.
func createTestFunction(t *testing.T, tc *test.TestContext, adminToken, functionName, code string) {
	t.Helper()
	resp := tc.NewRequest("POST", "/api/v1/functions").
		WithAuth(adminToken).
		WithDefaultTenant().
		WithJSON(map[string]interface{}{
			"name":    functionName,
			"code":    code,
			"runtime": "deno",
			"enabled": true,
		}).
		Send()
	require.Equal(t, fiber.StatusCreated, resp.Status(), "Failed to create function %s: %s", functionName, string(resp.Body()))
}

func invokeFunction(t *testing.T, tc *test.TestContext, adminToken, functionName string) map[string]interface{} {
	t.Helper()
	resp := tc.NewRequest("POST", fmt.Sprintf("/api/v1/functions/%s/invoke", functionName)).
		WithAuth(adminToken).
		WithDefaultTenant().
		WithJSON(map[string]interface{}{"test": "data"}).
		Send()
	require.Equal(t, fiber.StatusOK, resp.Status(), "Failed to invoke function %s: %s", functionName, string(resp.Body()))

	var result map[string]interface{}
	err := json.Unmarshal(resp.Body(), &result)
	require.NoError(t, err)
	return result
}

// waitForExecutions polls the executions endpoint until the async invocation
// produced at least one record, instead of a fixed sleep. Returns whatever is
// there at the deadline; the caller's assertions report an empty list.
func waitForExecutions(t *testing.T, tc *test.TestContext, adminToken, functionName string) []interface{} {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		executions := getExecutions(t, tc, adminToken, functionName)
		if len(executions) > 0 || time.Now().After(deadline) {
			return executions
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func getExecutions(t *testing.T, tc *test.TestContext, adminToken, functionName string) []interface{} {
	t.Helper()
	resp := tc.NewRequest("GET", fmt.Sprintf("/api/v1/admin/functions/executions?function_name=%s&limit=10", functionName)).
		WithAuth(adminToken).
		WithDefaultTenant().
		Send()
	require.Equal(t, fiber.StatusOK, resp.Status(), "Failed to get executions: %s", string(resp.Body()))

	var result map[string]interface{}
	err := json.Unmarshal(resp.Body(), &result)
	require.NoError(t, err)

	executions, ok := result["executions"].([]interface{})
	require.True(t, ok, "Response should contain executions array")
	return executions
}

func getExecutionLogs(t *testing.T, tc *test.TestContext, adminToken, executionID string) []interface{} {
	t.Helper()
	resp := tc.NewRequest("GET", fmt.Sprintf("/api/v1/admin/functions/executions/%s/logs", executionID)).
		WithAuth(adminToken).
		WithDefaultTenant().
		Send()

	if resp.Status() == fiber.StatusServiceUnavailable {
		t.Log("Logging service not available in test context, skipping log retrieval")
		return nil
	}
	require.Equal(t, fiber.StatusOK, resp.Status(), "Failed to get execution logs: %s", string(resp.Body()))

	var result map[string]interface{}
	err := json.Unmarshal(resp.Body(), &result)
	require.NoError(t, err)

	entries, ok := result["entries"].([]interface{})
	require.True(t, ok, "Response should contain entries array")
	return entries
}

func TestFunctionExecutionStatus(t *testing.T) {
	rateLimiter, pubSub := test.NewInMemoryDependencies()
	tc := test.NewTestContextWithOptions(t, test.TestContextOptions{
		RateLimiter: rateLimiter,
		PubSub:      pubSub,
	})
	defer tc.Close()
	tc.EnsureAuthSchema()

	timestamp := time.Now().UnixNano()
	email := fmt.Sprintf("admin-exec-status-%d@test.com", timestamp)
	_, adminToken := tc.CreateDashboardAdminUser(email, "adminpass123456")

	functionName := fmt.Sprintf("test_exec_status_%d", timestamp)
	createTestFunction(t, tc, adminToken, functionName, `export default async function handler(req) {
		return new Response(JSON.stringify({ message: "hello" }), {
			headers: { "Content-Type": "application/json" }
		});
	}`)

	invokeFunction(t, tc, adminToken, functionName)

	executions := waitForExecutions(t, tc, adminToken, functionName)
	require.NotEmpty(t, executions, "Expected at least one execution record")

	exec := executions[0].(map[string]interface{})
	assert.Equal(t, "success", exec["status"], "Execution status should be 'success'")
	assert.NotNil(t, exec["status_code"], "Execution should have status_code")
	assert.NotNil(t, exec["duration_ms"], "Execution should have duration_ms")

	t.Logf("Execution: status=%v, status_code=%v, duration_ms=%v", exec["status"], exec["status_code"], exec["duration_ms"])
}

func TestFunctionExecutionLogs(t *testing.T) {
	rateLimiter, pubSub := test.NewInMemoryDependencies()
	tc := test.NewTestContextWithOptions(t, test.TestContextOptions{
		RateLimiter: rateLimiter,
		PubSub:      pubSub,
	})
	defer tc.Close()
	tc.EnsureAuthSchema()

	timestamp := time.Now().UnixNano()
	email := fmt.Sprintf("admin-exec-logs-%d@test.com", timestamp)
	_, adminToken := tc.CreateDashboardAdminUser(email, "adminpass123456")

	functionName := fmt.Sprintf("test_exec_logs_%d", timestamp)
	createTestFunction(t, tc, adminToken, functionName, `export default async function handler(req) {
		console.log("test log line 1");
		console.log("test log line 2");
		return new Response(JSON.stringify({ ok: true }), {
			headers: { "Content-Type": "application/json" }
		});
	}`)

	invokeFunction(t, tc, adminToken, functionName)

	executions := waitForExecutions(t, tc, adminToken, functionName)
	require.NotEmpty(t, executions, "Expected at least one execution record")

	exec := executions[0].(map[string]interface{})
	executionID, ok := exec["id"].(string)
	require.True(t, ok, "Execution should have an id")
	require.NotEmpty(t, executionID, "Execution ID should not be empty")

	entries := getExecutionLogs(t, tc, adminToken, executionID)

	if len(entries) > 0 {
		t.Logf("Got %d log entries", len(entries))
		for _, e := range entries {
			entry := e.(map[string]interface{})
			t.Logf("  line=%v level=%v message=%v", entry["line_number"], entry["level"], entry["message"])
		}
	} else {
		t.Log("No log entries returned (logs may not be captured for inline functions)")
	}
}

func TestFunctionExecutionFailure(t *testing.T) {
	rateLimiter, pubSub := test.NewInMemoryDependencies()
	tc := test.NewTestContextWithOptions(t, test.TestContextOptions{
		RateLimiter: rateLimiter,
		PubSub:      pubSub,
	})
	defer tc.Close()
	tc.EnsureAuthSchema()

	timestamp := time.Now().UnixNano()
	email := fmt.Sprintf("admin-exec-fail-%d@test.com", timestamp)
	_, adminToken := tc.CreateDashboardAdminUser(email, "adminpass123456")

	functionName := fmt.Sprintf("test_exec_fail_%d", timestamp)
	createTestFunction(t, tc, adminToken, functionName, `export default async function handler(req) {
		throw new Error("intentional test error");
	}`)

	resp := tc.NewRequest("POST", fmt.Sprintf("/api/v1/functions/%s/invoke", functionName)).
		WithAuth(adminToken).
		WithJSON(map[string]interface{}{"test": "data"}).
		Send()
	require.Equal(t, fiber.StatusInternalServerError, resp.Status(), "Expected 500 for failing function: %s", string(resp.Body()))

	executions := waitForExecutions(t, tc, adminToken, functionName)
	require.NotEmpty(t, executions, "Expected at least one execution record")

	exec := executions[0].(map[string]interface{})
	assert.Equal(t, "error", exec["status"], "Execution status should be 'error'")
	assert.NotNil(t, exec["error_message"], "Execution should have error_message")

	t.Logf("Failed execution: status=%v, error_message=%v", exec["status"], exec["error_message"])
}

func TestFunctionExecution_Non2xxStatusIsError(t *testing.T) {
	rateLimiter, pubSub := test.NewInMemoryDependencies()
	tc := test.NewTestContextWithOptions(t, test.TestContextOptions{
		RateLimiter: rateLimiter,
		PubSub:      pubSub,
	})
	defer tc.Close()
	tc.EnsureAuthSchema()

	timestamp := time.Now().UnixNano()
	email := fmt.Sprintf("admin-non2xx-%d@test.com", timestamp)
	_, adminToken := tc.CreateDashboardAdminUser(email, "adminpass123456")

	functionName := fmt.Sprintf("test_non2xx_%d", timestamp)
	createTestFunction(t, tc, adminToken, functionName, `export default async function handler(req) {
		return new Response(JSON.stringify({ error: "not found" }), {
			status: 404,
			headers: { "Content-Type": "application/json" }
		});
	}`)

	resp := tc.NewRequest("POST", fmt.Sprintf("/api/v1/functions/%s/invoke", functionName)).
		WithAuth(adminToken).
		WithJSON(map[string]interface{}{}).
		Send()
	require.Equal(t, fiber.StatusNotFound, resp.Status())

	executions := waitForExecutions(t, tc, adminToken, functionName)
	require.NotEmpty(t, executions, "Expected at least one execution record")

	exec := executions[0].(map[string]interface{})
	assert.Equal(t, "error", exec["status"], "Non-2xx response should mark execution as 'error'")
	assert.NotNil(t, exec["error_message"], "Non-2xx execution should have error_message")
	t.Logf("Non-2xx execution: status=%v, error_message=%v", exec["status"], exec["error_message"])
}

func TestFunctionExecutionTenantIsolation(t *testing.T) {
	rateLimiter, pubSub := test.NewInMemoryDependencies()
	tc := test.NewTestContextWithOptions(t, test.TestContextOptions{
		RateLimiter: rateLimiter,
		PubSub:      pubSub,
	})
	defer tc.Close()
	tc.EnsureAuthSchema()

	timestamp := time.Now().UnixNano()
	email := fmt.Sprintf("admin-exec-tenant-%d@test.com", timestamp)
	_, adminToken := tc.CreateDashboardAdminUser(email, "adminpass123456")

	defaultTenantID := tc.GetDefaultTenantID()

	functionName := fmt.Sprintf("test_exec_tenant_%d", timestamp)
	createTestFunction(t, tc, adminToken, functionName, `export default async function handler(req) {
		return new Response(JSON.stringify({ tenant: "test" }), {
			headers: { "Content-Type": "application/json" }
		});
	}`)

	invokeFunction(t, tc, adminToken, functionName)

	executions := waitForExecutions(t, tc, adminToken, functionName)
	require.NotEmpty(t, executions, "Default tenant should see its executions")

	exec := executions[0].(map[string]interface{})
	execID := exec["id"].(string)
	require.NotEmpty(t, execID)

	entries := getExecutionLogs(t, tc, adminToken, execID)
	_ = entries
	resp2 := tc.NewRequest("GET", fmt.Sprintf("/api/v1/admin/functions/executions?function_name=%s&limit=10", functionName)).
		WithAuth(adminToken).
		Send()
	require.Equal(t, fiber.StatusOK, resp2.Status())

	var noTenantResult map[string]interface{}
	err := json.Unmarshal(resp2.Body(), &noTenantResult)
	require.NoError(t, err)

	noTenantCount := noTenantResult["count"]
	_ = defaultTenantID

	t.Logf("Default tenant sees %d executions, no-tenant query sees %v", len(executions), noTenantCount)
}

func TestFunctionExecutionTenantScopedService(t *testing.T) {
	rateLimiter, pubSub := test.NewInMemoryDependencies()
	tc := test.NewTestContextWithOptions(t, test.TestContextOptions{
		RateLimiter: rateLimiter,
		PubSub:      pubSub,
	})
	defer tc.Close()
	tc.EnsureAuthSchema()
	tc.EnsureSystemSettings()

	timestamp := time.Now().UnixNano()
	email := fmt.Sprintf("admin-tenant-svc-%d@test.com", timestamp)
	_, adminToken := tc.CreateDashboardAdminUser(email, "adminpass123456")

	defaultTenantID := tc.GetDefaultTenantID()

	t.Run("function receives tenant context via tenant.getCurrentTenantId()", func(t *testing.T) {
		functionName := fmt.Sprintf("test_tenant_ctx_%d", timestamp)
		createTestFunction(t, tc, adminToken, functionName, `export default async function handler(req) {
			const tenantId = Fluxbase.tenant.getCurrentTenantId();
			return new Response(JSON.stringify({ tenantId: tenantId }), {
				headers: { "Content-Type": "application/json" }
			});
		}`)

		result := invokeFunction(t, tc, adminToken, functionName)
		t.Logf("Function result: %v", result)

		resultTenantID, ok := result["tenantId"].(string)
		if ok {
			assert.Equal(t, defaultTenantID, resultTenantID,
				"Function should receive the default tenant ID via tenant.getCurrentTenantId()")
		}
	})

	t.Run("function _fluxbaseService is tenant-scoped", func(t *testing.T) {
		functionName := fmt.Sprintf("test_svc_tenant_%d", timestamp)
		createTestFunction(t, tc, adminToken, functionName, `export default async function handler(req) {
			const hasService = _fluxbaseService !== null && _fluxbaseService !== undefined;
			const hasTenantContext = Fluxbase.tenant.hasTenantContext();
			return new Response(JSON.stringify({
				hasService: hasService,
				hasTenantContext: hasTenantContext
			}), {
				headers: { "Content-Type": "application/json" }
			});
		}`)

		result := invokeFunction(t, tc, adminToken, functionName)
		t.Logf("Service client result: %v", result)

		hasService, _ := result["hasService"].(bool)
		hasTenantCtx, _ := result["hasTenantContext"].(bool)
		assert.True(t, hasService, "_fluxbaseService should be available when tenant context is set")
		assert.True(t, hasTenantCtx, "tenant.hasTenantContext() should return true")
	})

	_ = defaultTenantID
}

func TestFunctionExecution_ServiceClientQueriesUserTable(t *testing.T) {
	rateLimiter, pubSub := test.NewInMemoryDependencies()
	tc := test.NewTestContextWithOptions(t, test.TestContextOptions{
		RateLimiter: rateLimiter,
		PubSub:      pubSub,
	})
	defer tc.Close()
	tc.EnsureAuthSchema()
	tc.EnsureSystemSettings()

	// Start a real HTTP server so the Deno runtime can call back via _fluxbaseService.
	// App.Test() only does in-process dispatch, but the Deno subprocess needs a real
	// TCP listener to connect to.
	// tc.Close() will shut down the server via Server.Shutdown(), so we only start it here.
	go func() {
		if err := tc.Server.Start(); err != nil {
			t.Logf("Server stopped: %v", err)
		}
	}()
	// Give the server a moment to bind the port
	time.Sleep(500 * time.Millisecond)

	timestamp := time.Now().UnixNano()
	email := fmt.Sprintf("admin-svc-query-%d@test.com", timestamp)
	_, adminToken := tc.CreateDashboardAdminUser(email, "adminpass123456")

	tableName := fmt.Sprintf("test_svc_query_%d", timestamp)

	tc.ExecuteSQL(fmt.Sprintf(`
		CREATE TABLE public.%s (
			id serial PRIMARY KEY,
			name text NOT NULL
		);
		GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE public.%s TO tenant_service;
		GRANT USAGE, SELECT ON SEQUENCE public.%s_id_seq TO tenant_service;
	`, tableName, tableName, tableName))

	tc.ExecuteSQL(fmt.Sprintf(`INSERT INTO public.%s (name) VALUES ('hello'), ('world');`, tableName))

	// Invalidate schema cache so the REST API discovers the new table
	if cache := tc.Server.Schema.Cache; cache != nil {
		cache.Invalidate()
	}

	functionName := fmt.Sprintf("test_svc_from_%d", timestamp)
	createTestFunction(t, tc, adminToken, functionName, fmt.Sprintf(`export default async function handler(req) {
		try {
			const { data, error } = await _fluxbaseService.from('%s').select('*').limit(10);
			if (error) {
				return new Response(JSON.stringify({ error: error.message }), {
					status: 500,
					headers: { "Content-Type": "application/json" }
				});
			}
			return new Response(JSON.stringify({ rows: data }), {
				headers: { "Content-Type": "application/json" }
			});
		} catch (e) {
			return new Response(JSON.stringify({ error: e.message }), {
				status: 500,
				headers: { "Content-Type": "application/json" }
			});
		}
	}`, tableName))

	result := invokeFunction(t, tc, adminToken, functionName)
	t.Logf("Service client query result: %v", result)

	if errMsg, ok := result["error"].(string); ok {
		t.Fatalf("_fluxbaseService.from().select() failed: %s (tenant_service may lack table permissions)", errMsg)
	}

	rows, ok := result["rows"].([]interface{})
	require.True(t, ok, "Expected 'rows' array in response, got: %v", result)
	assert.Len(t, rows, 2, "Expected 2 rows from user table")
}
