// Package bundler provides client-side bundling for edge functions and jobs.
package bundler

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/evanw/esbuild/pkg/api"
)

// dataFileExtensions lists file extensions that should be inlined as JSON data
// These are data files that esbuild/deno bundle don't have built-in loaders for
var dataFileExtensions = []string{".geojson"}

// Bundler handles bundling edge functions with npm dependencies
type Bundler struct {
	denoPath  string // Where deno is installed, or "" (see NewBundler)
	sourceDir string // Original source directory for resolving relative imports
}

// BundleResult contains the result of a bundling operation
type BundleResult struct {
	BundledCode  string
	OriginalCode string
	IsBundled    bool
	Error        string

	// NeedsServerBundle is set when the bundle still imports npm:, jsr: or
	// http(s): modules because deno is not installed to inline them. The sync
	// sends such code with is_bundled=false, and the server's bundler finishes
	// it.
	NeedsServerBundle bool
}

// BlockedPackages contains npm packages that are not allowed for security reasons
var BlockedPackages = []string{
	"child_process",
	"node:child_process",
	"vm",
	"node:vm",
	"fs",
	"node:fs",
	"process",
	"node:process",
}

// NewBundler creates a new bundler instance.
// sourceDir is the original directory containing the source files, used for resolving relative imports.
//
// Bundling itself runs in-process (see Bundle), so this never fails. deno is
// looked up but optional: with it, npm:, jsr: and http(s): imports are inlined
// locally as before; without it they are left for the server. This used to
// return an error when deno was missing, and the sync then uploaded raw
// sources for the server to bundle, which cannot resolve files it is never
// sent.
func NewBundler(sourceDir string) *Bundler {
	return &Bundler{
		denoPath:  findDeno(),
		sourceDir: sourceDir,
	}
}

