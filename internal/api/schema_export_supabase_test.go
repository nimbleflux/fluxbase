package api

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/database"
)

// The shape of the whole file is pinned by the golden file and compiled
// against supabase-js's constraints in schema_export_supabase_golden_test.go.
// These tests pin individual rules on small inputs.

func renderOneSchema(t *testing.T, tables []database.TableInfo) string {
	t.Helper()
	return renderSupabaseDatabase([]string{"public"},
		map[string][]database.TableInfo{"public": tables},
		map[string][]database.TableInfo{},
		map[string]map[string][]string{"public": {}})
}

// block returns the text of one named block ("Insert", "Row", ...) of a table,
// from its opening line through its closing brace.
func block(t *testing.T, out, table, name string) string {
	t.Helper()
	start := strings.Index(out, "      "+table+": {\n")
	require.NotEqual(t, -1, start, "table %s not rendered", table)
	start += strings.Index(out[start:], "        "+name+": {\n")
	const closing = "\n        }"
	end := strings.Index(out[start:], closing)
	require.NotEqual(t, -1, end, "block %s of %s not closed", name, table)
	return out[start : start+end+len(closing)]
}

func TestRenderSupabaseDatabase_ColumnTypes(t *testing.T) {
	enums := map[string]map[string][]string{"public": {"post_status": {"draft", "published"}}}
	out := renderSupabaseDatabase([]string{"public"},
		map[string][]database.TableInfo{"public": {{
			Schema: "public",
			Name:   "posts",
			Columns: []database.ColumnInfo{
				{Name: "status", DataType: "post_status"},
				{Name: "views", DataType: "int4", DefaultValue: strPtr("0")},
				{Name: "score", DataType: "int8", IsNullable: true},
				{Name: "payload", DataType: "jsonb", IsNullable: true},
				{Name: "tags", DataType: "_text", IsNullable: true},
				{Name: "created_at", DataType: "timestamptz", DefaultValue: strPtr("now()")},
			},
		}}},
		map[string][]database.TableInfo{}, enums)

	row := block(t, out, "posts", "Row")
	assert.Contains(t, row, "          status: \"draft\" | \"published\"\n", "enums inline as unions")
	assert.Contains(t, row, "          views: number\n")
	assert.Contains(t, row, "          score: string | null\n", "int8 maps to string")
	assert.Contains(t, row, "          payload: Json | null\n", "jsonb maps to Json")
	assert.Contains(t, row, "          tags: string[] | null\n", "_text array maps to string[]")
	assert.Contains(t, row, "          created_at: string\n")
	assert.Contains(t, out, "      post_status: \"draft\" | \"published\"\n", "the Enums block lists the enum")
}

func TestRenderSupabaseDatabase_InsertOptionality(t *testing.T) {
	out := renderOneSchema(t, []database.TableInfo{
		{
			Schema: "public",
			Name:   "profiles",
			Columns: []database.ColumnInfo{
				{Name: "id", DataType: "uuid", IsPrimaryKey: true},
				{Name: "full_name", DataType: "text", IsNullable: true},
			},
			PrimaryKey: []string{"id"},
		},
		{
			Schema: "public",
			Name:   "customers",
			Columns: []database.ColumnInfo{
				{Name: "id", DataType: "int4", IsPrimaryKey: true, IsIdentity: true},
				{Name: "email", DataType: "text"},
			},
			PrimaryKey: []string{"id"},
		},
		{
			Schema: "public",
			Name:   "orders",
			Columns: []database.ColumnInfo{
				{Name: "qty", DataType: "int4"},
				{Name: "amount", DataType: "numeric"},
				{Name: "total", DataType: "numeric", IsGenerated: true},
			},
		},
	})

	profiles := block(t, out, "profiles", "Insert")
	assert.Contains(t, profiles, "          id: string\n", "a primary key without a default is required")
	assert.Contains(t, profiles, "          full_name?: string | null\n", "a nullable column is optional and null-able")

	customers := block(t, out, "customers", "Insert")
	assert.Contains(t, customers, "          id?: number\n", "an identity primary key gets its value from the sequence")

	orders := block(t, out, "orders", "Insert")
	assert.Contains(t, orders, "          qty: number\n", "NOT NULL without a default is required")
	assert.Contains(t, orders, "          total?: string\n", "a generated column is never supplied (numeric maps to string)")
}

