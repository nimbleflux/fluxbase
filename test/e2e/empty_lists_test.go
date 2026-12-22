package e2e

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/test"
)

// Empty listings are JSON arrays, not null: SDKs and the admin UI iterate them.
// Each of these used to encode a nil slice.
func TestEmptyListings_AreArrays(t *testing.T) {
	rateLimiter, pubSub := test.NewInMemoryDependencies()
	tc := test.NewTestContextWithOptions(t, test.TestContextOptions{
		RateLimiter: rateLimiter,
		PubSub:      pubSub,
	})
	defer tc.Close()

	adminEmail := "admin-" + test.RandomEmail()
	_, adminToken := tc.CreateDashboardAdminUser(adminEmail, "password123")
	serviceKey := tc.CreateServiceKey("empty-lists")

	// A fresh bucket holds no objects.
	bucket := fmt.Sprintf("empty-%d", time.Now().UnixNano())
	tc.NewRequest("POST", "/api/v1/storage/buckets/"+bucket).
		WithServiceKey(serviceKey).
		Send().
		AssertStatus(fiber.StatusCreated)
	assertArrayField(t, tc.NewRequest("GET", "/api/v1/storage/"+bucket).WithServiceKey(serviceKey).Send(), "objects")

	// A fresh schema holds no tables.
	schema := fmt.Sprintf("empty_%d", time.Now().UnixNano())
	tc.ExecuteSQLAsSuperuser("CREATE SCHEMA " + schema)
	t.Cleanup(func() { tc.ExecuteSQLAsSuperuser("DROP SCHEMA IF EXISTS " + schema + " CASCADE") })
	assertArrayField(t, tc.NewRequest("GET", "/api/v1/admin/ddl/tables?schema="+schema).WithAuth(adminToken).Send(), "tables")
	assertArrayField(t, tc.NewRequest("GET", "/api/v1/admin/ddl/schemas").WithAuth(adminToken).Send(), "schemas")

	// A new instance has no buckets visible to an ordinary dashboard admin.
	assertArrayField(t, tc.NewRequest("GET", "/api/v1/storage/buckets").WithAuth(adminToken).Send(), "buckets")
}

// assertArrayField fails unless the response is a 200 JSON object whose field
// is an array.
func assertArrayField(t *testing.T, resp *test.APIResponse, field string) {
	t.Helper()
	require.Equal(t, fiber.StatusOK, resp.Status(), "%s: status %d: %s", field, resp.Status(), string(resp.Body()))

	var body map[string]interface{}
	require.NoError(t, json.Unmarshal(resp.Body(), &body), "%s: body is not a JSON object: %s", field, string(resp.Body()))
	_, isArray := body[field].([]interface{})
	require.True(t, isArray, "%s must be an array, got %s", field, string(resp.Body()))
}
