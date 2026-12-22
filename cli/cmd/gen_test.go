package cmd

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// runGenTypesTypeScriptAsBinary runs `gen types typescript` the way the
// binary does: through the root command, so flag parsing and PreRunE are the
// real ones. A test that calls runGenTypesTypeScript directly cannot see a
// flag cobra rejects before the command ever runs.
func runGenTypesTypeScriptAsBinary(t *testing.T, args []string, handler http.HandlerFunc) {
	t.Helper()

	server, _, cleanup := setupTestEnvWithHandler(t, handler)
	// PreRunE replaces the package client with one built from config/env.
	// Point that one at the same stub.
	t.Setenv("FLUXBASE_SERVER", server.URL)
	t.Setenv("FLUXBASE_TOKEN", "test-token")

	// Keep initializeClient's LoadOrCreate away from the developer's config.
	prevCfgFile := cfgFile
	cfgFile = filepath.Join(t.TempDir(), "config.yaml")

	rootCmd.SetArgs(append([]string{"gen", "types", "typescript"}, args...))

	t.Cleanup(func() {
		cfgFile = prevCfgFile
		rootCmd.SetArgs(nil)
		genTypesSchemas = []string{"public"}
		cleanup()
	})

	require.NoError(t, rootCmd.Execute())
}

func TestGenTypesTypeScript_SchemaFlagReachesTheServer(t *testing.T) {
	var body map[string]any
	out := filepath.Join(t.TempDir(), "database.types.ts")

	runGenTypesTypeScriptAsBinary(t,
		[]string{"--schema", "public", "--schema", "wayli", "--output", out},
		func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodPost, r.Method)
			assert.Equal(t, "/api/v1/admin/schema/export/typescript", r.URL.Path)
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			respondJSON(w, http.StatusOK, map[string]any{
				"typescript": "export interface Database {}\n",
				"schemas":    []string{"public", "wayli"},
			})
		})

	assert.Equal(t, []any{"public", "wayli"}, body["schemas"], "--schema is repeatable and reaches the request")
	assert.Equal(t, "supabase", body["format"])

	written, err := os.ReadFile(out)
	require.NoError(t, err)
	assert.Equal(t, "export interface Database {}\n", string(written))
}

func TestGenTypesTypeScript_DefaultsToThePublicSchema(t *testing.T) {
	var body map[string]any

	runGenTypesTypeScriptAsBinary(t, nil, func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		respondJSON(w, http.StatusOK, map[string]any{
			"typescript": "export interface Database {}\n",
			"schemas":    []string{"public"},
		})
	})

	assert.Equal(t, []any{"public"}, body["schemas"])
}
