package cmd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// genTypesResponse is the JSON the server returns for POST
// /api/v1/admin/schema/export/typescript.
type genTypesResponse struct {
	TypeScript string   `json:"typescript"`
	Schemas    []string `json:"schemas"`
}

var (
	genTypesSchemas []string
	genTypesOutput  string
	genTypesViews   bool
)

var genCmd = &cobra.Command{
	Use:   "gen",
	Short: "Generate code from the database schema",
	Long:  `Generate typed artifacts from the database schema.`,
}

var genTypesCmd = &cobra.Command{
	Use:   "types",
	Short: "Generate types from the database schema",
	Long: `Generate types from the database schema.

Supported dialects:
  typescript  Supabase-shaped Database interface (Tables with
              Row/Insert/Update/Relationships, Views, Enums)

Requires a running Fluxbase server and a dashboard login with instance-admin
access (fluxbase auth login). The schema export route takes a dashboard
token; a service key is not accepted there.`,
}

var genTypesTypeScriptCmd = &cobra.Command{
	Use:     "typescript",
	Aliases: []string{"ts"},
	PreRunE: requireAuth,
	Short:   "Generate the Supabase-shaped Database interface",
	Long: `Generate the Supabase-shaped Database interface from the live schema.

Output mirrors the supabase gen types typescript contract: per-table
Row/Insert/Update/Relationships, Views (Row), Enums, and a Json type alias,
shaped to pass createClient<Database>() from @supabase/supabase-js.

Not generated yet: Functions (RPC) and CompositeTypes. Both are emitted
empty, which is what supabase-js requires of a Database either way.
Write the file next to your code and commit it:

  fluxbase gen types typescript --output lib/database.types.ts`,
	Example: `  # Types for the public schema, to stdout
  fluxbase gen types typescript

  # Multiple schemas, written to a file
  fluxbase gen types typescript --schema public --schema wayli --output lib/database.types.ts`,
	RunE: runGenTypesTypeScript,
}

func runGenTypesTypeScript(cmd *cobra.Command, args []string) error {
	ctx := context.Background()

	schemas := genTypesSchemas
	if len(schemas) == 0 {
		schemas = []string{"public"}
	}

	body := map[string]interface{}{
		"schemas":       schemas,
		"format":        "supabase",
		"include_views": genTypesViews,
	}

	var result genTypesResponse
	if err := apiClient.DoPost(ctx, "/api/v1/admin/schema/export/typescript", body, &result); err != nil {
		return fmt.Errorf("failed to export types (requires a running server and admin access): %w", err)
	}

	if genTypesOutput == "" {
		fmt.Print(result.TypeScript)
		return nil
	}

	if dir := filepath.Dir(genTypesOutput); dir != "." {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			return fmt.Errorf("failed to create output directory: %w", err)
		}
	}
	if err := os.WriteFile(genTypesOutput, []byte(result.TypeScript), 0o600); err != nil {
		return fmt.Errorf("failed to write output: %w", err)
	}

	formatter.PrintSuccess(fmt.Sprintf("TypeScript types written to %s (schemas: %s)",
		genTypesOutput, strings.Join(result.Schemas, ", ")))
	return nil
}

func init() {
	// Persistent on `gen types`, so the dialect under it inherits the flag.
	// A local flag on the parent is invisible to the command that runs.
	genTypesCmd.PersistentFlags().StringSliceVar(&genTypesSchemas, "schema", []string{"public"},
		"Schemas to include (repeatable)")
	// The --output FILE flag lives on the executing command (a local flag
	// shadows the root's persistent --output format flag for this command).
	genTypesTypeScriptCmd.Flags().StringVar(&genTypesOutput, "output", "",
		"Write to a file instead of stdout")
	genTypesTypeScriptCmd.Flags().BoolVar(&genTypesViews, "views", true,
		"Include view types")
	genTypesCmd.AddCommand(genTypesTypeScriptCmd)
	genCmd.AddCommand(genTypesCmd)
}
