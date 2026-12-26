package bundler

import (
	"context"
	"regexp"
	"strings"
	"testing"
)

func TestIsDataFile(t *testing.T) {
	tests := []struct {
		path     string
		expected bool
	}{
		{"_shared/data/countries.geojson", true},
		{"data/file.geojson", true},
		{"file.geojson", true},
		{"file.json", false},
		{"file.ts", false},
		{"file.js", false},
		{"geojson.ts", false},
	}

	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			result := isDataFile(tt.path)
			if result != tt.expected {
				t.Errorf("isDataFile(%q) = %v, want %v", tt.path, result, tt.expected)
			}
		})
	}
}

func TestExtractDataFiles(t *testing.T) {
	sharedModules := map[string]string{
		"_shared/utils.ts":               "export const foo = 1;",
		"_shared/data/countries.geojson": `{"type":"FeatureCollection"}`,
		"_shared/data/timezones.geojson": `{"type":"FeatureCollection"}`,
		"_shared/services/geo.ts":        "import x from '../data/countries.geojson';",
	}

	dataFiles := extractDataFiles(sharedModules)

	if len(dataFiles) != 2 {
		t.Errorf("extractDataFiles returned %d files, want 2", len(dataFiles))
	}

	if _, ok := dataFiles["_shared/data/countries.geojson"]; !ok {
		t.Error("extractDataFiles missing _shared/data/countries.geojson")
	}

	if _, ok := dataFiles["_shared/data/timezones.geojson"]; !ok {
		t.Error("extractDataFiles missing _shared/data/timezones.geojson")
	}
}

func TestLookupDataFile(t *testing.T) {
	dataFiles := map[string]string{
		"_shared/data/countries.geojson": `{"type":"FeatureCollection","name":"countries"}`,
		"_shared/data/timezones.geojson": `{"type":"FeatureCollection","name":"timezones"}`,
	}

	tests := []struct {
		name           string
		importPath     string
		sourceFilePath string
		wantFound      bool
		wantContent    string
	}{
		{
			name:           "exact path",
			importPath:     "_shared/data/countries.geojson",
			sourceFilePath: "",
			wantFound:      true,
			wantContent:    `{"type":"FeatureCollection","name":"countries"}`,
		},
		{
			name:           "relative path from nested file",
			importPath:     "../../data/countries.geojson",
			sourceFilePath: "_shared/services/external/geo.ts",
			wantFound:      true,
			wantContent:    `{"type":"FeatureCollection","name":"countries"}`,
		},
		{
			name:           "relative path from service",
			importPath:     "../data/timezones.geojson",
			sourceFilePath: "_shared/services/geo.ts",
			wantFound:      true,
			wantContent:    `{"type":"FeatureCollection","name":"timezones"}`,
		},
		{
			name:           "relative path with ./",
			importPath:     "./data/countries.geojson",
			sourceFilePath: "_shared/index.ts",
			wantFound:      true,
			wantContent:    `{"type":"FeatureCollection","name":"countries"}`,
		},
		{
			name:           "not found",
			importPath:     "nonexistent.geojson",
			sourceFilePath: "",
			wantFound:      false,
			wantContent:    "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			content := lookupDataFile(tt.importPath, tt.sourceFilePath, dataFiles)
			found := content != ""

			if found != tt.wantFound {
				t.Errorf("lookupDataFile(%q, %q) found=%v, want found=%v",
					tt.importPath, tt.sourceFilePath, found, tt.wantFound)
			}

			if content != tt.wantContent {
				t.Errorf("lookupDataFile(%q, %q) = %q, want %q",
					tt.importPath, tt.sourceFilePath, content, tt.wantContent)
			}
		})
	}
}

func TestInlineDataFiles(t *testing.T) {
	dataFiles := map[string]string{
		"_shared/data/countries.geojson": `{"type":"FeatureCollection"}`,
	}

	tests := []struct {
		name           string
		code           string
		sourceFilePath string
		wantContains   string
		wantNotContain string
	}{
		{
			name:           "inline relative import",
			code:           `import countriesRaw from '../../data/countries.geojson';`,
			sourceFilePath: "_shared/services/external/geo.ts",
			wantContains:   `const countriesRaw = {"type":"FeatureCollection"}`,
			wantNotContain: "import",
		},
		{
			name:           "inline absolute import",
			code:           `import data from '_shared/data/countries.geojson';`,
			sourceFilePath: "main.ts",
			wantContains:   `const data = {"type":"FeatureCollection"}`,
			wantNotContain: "import",
		},
		{
			name:           "preserve non-data imports",
			code:           `import { foo } from './utils.ts';`,
			sourceFilePath: "_shared/index.ts",
			wantContains:   `import { foo } from './utils.ts'`,
			wantNotContain: "const foo",
		},
		{
			name:           "missing file left as-is",
			code:           `import missing from './nonexistent.geojson';`,
			sourceFilePath: "_shared/index.ts",
			wantContains:   `import missing from './nonexistent.geojson'`,
			wantNotContain: "const missing",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := inlineDataFiles(tt.code, tt.sourceFilePath, dataFiles)

			if tt.wantContains != "" && !contains(result, tt.wantContains) {
				t.Errorf("inlineDataFiles result should contain %q, got:\n%s", tt.wantContains, result)
			}

			if tt.wantNotContain != "" && contains(result, tt.wantNotContain) {
				t.Errorf("inlineDataFiles result should NOT contain %q, got:\n%s", tt.wantNotContain, result)
			}
		})
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		(len(s) > 0 && len(substr) > 0 && searchString(s, substr)))
}

