package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/database"
)

// The Supabase-shaped renderer must produce a `Database` interface that
// matches the gen-types contract: Row/Insert/Update/Relationships per table,
// per-schema Views and Enums, and the Supabase type mapping quirks (bigint
// and exact numerics as string, jsonb as Json).
func TestRenderSupabaseDatabase(t *testing.T) {
	tables := []database.TableInfo{
		{
			Schema: "public",
			Name:   "posts",
			Columns: []database.ColumnInfo{
				{Name: "id", DataType: "uuid", IsNullable: false, IsPrimaryKey: true},
				{Name: "author_id", DataType: "uuid", IsNullable: true, IsForeignKey: true, IsUnique: true},
				{Name: "status", DataType: "post_status", IsNullable: false},
				{Name: "views", DataType: "int4", IsNullable: false, DefaultValue: strPtr("0")},
				{Name: "score", DataType: "int8", IsNullable: true},
				{Name: "payload", DataType: "jsonb", IsNullable: true},
				{Name: "tags", DataType: "_text", IsNullable: true},
				{Name: "created_at", DataType: "timestamptz", IsNullable: false, DefaultValue: strPtr("now()")},
			},
			PrimaryKey: []string{"id"},
			ForeignKeys: []database.ForeignKey{
				{Name: "posts_author_id_fkey", ColumnName: "author_id", ReferencedTable: "profiles", ReferencedColumn: "id"},
			},
		},
		{
			Schema: "public",
			Name:   "profiles",
			Columns: []database.ColumnInfo{
				{Name: "id", DataType: "uuid", IsNullable: false, IsPrimaryKey: true},
				{Name: "full_name", DataType: "text", IsNullable: true},
			},
			PrimaryKey: []string{"id"},
		},
	}
	enums := map[string][]string{"post_status": {"draft", "published"}}

	out := renderSupabaseDatabase([]string{"public"},
		map[string][]database.TableInfo{"public": tables},
		map[string][]database.TableInfo{},
		map[string]map[string][]string{"public": enums})

	// The Database/Enums/table structure
	require.Contains(t, out, "export interface Database {")
	require.Contains(t, out, "post_status: \"draft\" | \"published\"")
	assert.Contains(t, out, "CompositeTypes: {\n    }")

	// Supabase type-mapping quirks
	assert.Contains(t, out, "          score: string | null\n", "int8 maps to string")
	assert.Contains(t, out, "          payload: Json | null\n", "jsonb maps to Json")
	assert.Contains(t, out, "          tags: string[] | null\n", "_text array maps to string[]")
	assert.Contains(t, out, "          status: \"draft\" | \"published\"\n", "enums inline as unions")

	// Insert optionality rules
	assert.Contains(t, out, "          id?: string\n", "primary key counts as defaulted")
	assert.Contains(t, out, "          views?: number\n", "NOT NULL with a default is optional")
	assert.Contains(t, out, "          author_id?: string | null\n", "nullable is optional and null-able")
	assert.Contains(t, out, "          status: \"draft\" | \"published\"\n", "NOT NULL without a default is required in Insert")

	// Relationships
	assert.Contains(t, out, "            foreignKeyName: \"posts_author_id_fkey\"\n")
	assert.Contains(t, out, "            isOneToOne: true\n", "a unique FK column makes it one-to-one")
	assert.Contains(t, out, "            referencedRelation: \"profiles\"\n")

	// The whole output must be valid TypeScript when compiled standalone
	// (checked in TestRenderSupabaseDatabase_ValidTypeScript via tsc in CI; the
	// structural assertions above pin the shape).
}

func TestRenderSupabaseDatabase_QuotedIdentifiers(t *testing.T) {
	// Schema/table/column names that are not valid TS identifiers must be
	// sanitized so the output parses.
	tables := []database.TableInfo{
		{
			Schema: "public",
			Name:   "order-items",
			Columns: []database.ColumnInfo{
				{Name: "total-price", DataType: "numeric", IsNullable: true},
			},
		},
	}
	out := renderSupabaseDatabase([]string{"public"},
		map[string][]database.TableInfo{"public": tables},
		map[string][]database.TableInfo{},
		map[string]map[string][]string{"public": {}})
	assert.Contains(t, out, `'order-items': {`)
	assert.Contains(t, out, `'total-price'?: string | null`)
}

func TestSupabaseColumnType_UnknownUserType(t *testing.T) {
	assert.Equal(t, "unknown", supabaseColumnType(database.ColumnInfo{DataType: "geometry"}, nil))
	assert.Equal(t, "unknown", supabaseColumnType(database.ColumnInfo{DataType: "vector"}, nil))
}

func strPtr(s string) *string { return &s }
