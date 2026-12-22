package api

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/database"
)

// supabaseTypesFixture is a schema with every column kind the generated types
// make a decision about: nullable, defaulted, NOT NULL without a default, a
// primary key with and without a default, an identity primary key, a generated
// column, an enum, an array, a bigint, a unique foreign key (one-to-one), an
// identifier that needs quoting, and an enum used from another schema.
type supabaseTypesFixtureSchema struct {
	schemas []string
	tables  map[string][]database.TableInfo
	views   map[string][]database.TableInfo
	enums   map[string]map[string][]string
}

func supabaseTypesFixture() supabaseTypesFixtureSchema {
	public := []database.TableInfo{
		{
			Schema:     "public",
			Name:       "profiles",
			Columns:    []database.ColumnInfo{{Name: "id", DataType: "uuid", IsPrimaryKey: true}, {Name: "full_name", DataType: "text", IsNullable: true}},
			PrimaryKey: []string{"id"},
			Indexes:    []database.IndexInfo{{Name: "profiles_pkey", Columns: []string{"id"}, IsUnique: true, IsPrimary: true}},
		},
		{
			Schema: "public",
			Name:   "posts",
			Columns: []database.ColumnInfo{
				{Name: "id", DataType: "uuid", IsPrimaryKey: true, DefaultValue: strPtr("gen_random_uuid()")},
				{Name: "author_id", DataType: "uuid", IsNullable: true, IsForeignKey: true},
				{Name: "status", DataType: "post_status"},
				{Name: "views", DataType: "int4", DefaultValue: strPtr("0")},
				{Name: "score", DataType: "int8", IsNullable: true},
				{Name: "tags", DataType: "_text", IsNullable: true},
				{Name: "created_at", DataType: "timestamptz", DefaultValue: strPtr("now()")},
			},
			PrimaryKey: []string{"id"},
			ForeignKeys: []database.ForeignKey{
				{Name: "posts_author_id_fkey", ColumnName: "author_id", ReferencedTable: "public.profiles", ReferencedColumn: "id"},
			},
			Indexes: []database.IndexInfo{
				{Name: "posts_pkey", Columns: []string{"id"}, IsUnique: true, IsPrimary: true},
				{Name: "posts_author_id_key", Columns: []string{"author_id"}, IsUnique: true},
			},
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
				{Name: "id", DataType: "int4", IsPrimaryKey: true, DefaultValue: strPtr("nextval('orders_id_seq'::regclass)")},
				{Name: "qty", DataType: "int4"},
				{Name: "amount", DataType: "numeric"},
				{Name: "total", DataType: "numeric", IsGenerated: true},
				{Name: "note", DataType: "text", IsNullable: true},
			},
			PrimaryKey: []string{"id"},
		},
		{
			Schema:  "public",
			Name:    "order-items",
			Columns: []database.ColumnInfo{{Name: "total-price", DataType: "numeric", IsNullable: true}},
		},
	}
	analytics := []database.TableInfo{
		{
			Schema:  "analytics",
			Name:    "events",
			Columns: []database.ColumnInfo{{Name: "id", DataType: "int8", IsPrimaryKey: true, DefaultValue: strPtr("1")}, {Name: "mood", DataType: "mood"}, {Name: "kind", DataType: "text"}},
		},
	}
	views := map[string][]database.TableInfo{
		"public": {{Schema: "public", Name: "post_stats", Columns: []database.ColumnInfo{{Name: "author_id", DataType: "uuid", IsNullable: true}, {Name: "post_count", DataType: "int8"}}}},
	}
	enums := map[string]map[string][]string{
		"public":    {"post_status": {"draft", "published"}, "mood": {"sad", "ok", "happy"}},
		"analytics": {},
	}

	// Schemas are passed unsorted on purpose: the output is.
	return supabaseTypesFixtureSchema{
		schemas: []string{"analytics", "public"},
		tables:  map[string][]database.TableInfo{"public": public, "analytics": analytics},
		views:   views,
		enums:   enums,
	}
}

func renderSupabaseTypesFixture() string {
	f := supabaseTypesFixture()
	return renderSupabaseDatabase(f.schemas, f.tables, f.views, f.enums)
}

const supabaseTypesTestdata = "testdata/supabase_types"

// TestRenderSupabaseDatabase_MatchesGoldenFile pins the rendered text. The
// file doubles as the input of the compile test below, and it is what
// `fluxbase gen types typescript` hands to a supabase-js project, so a change
// to it should be seen in review. Regenerate with UPDATE_GOLDEN=1.
func TestRenderSupabaseDatabase_MatchesGoldenFile(t *testing.T) {
	path := filepath.Join(supabaseTypesTestdata, "database.types.ts")
	got := renderSupabaseTypesFixture()

	if os.Getenv("UPDATE_GOLDEN") == "1" {
		require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
		t.Logf("golden file updated: %s", path)
		return
	}

	want, err := os.ReadFile(path)
	require.NoError(t, err, "golden file missing; regenerate with UPDATE_GOLDEN=1")
	require.Equal(t, string(want), got, "renderer output changed; regenerate with UPDATE_GOLDEN=1 if that is intended")
}

// TestRenderSupabaseDatabase_CompilesWithSupabaseJs compiles the render with
// consumer.ts, which asserts the constraints supabase-js puts on a Database
// (see generic_types.ts). Parsing is not the bar: a Database that lacks a
// member supabase-js requires still compiles in createClient<Database>(), but
// the client degrades to untyped and no query is checked any more.
//
// Skipped when no TypeScript compiler is installed (bun install provides one
// in sdk/ and admin/).
func TestRenderSupabaseDatabase_CompilesWithSupabaseJs(t *testing.T) {
	tsc, runner, ok := findTypeScriptCompiler()
	if !ok {
		t.Skip("TypeScript compiler not found; run `bun install`")
	}

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "database.types.ts"), []byte(renderSupabaseTypesFixture()), 0o644))
	for _, name := range []string{"generic_types.ts", "consumer.ts", "tsconfig.json"} {
		content, err := os.ReadFile(filepath.Join(supabaseTypesTestdata, name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), content, 0o644))
	}

	out, err := exec.Command(runner, tsc, "-p", dir).CombinedOutput()
	require.NoError(t, err, "generated types do not satisfy the supabase-js constraints:\n%s", out)
}

// findTypeScriptCompiler locates tsc in the repo's installed workspaces and a
// runtime for it: node, or bun, which runs tsc's script as well.
func findTypeScriptCompiler() (tsc, runner string, ok bool) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		return "", "", false
	}
	for _, workspace := range []string{"sdk", "admin", "."} {
		candidate := filepath.Join(root, workspace, "node_modules", "typescript", "bin", "tsc")
		if _, err := os.Stat(candidate); err == nil {
			tsc = candidate
			break
		}
	}
	if tsc == "" {
		return "", "", false
	}
	for _, candidate := range []string{"node", "bun"} {
		if path, err := exec.LookPath(candidate); err == nil {
			return tsc, path, true
		}
	}
	return "", "", false
}
