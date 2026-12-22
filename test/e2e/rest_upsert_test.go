package e2e

import (
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRESTUpsertGeneratedColumn checks that a GENERATED ALWAYS AS ... STORED
// column stays out of an upsert's SET list. PostgreSQL rejects every value
// written to such a column, including the NULL that the merge-duplicates
// default assigns to columns the payload omits, so before the fix an upsert
// into a table that has one always failed.
//
// The same test pins the merge-duplicates default on a real statement: a
// column the payload leaves out becomes NULL, unless the request asks for
// missing=default, in which case it keeps its value.
func TestRESTUpsertGeneratedColumn(t *testing.T) {
	tc := setupRESTTest(t)
	defer tc.Close()

	tc.ExecuteSQL("DROP TABLE IF EXISTS invoices")
	defer tc.ExecuteSQL("DROP TABLE IF EXISTS invoices")
	tc.ExecuteSQL(`CREATE TABLE invoices (
		sku text PRIMARY KEY,
		qty int NOT NULL DEFAULT 0,
		price numeric(10,2) NOT NULL DEFAULT 0,
		total numeric(10,2) GENERATED ALWAYS AS (qty * price) STORED,
		note text
	);
	ALTER TABLE invoices DISABLE ROW LEVEL SECURITY;
	GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE invoices TO anon, authenticated, service_role, tenant_service;`)

	// The REST API resolves tables through the schema cache.
	if cache := tc.Server.Schema.Cache; cache != nil {
		cache.Invalidate()
	}

	post := func(body interface{}, prefer string) {
		req := tc.NewRequest("POST", "/api/v1/tables/invoices").WithAPIKey(tc.APIKey).WithBody(body)
		if prefer != "" {
			req = req.WithHeader("Prefer", prefer)
		}
		req.Send().AssertStatus(fiber.StatusCreated)
	}

	invoice := func(sku string) map[string]interface{} {
		rows := tc.QuerySQL("SELECT qty, total, note FROM invoices WHERE sku = $1", sku)
		require.Len(t, rows, 1, "invoice %s", sku)
		return rows[0]
	}

	post(map[string]interface{}{"sku": "A1", "qty": 2, "price": 10, "note": "first"}, "")
	require.Equal(t, float64(20), invoice("A1")["total"], "the generated column is computed on insert")

	t.Run("single row, merge-duplicates default", func(t *testing.T) {
		post(map[string]interface{}{"sku": "A1", "qty": 3, "price": 10}, "resolution=merge-duplicates")

		row := invoice("A1")
		assert.Equal(t, float64(30), row["total"], "total follows qty and is never written")
		assert.Nil(t, row["note"], "a column the payload omits is set to NULL")
	})

	t.Run("single row, missing=default", func(t *testing.T) {
		tc.ExecuteSQL("UPDATE invoices SET note = 'kept' WHERE sku = 'A1'")
		post(map[string]interface{}{"sku": "A1", "qty": 4, "price": 10}, "resolution=merge-duplicates, missing=default")

		row := invoice("A1")
		assert.Equal(t, float64(40), row["total"])
		assert.Equal(t, "kept", row["note"], "missing=default leaves omitted columns alone")
	})

	t.Run("batch, merge-duplicates default", func(t *testing.T) {
		post([]map[string]interface{}{
			{"sku": "B2", "qty": 1, "price": 5},
			{"sku": "A1", "qty": 5, "price": 10},
		}, "resolution=merge-duplicates")

		assert.Equal(t, float64(50), invoice("A1")["total"])
		assert.Equal(t, float64(5), invoice("B2")["total"])
		assert.Nil(t, invoice("A1")["note"], "the batch path NULL-fills omitted columns too")
	})
}