func TestRenderSupabaseDatabase_AlwaysEmitsRequiredMembers(t *testing.T) {
	views := map[string][]database.TableInfo{
		"public": {{Schema: "public", Name: "post_stats", Columns: []database.ColumnInfo{{Name: "n", DataType: "int8"}}}},
	}
	out := renderSupabaseDatabase([]string{"public"},
		map[string][]database.TableInfo{"public": {{Schema: "public", Name: "profiles", Columns: []database.ColumnInfo{{Name: "id", DataType: "uuid"}}}}},
		views,
		map[string]map[string][]string{"public": {}})

	assert.Contains(t, out, "    Functions: {\n    }\n", "supabase-js requires Functions on a schema")
	assert.Contains(t, out, "        Relationships: []\n", "supabase-js requires Relationships on a table without foreign keys")

	view := block(t, out, "post_stats", "Row")
	assert.Contains(t, view, "          n: string\n")
	assert.Contains(t, out, "        Relationships: []\n      }\n    }\n    Functions", "a view carries Relationships too")
}

func TestRenderSupabaseDatabase_Relationships(t *testing.T) {
	fk := []database.ForeignKey{
		{Name: "posts_author_id_fkey", ColumnName: "author_id", ReferencedTable: "public.profiles", ReferencedColumn: "id"},
	}
	table := func(indexes ...database.IndexInfo) database.TableInfo {
		return database.TableInfo{
			Schema: "public",
			Name:   "posts",
			Columns: []database.ColumnInfo{
				{Name: "id", DataType: "uuid", IsPrimaryKey: true},
				{Name: "author_id", DataType: "uuid", IsNullable: true, IsForeignKey: true},
			},
			PrimaryKey:  []string{"id"},
			ForeignKeys: fk,
			Indexes:     indexes,
		}
	}

	t.Run("many-to-one", func(t *testing.T) {
		out := renderOneSchema(t, []database.TableInfo{table()})
		assert.Contains(t, out, "            foreignKeyName: \"posts_author_id_fkey\"\n")
		assert.Contains(t, out, "            columns: [\"author_id\"]\n")
		assert.Contains(t, out, "            isOneToOne: false\n")
		assert.Contains(t, out, "            referencedRelation: \"profiles\"\n", "the relation is named as it appears in Tables")
		assert.Contains(t, out, "            referencedColumns: [\"id\"]\n")
	})

	t.Run("one-to-one by a unique index on the foreign key", func(t *testing.T) {
		out := renderOneSchema(t, []database.TableInfo{table(
			database.IndexInfo{Name: "posts_pkey", Columns: []string{"id"}, IsUnique: true, IsPrimary: true},
			database.IndexInfo{Name: "posts_author_id_key", Columns: []string{"author_id"}, IsUnique: true},
		)})
		assert.Contains(t, out, "            isOneToOne: true\n")
	})

	t.Run("a unique index on other columns does not make it one-to-one", func(t *testing.T) {
		out := renderOneSchema(t, []database.TableInfo{table(
			database.IndexInfo{Name: "posts_author_id_created_key", Columns: []string{"author_id", "id"}, IsUnique: true},
		)})
		assert.Contains(t, out, "            isOneToOne: false\n")
	})
}

func TestRenderSupabaseDatabase_EnumFromAnotherSchema(t *testing.T) {
	out := renderSupabaseDatabase([]string{"analytics"},
		map[string][]database.TableInfo{"analytics": {{
			Schema:  "analytics",
			Name:    "events",
			Columns: []database.ColumnInfo{{Name: "mood", DataType: "mood"}},
		}}},
		map[string][]database.TableInfo{},
		map[string]map[string][]string{
			"public":    {"mood": {"sad", "ok", "happy"}},
			"analytics": {},
		})

	assert.Contains(t, out, "          mood: \"sad\" | \"ok\" | \"happy\"\n",
		"information_schema reports the type by bare name, so the lookup spans the requested schemas")
	assert.Contains(t, out, "    Enums: {\n    }\n", "the Enums block still lists only the schema's own enums")
}

func TestRenderSupabaseDatabase_QuotedIdentifiers(t *testing.T) {
	// Schema/table/column names that are not valid TS identifiers must be
	// sanitized so the output parses.
	out := renderOneSchema(t, []database.TableInfo{{
		Schema:  "public",
		Name:    "order-items",
		Columns: []database.ColumnInfo{{Name: "total-price", DataType: "numeric", IsNullable: true}},
	}})
	assert.Contains(t, out, `'order-items': {`)
	assert.Contains(t, out, `'total-price'?: string | null`)
}

func TestSupabaseColumnType_UnknownUserType(t *testing.T) {
	assert.Equal(t, "unknown", supabaseColumnType(database.ColumnInfo{DataType: "geometry"}, nil))
	assert.Equal(t, "unknown", supabaseColumnType(database.ColumnInfo{DataType: "vector"}, nil))
}

func strPtr(s string) *string { return &s }