// findDeno returns the path of the deno executable, or "" when it is not
// installed.
func findDeno() string {
	if denoPath, err := exec.LookPath("deno"); err == nil {
		return denoPath
	}

	commonPaths := []string{
		"/usr/local/bin/deno",
		"/usr/bin/deno",
		"/opt/homebrew/bin/deno",
		"/home/linuxbrew/.linuxbrew/bin/deno",
	}
	if home, err := os.UserHomeDir(); err == nil {
		commonPaths = append(commonPaths, home+"/.deno/bin/deno")
	}
	for _, path := range commonPaths {
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// NeedsBundle checks if code contains import statements that require bundling
func (b *Bundler) NeedsBundle(code string) bool {
	// Match various import patterns:
	// - import { foo } from "package"
	// - import foo from "package"
	// - import * as foo from "package"
	// - import "package"
	// - import type { foo } from "package" (TypeScript)
	importRegex := regexp.MustCompile(`(?m)^\s*import\s+(?:type\s+)?(?:[\w\s{},*]+\s+from\s+)?['"]`)
	return importRegex.MatchString(code)
}

// ValidateImports checks for dangerous imports before bundling
func (b *Bundler) ValidateImports(code string) error {
	for _, blocked := range BlockedPackages {
		// Check for npm: specifier
		if strings.Contains(code, fmt.Sprintf(`"npm:%s"`, blocked)) ||
			strings.Contains(code, fmt.Sprintf(`'npm:%s'`, blocked)) {
			return fmt.Errorf("import 'npm:%s' is not allowed for security reasons", blocked)
		}

		// Check for node: specifier
		if strings.Contains(code, fmt.Sprintf(`"%s"`, blocked)) && strings.HasPrefix(blocked, "node:") {
			return fmt.Errorf("import '%s' is not allowed for security reasons", blocked)
		}
	}
	return nil
}

// knownDenoBuiltins contains modules that Deno provides natively
var knownDenoBuiltins = map[string]bool{
	"Deno": true,
}

// transformBareImports converts bare npm imports to npm: specifiers
// and _shared/ imports to relative paths for esbuild compatibility.
// e.g., import JSZip from "jszip" -> import JSZip from "npm:jszip"
// e.g., import x from "_shared/utils" -> import x from "./_shared/utils"
func transformBareImports(code string) string {
	// Match import statements with bare specifiers (not starting with . / http npm: jsr: node:)
	// Captures: full match, quote char, module name
	importRegex := regexp.MustCompile(`(import\s+(?:type\s+)?(?:[\w\s{},*]+\s+from\s+)?['"])([^'"./][^'"]*?)(['"])`)

	return importRegex.ReplaceAllStringFunc(code, func(match string) string {
		submatch := importRegex.FindStringSubmatch(match)
		if len(submatch) != 4 {
			return match
		}

		prefix := submatch[1]
		moduleName := submatch[2]
		suffix := submatch[3]

		// Skip if already has a protocol prefix
		if strings.HasPrefix(moduleName, "npm:") ||
			strings.HasPrefix(moduleName, "jsr:") ||
			strings.HasPrefix(moduleName, "node:") ||
			strings.HasPrefix(moduleName, "http:") ||
			strings.HasPrefix(moduleName, "https:") {
			return match
		}

		// Skip Deno builtins
		if knownDenoBuiltins[moduleName] {
			return match
		}

		// Transform _shared/ imports to relative paths (esbuild compatibility)
		if strings.HasPrefix(moduleName, "_shared/") {
			return prefix + "./" + moduleName + suffix
		}

		// Transform to npm: specifier
		return prefix + "npm:" + moduleName + suffix
	})
}

// Bundle bundles TypeScript/JavaScript code with dependencies into a single file.
// sharedModules is a map of module paths (e.g., "_shared/cors.ts") to their content.
//
// It runs in-process, so it needs nothing beyond this binary: no deno, no
// network. Imports only the server can resolve (npm:, jsr:, http(s):, node:)
// are left in the output for its runtime.
func (b *Bundler) Bundle(ctx context.Context, code string, sharedModules map[string]string) (*BundleResult, error) {
	result := &BundleResult{
		OriginalCode: code,
	}

	// Extract data files (.geojson, etc.) from shared modules before processing
	// These need to be inlined because deno bundle/esbuild don't have loaders for them
	dataFiles := extractDataFiles(sharedModules)
	if len(dataFiles) > 0 {
		// Inline data file imports in main code (main file is at root, use empty path)
		code = inlineDataFiles(code, "", dataFiles)

		// Also inline in shared modules (code files only)
		for path, content := range sharedModules {
			if !isDataFile(path) {
				sharedModules[path] = inlineDataFiles(content, path, dataFiles)
			}
		}
	}

	// Transform bare npm imports to npm: specifiers
	code = transformBareImports(code)

	// Validate imports for security
	if err := b.ValidateImports(code); err != nil {
		result.Error = err.Error()
		return nil, err
	}

	// Also validate and transform shared modules (skip data files)
	transformedSharedModules := make(map[string]string, len(sharedModules))
	for path, content := range sharedModules {
		if isDataFile(path) {
			// Skip data files - they've been inlined
			continue
		}
		content = transformBareImports(content)
		if err := b.ValidateImports(content); err != nil {
			result.Error = err.Error()
			return nil, err
		}
		transformedSharedModules[path] = content
	}
	sharedModules = transformedSharedModules

	// Always use a temp directory for bundling to ensure we can write transformed files
	// This is necessary because shared modules need bare imports transformed to npm: specifiers
	tmpDir, err := os.MkdirTemp("", "fluxbase-bundle-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	workDir := tmpDir

	// Write main file to working directory
	mainPath := filepath.Join(workDir, ".fluxbase-bundle-entry.ts")
	if err := os.WriteFile(mainPath, []byte(code), 0o600); err != nil { //nolint:gosec // temp file for bundling
		return nil, fmt.Errorf("failed to write main file: %w", err)
	}

	// Write all shared modules with transformed imports
	if len(sharedModules) > 0 {
		for modulePath, content := range sharedModules {
			// Ensure path starts with _shared/
			if !strings.HasPrefix(modulePath, "_shared/") {
				modulePath = "_shared/" + modulePath
			}
			fullPath := filepath.Join(workDir, modulePath)

			// Create parent directory if needed
			dir := filepath.Dir(fullPath)
			if err := os.MkdirAll(dir, 0o750); err != nil { //nolint:gosec // temp directory for bundling
				return nil, fmt.Errorf("failed to create directory for %s: %w", modulePath, err)
			}

			if err := os.WriteFile(fullPath, []byte(content), 0o600); err != nil { //nolint:gosec // temp file for bundling
				return nil, fmt.Errorf("failed to write shared module %s: %w", modulePath, err)
			}
		}
	}

	// Bundle in-process with esbuild. Nothing is installed or downloaded, so
	// this works on any machine. `deno bundle` used to run here as a child
	// process, which put a 110 MB runtime requirement on every client.
	bundled, bundleErr := bundleWithESBuild(workDir, mainPath)
	if bundleErr != nil {
		result.Error = bundleErr.Error()
		return nil, fmt.Errorf("bundle failed: %s", result.Error)
	}

	result.BundledCode = bundled
	result.IsBundled = true

	// npm:, jsr: and http(s): imports are still in place. With deno
	// installed they are inlined here, as they always were, so the bundle is
	// self-contained and the server needs no registry access (the documented
	// route for air-gapped servers). Without deno they are left to the server.
	if NeedsServerBundle(bundled) && b.denoPath != "" {
		finished, finishErr := finishWithDeno(ctx, b.denoPath, workDir, bundled)
		if finishErr != nil {
			result.Error = finishErr.Error()
			return nil, fmt.Errorf("bundle failed: %s", result.Error)
		}
		result.BundledCode = finished
	} else {
		result.NeedsServerBundle = NeedsServerBundle(bundled)
	}

	// Validate bundled size (50MB limit - allows for embedded GeoJSON data)
	if len(result.BundledCode) > 50*1024*1024 {
		result.Error = fmt.Sprintf("bundled code exceeds 50MB limit (got %d bytes)", len(result.BundledCode))
		return nil, fmt.Errorf("%s", result.Error)
	}

	return result, nil
}

// bundleWithESBuild bundles entryPoint (inside workDir) into one ES module
// and returns its contents.
//
// The options describe the input the server's Deno runtime expects: ES module
// syntax at the latest target, and npm:, jsr:, http(s): and node: imports left
// in place for the runtime to resolve. Everything else (relative imports and
// the _shared/ modules written next to the entry) is inlined.
func bundleWithESBuild(workDir, entryPoint string) (string, error) {
	result := api.Build(api.BuildOptions{
		EntryPoints:   []string{entryPoint},
		Bundle:        true,
		Write:         false,
		Format:        api.FormatESModule,
		Platform:      api.PlatformNeutral,
		Target:        api.ESNext,
		Charset:       api.CharsetUTF8,
		AbsWorkingDir: workDir,
		Plugins:       []api.Plugin{denoExternalPlugin()},
	})

	if len(result.Errors) > 0 {
		return "", errors.New(formatBuildErrors(workDir, result.Errors))
	}
	if len(result.OutputFiles) == 0 {
		return "", errors.New("bundler produced no output")
	}

	return string(result.OutputFiles[0].Contents), nil
}

// finishWithDeno runs `deno bundle` on code whose only remaining imports are
// packages deno can download (npm:, jsr:, http(s):). It is the only thing deno
// is still used for: it needs network access, so the timeout is generous.
func finishWithDeno(ctx context.Context, denoPath, workDir, code string) (string, error) {
	entry := filepath.Join(workDir, ".fluxbase-bundle-remote.ts")
	if err := os.WriteFile(entry, []byte(code), 0o600); err != nil { //nolint:gosec // temp file for bundling
		return "", fmt.Errorf("failed to write entry for remote imports: %w", err)
	}

	bundleCtx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()

	cmd := exec.CommandContext(bundleCtx, denoPath, "bundle", "--quiet", entry) //nolint:gosec // denoPath comes from exec.LookPath or a known location
	cmd.Dir = workDir
	cmd.Env = filterEnvVars(os.Environ(), "DENO_DIR", "HOME")
	denoDir := os.Getenv("DENO_DIR")
	if denoDir == "" {
		denoDir = "/tmp/deno"
	}
	home := os.Getenv("HOME")
	if home == "" {
		home = "/tmp"
	}
	cmd.Env = append(cmd.Env, "DENO_DIR="+denoDir, "HOME="+home)

	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	if bundleCtx.Err() == context.DeadlineExceeded {
		return "", errors.New("bundling timeout after 300s - package may be too large or network issue")
	}
	if runErr != nil {
		errMsg := stderr.String()
		if errMsg == "" {
			errMsg = runErr.Error()
		}
		// The temporary directory's path means nothing to the user.
		return "", errors.New(strings.ReplaceAll(errMsg, workDir+string(filepath.Separator), ""))
	}

	return stdout.String(), nil
}

// filterEnvVars returns a copy of env with the specified variable names removed
func filterEnvVars(env []string, names ...string) []string {
	result := make([]string, 0, len(env))
	for _, e := range env {
		skip := false
		for _, name := range names {
			if strings.HasPrefix(e, name+"=") {
				skip = true
				break
			}
		}
		if !skip {
			result = append(result, e)
		}
	}
	return result
}

// formatBuildErrors renders esbuild's errors one per line, without the
// temporary directory's path.
func formatBuildErrors(workDir string, msgs []api.Message) string {
	lines := make([]string, 0, len(msgs))
	for _, msg := range msgs {
		if msg.Location == nil {
			lines = append(lines, msg.Text)
			continue
		}
		file := msg.Location.File
		if rel, err := filepath.Rel(workDir, file); err == nil && !strings.HasPrefix(rel, "..") {
			file = rel
		}
		lines = append(lines, fmt.Sprintf("%s:%d:%d: %s", file, msg.Location.Line, msg.Location.Column, msg.Text))
	}
	return strings.Join(lines, "\n")
}

// serverOnlyImport matches a static import or re-export of a module only the
// server can provide: npm:, jsr: and http(s): packages.
var serverOnlyImport = regexp.MustCompile("(?m)^\\s*(?:import|export)\\s+(?:type\\s+)?(?:[\\w\\s{},*$]*?\\s+from\\s+)?[\"`](?:npm:|jsr:|https?://)")

// NeedsServerBundle reports whether bundled code still imports modules only
// the server can inline: npm:, jsr: and http(s): packages. esbuild leaves
// those in place, where `deno bundle` used to download them on the client.
// Such code is sent with is_bundled=false, so the server finishes it with its
// own deno bundler and the stored code ends up as self-contained as before.
func NeedsServerBundle(bundledCode string) bool {
	return serverOnlyImport.MatchString(bundledCode)
}

// denoExternalPlugin leaves the imports that only the server's Deno runtime
// can resolve (npm:, jsr:, http(s): and node:) out of the bundle.
func denoExternalPlugin() api.Plugin {
	return api.Plugin{
		Name: "deno-external",
		Setup: func(build api.PluginBuild) {
			external := func(filter string) {
				build.OnResolve(api.OnResolveOptions{Filter: filter},
					func(args api.OnResolveArgs) (api.OnResolveResult, error) {
						return api.OnResolveResult{Path: args.Path, External: true}, nil
					})
			}
			external(`^npm:`)
			external(`^jsr:`)
			external(`^https?://`)
			external(`^node:`)
		},
	}
}

// isDataFile checks if a file path has a data file extension
func isDataFile(path string) bool {
	for _, ext := range dataFileExtensions {
		if strings.HasSuffix(path, ext) {
			return true
		}
	}
	return false
}

// extractDataFiles collects all data files (.geojson, etc.) from shared modules
func extractDataFiles(sharedModules map[string]string) map[string]string {
	dataFiles := make(map[string]string)
	for path, content := range sharedModules {
		if isDataFile(path) {
			dataFiles[path] = content
		}
	}
	return dataFiles
}

// lookupDataFile finds a data file by path, trying various path normalizations
// sourceFilePath is the path of the file containing the import statement (used to resolve relative paths)
func lookupDataFile(importPath string, sourceFilePath string, dataFiles map[string]string) string {
	// If it's a relative path (starts with . or ..), resolve it relative to the source file
	if strings.HasPrefix(importPath, "./") || strings.HasPrefix(importPath, "../") {
		// Get the directory of the source file
		sourceDir := filepath.Dir(sourceFilePath)
		// Join and clean the path to resolve .. sequences
		resolvedPath := filepath.Clean(filepath.Join(sourceDir, importPath))
		// Convert back to forward slashes
		resolvedPath = filepath.ToSlash(resolvedPath)

		// Try the resolved path
		if content, ok := dataFiles[resolvedPath]; ok {
			return content
		}
		// Also try with _shared/ prefix if not already there
		if !strings.HasPrefix(resolvedPath, "_shared/") {
			if content, ok := dataFiles["_shared/"+resolvedPath]; ok {
				return content
			}
		}
	}

	// Try exact path
	if content, ok := dataFiles[importPath]; ok {
		return content
	}
	// Try with ./ prefix stripped
	cleanPath := strings.TrimPrefix(importPath, "./")
	if content, ok := dataFiles[cleanPath]; ok {
		return content
	}
	// Try with _shared/ prefix added
	if !strings.HasPrefix(cleanPath, "_shared/") {
		if content, ok := dataFiles["_shared/"+cleanPath]; ok {
			return content
		}
	}
	// Try with _shared/ prefix stripped
	if strings.HasPrefix(cleanPath, "_shared/") {
		stripped := strings.TrimPrefix(cleanPath, "_shared/")
		if content, ok := dataFiles[stripped]; ok {
			return content
		}
	}
	return ""
}

// buildDataFilePattern builds a regex pattern to match imports of data file extensions
func buildDataFilePattern() *regexp.Regexp {
	// Build alternation for extensions: (\.geojson)
	var extPatterns []string
	for _, ext := range dataFileExtensions {
		// Escape the dot for regex
		extPatterns = append(extPatterns, regexp.QuoteMeta(ext))
	}
	extAlternation := strings.Join(extPatterns, "|")

	// Match: import varName from './path/file.geojson' or "_shared/data/file.geojson"
	// Captures: (1) variable name, (2) full file path
	pattern := fmt.Sprintf(`import\s+(\w+)\s+from\s+['"]([^'"]+(?:%s))['"]`, extAlternation)
	return regexp.MustCompile(pattern)
}

// inlineDataFiles inlines data file imports (.geojson, etc.) by replacing them with const declarations
// This is needed because deno bundle/esbuild don't have loaders for these file types
// sourceFilePath is the path of the file being processed (used to resolve relative imports)
func inlineDataFiles(code string, sourceFilePath string, dataFiles map[string]string) string {
	if len(dataFiles) == 0 {
		return code
	}

	importRegex := buildDataFilePattern()

	return importRegex.ReplaceAllStringFunc(code, func(match string) string {
		matches := importRegex.FindStringSubmatch(match)
		if len(matches) < 3 {
			return match
		}
		varName := matches[1]
		importPath := matches[2]

		// Look up the data file content
		content := lookupDataFile(importPath, sourceFilePath, dataFiles)
		if content == "" {
			// File not found - leave import as-is, will fail at bundle time with clear error
			return match
		}

		return fmt.Sprintf("const %s = %s", varName, content)
	})
}