func searchString(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// importStatementForShared matches an import or re-export of a _shared/
// module. The bundle keeps esbuild's "// _shared/x.ts" banner comments for the
// modules it inlined, so a plain substring check would not do.
var importStatementForShared = regexp.MustCompile(`(?m)^\s*(?:import|export)[^\n]*_shared/`)

func TestBundleInProcess(t *testing.T) {
	// Bundling must not depend on anything installed on the machine.
	t.Setenv("PATH", "")
	b := NewBundler("")
	b.denoPath = "" // whatever this machine has installed

	t.Run("inlines shared modules and their own imports", func(t *testing.T) {
		code := `import { shared } from "_shared/lib";
export default async () => new Response(shared());`
		shared := map[string]string{
			"_shared/lib.ts": `import { dep } from "./dep";
export const shared = () => "lib:" + dep();`,
			"_shared/dep.ts": `export const dep = () => "déps";`,
		}
		result, err := b.Bundle(context.Background(), code, shared)
		if err != nil {
			t.Fatalf("Bundle: %v", err)
		}
		if !result.IsBundled || result.BundledCode == "" {
			t.Fatalf("not bundled: %+v", result)
		}
		if importStatementForShared.MatchString(result.BundledCode) {
			t.Errorf("shared module import left in bundle:\n%s", result.BundledCode)
		}
		// Non-ASCII text must survive as UTF-8, not as escapes.
		if !strings.Contains(result.BundledCode, `"déps"`) {
			t.Errorf("dependency content missing from bundle:\n%s", result.BundledCode)
		}
		if result.OriginalCode != code {
			t.Errorf("OriginalCode = %q, want the input", result.OriginalCode)
		}
		if NeedsServerBundle(result.BundledCode) {
			t.Errorf("NeedsServerBundle = true for a bundle without remote imports")
		}
	})

	t.Run("leaves remote and node imports to the server", func(t *testing.T) {
		code := `import JSZip from "npm:jszip";
import { Hono } from "jsr:@hono/hono";
import x from "https://example.com/x.ts";
import { bold } from "node:fmt";
import { shared } from "_shared/lib";
export default async () => new Response([typeof JSZip, typeof Hono, typeof x, bold("a"), shared()].join(" "));`
		result, err := b.Bundle(context.Background(), code, map[string]string{
			"_shared/lib.ts": "export const shared = () => \"lib\";",
		})
		if err != nil {
			t.Fatalf("Bundle: %v", err)
		}
		for _, want := range []string{`from "npm:jszip"`, `from "jsr:@hono/hono"`, `from "https://example.com/x.ts"`, `from "node:fmt"`} {
			if !strings.Contains(result.BundledCode, want) {
				t.Errorf("bundle does not keep %s:\n%s", want, result.BundledCode)
			}
		}
		if importStatementForShared.MatchString(result.BundledCode) {
			t.Errorf("shared module import left in bundle:\n%s", result.BundledCode)
		}
		if !NeedsServerBundle(result.BundledCode) {
			t.Errorf("NeedsServerBundle = false for a bundle with npm:, jsr: and https: imports")
		}
		if !result.NeedsServerBundle {
			t.Errorf("NeedsServerBundle = false: without deno the sync must leave this to the server")
		}
	})

	t.Run("reports a module it cannot find", func(t *testing.T) {
		_, err := b.Bundle(context.Background(), `import x from "_shared/nope";`+"\nexport default x;", nil)
		if err == nil {
			t.Fatal("Bundle succeeded for a missing module")
		}
		if !strings.Contains(err.Error(), "bundle failed") || !strings.Contains(err.Error(), "_shared/nope") {
			t.Errorf("error does not name the missing module: %v", err)
		}
	})
}

func TestBundleFinishWithDeno(t *testing.T) {
	b := NewBundler("")
	if b.denoPath == "" {
		t.Skip("Deno not installed, skipping")
	}

	// A package only deno can fetch. This needs the npm registry and is
	// skipped when it cannot be reached, like the server's npm bundling tests.
	code := "import JSZip from \"npm:jszip@3.10.1\";\nexport default async () => new Response(typeof JSZip);\n"
	result, err := b.Bundle(context.Background(), code, nil)
	if err != nil {
		msg := err.Error()
		for _, marker := range []string{"error sending request", "dns", "timed out", "connection refused", "certificate"} {
			if strings.Contains(msg, marker) {
				t.Skipf("npm registry unreachable: %v", err)
			}
		}
		t.Fatalf("Bundle: %v", err)
	}
	if result.NeedsServerBundle {
		t.Fatalf("bundle still needs the server with deno installed:\n%s", result.BundledCode)
	}
	if NeedsServerBundle(result.BundledCode) {
		t.Errorf("remote import left in bundle:\n%s", result.BundledCode)
	}
	if !strings.Contains(result.BundledCode, "registry.npmjs.org/jszip/3.10.1") {
		t.Errorf("npm package content missing from bundle:\n%s", result.BundledCode[:min(400, len(result.BundledCode))])
	}
}

func TestNeedsServerBundle(t *testing.T) {
	cases := []struct {
		name string
		code string
		want bool
	}{
		{"npm package", `import JSZip from "npm:jszip";`, true},
		{"npm side-effect import", `import "npm:jszip";`, true},
		{"pinned npm package", `import x from "npm:jszip@3.10.1";`, true},
		{"jsr package", `import { a } from "jsr:@std/path";`, true},
		{"remote url", `import x from "https://esm.sh/x";`, true},
		{"re-export from npm", `export * from "npm:jszip";`, true},
		{"node builtin", `import { readFileSync } from "node:fs";`, false},
		{"no imports", `export default async () => new Response("ok");`, false},
		{"type-only import of a package", "import type { X } from \"npm:x\";\nexport default 1;", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := NeedsServerBundle(tc.code); got != tc.want {
				t.Errorf("NeedsServerBundle = %v, want %v", got, tc.want)
			}
		})
	}
}
