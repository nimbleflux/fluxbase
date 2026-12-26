package functions

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// bundlerEnvBlocklist lists environment variable names stripped from the deno
// bundle child process environment. DENO_DIR/HOME and the registry variables
// are re-set explicitly after filtering; FLUXBASE_SERVICE_ROLE_KEY is a
// bypass-privilege service credential exported into the process environment
// that must never leak into child processes (SEC-10).
var bundlerEnvBlocklist = []string{
	"DENO_DIR",
	"HOME",
	"NPM_CONFIG_REGISTRY",
	"DENO_JSR_URL",
	"FLUXBASE_SERVICE_ROLE_KEY",
}

// validateModulePath validates a module path to prevent path traversal attacks.
// It ensures the path doesn't contain dangerous sequences like ".." or absolute paths.
func validateModulePath(modulePath string) error {
	// Check for path traversal sequences
	if strings.Contains(modulePath, "..") {
		return fmt.Errorf("path traversal detected in module path: %s", modulePath)
	}

	// Check for absolute paths
	if filepath.IsAbs(modulePath) {
		return fmt.Errorf("absolute paths not allowed in module path: %s", modulePath)
	}

	// Check for null bytes
	if strings.ContainsRune(modulePath, '\x00') {
		return fmt.Errorf("null byte detected in module path: %s", modulePath)
	}

	return nil
}

// sanitizeAndValidatePath cleans a path and verifies it stays within the allowed base directory.
// Returns the full validated path or an error if the path would escape the base directory.
func sanitizeAndValidatePath(baseDir, relativePath string) (string, error) {
	// First validate the raw input
	if err := validateModulePath(relativePath); err != nil {
		return "", err
	}

	// Clean and join the paths
	cleanedPath := filepath.Clean(relativePath)
	fullPath := filepath.Join(baseDir, cleanedPath)

	// Verify the result stays within baseDir
	// Use filepath.Rel to check containment
	rel, err := filepath.Rel(baseDir, fullPath)
	if err != nil {
		return "", fmt.Errorf("failed to compute relative path: %w", err)
	}

	// If the relative path starts with "..", the target is outside baseDir
	if strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path escapes base directory: %s", relativePath)
	}

	return fullPath, nil
}

// denoBundleMu serializes `deno bundle` runs.
//
// Concurrent runs share one DENO_DIR, and when a bundle first needs deno's
// npm-backed esbuild every process tries to install the same binary there:
// "failed to copy esbuild binary … Text file busy (os error 26)". A server
// bundling a directory of functions on a cold cache lost several of them this
// way. Bundling is a deploy-time operation, so a queue costs nothing where the
// race costs a failed sync.
var denoBundleMu sync.Mutex

// Bundler handles bundling edge functions with npm dependencies
type Bundler struct {
	denoPath            string
	globalDenoConfig    string // Path to global deno.json
	globalDenoConfigDev string // Path to global deno.dev.json
	npmRegistry         string // Custom npm registry URL (e.g., https://npm.your-company.com/)
	jsrRegistry         string // Custom JSR registry URL (e.g., https://jsr.your-company.com/)
}

// BundlerOption is a functional option for configuring the Bundler
type BundlerOption func(*Bundler)

// WithNpmRegistry sets a custom npm registry URL for Deno bundling
func WithNpmRegistry(url string) BundlerOption {
	return func(b *Bundler) {
		b.npmRegistry = url
	}
}

// WithJsrRegistry sets a custom JSR registry URL for Deno bundling
func WithJsrRegistry(url string) BundlerOption {
	return func(b *Bundler) {
		b.jsrRegistry = url
	}
}

// NewBundler creates a new bundler instance
func NewBundler(opts ...BundlerOption) (*Bundler, error) {
	// Try to find Deno executable
	denoPath, err := exec.LookPath("deno")
	if err != nil {
		// Try common installation paths (system paths first, then user-installed)
		commonPaths := []string{
			"/usr/local/bin/deno",                 // System-wide installation (preferred)
			"/usr/bin/deno",                       // System package manager
			"/opt/homebrew/bin/deno",              // Homebrew on macOS
			"/home/linuxbrew/.linuxbrew/bin/deno", // Linuxbrew
			"/home/vscode/.deno/bin/deno",         // User install.sh (fallback)
		}

		for _, path := range commonPaths {
			if _, err := os.Stat(path); err == nil {
				denoPath = path
				break
			}
		}

		if denoPath == "" {
			return nil, fmt.Errorf("deno executable not found in PATH or common locations")
		}
	}

	b := &Bundler{
		denoPath:            denoPath,
		globalDenoConfig:    "/functions/deno.json",
		globalDenoConfigDev: "/functions/deno.dev.json",
	}

	// Apply options
	for _, opt := range opts {
		opt(b)
	}

	return b, nil
}

// getGlobalDenoConfig returns the path to the global deno config file
// Prefers deno.dev.json for development, falls back to deno.json
// Returns empty string if no global config exists
func (b *Bundler) getGlobalDenoConfig() string {
	// Check for development config first
	if _, err := os.Stat(b.globalDenoConfigDev); err == nil {
		log.Debug().Str("config", b.globalDenoConfigDev).Msg("Using development deno config")
		return b.globalDenoConfigDev
	}

	// Fall back to production config
	if _, err := os.Stat(b.globalDenoConfig); err == nil {
		log.Debug().Str("config", b.globalDenoConfig).Msg("Using production deno config")
		return b.globalDenoConfig
	}

	// No global config found
	log.Debug().Msg("No global deno config found")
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

// BundleResult contains the result of a bundling operation
type BundleResult struct {
	BundledCode  string
	OriginalCode string
	IsBundled    bool
	Error        string
}

// Bundle bundles TypeScript/JavaScript code with dependencies into a single file
func (b *Bundler) Bundle(ctx context.Context, code string) (*BundleResult, error) {
	result := &BundleResult{
		OriginalCode: code,
	}

	// Check if bundling is needed
	if !b.NeedsBundle(code) {
		// No imports - return code as-is
		result.BundledCode = code
		result.IsBundled = false
		return result, nil
	}

	// Validate imports for security
	if err := b.ValidateImports(code); err != nil {
		result.Error = err.Error()
		return nil, err
	}

	// Create temporary input file
	inputFile, err := os.CreateTemp("", "function-*.ts")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp input file: %w", err)
	}
	inputPath := inputFile.Name()
	defer func() { _ = os.Remove(inputPath) }()

	// Write code to input file
	if _, err := inputFile.WriteString(code); err != nil {
		_ = inputFile.Close()
		return nil, fmt.Errorf("failed to write code to temp file: %w", err)
	}
	_ = inputFile.Close()

	// Set timeout for bundling (30 seconds)
	// One deno at a time (see denoBundleMu). The timeout starts here, after
	// any wait for the lock, so a queued bundle is not timed out before it ran.
	denoBundleMu.Lock()
	defer denoBundleMu.Unlock()

	bundleCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Build deno bundle command (native bundler using esbuild internally)
	// Deno bundle automatically handles external imports (npm:*, https://, jsr:, etc.)
	// Output to stdout for maximum compatibility across Deno versions (1.x and 2.x)
	args := []string{
		"bundle",
		"--quiet",
		inputPath,
	}

	// Run deno bundle command
	cmd := exec.CommandContext(bundleCtx, b.denoPath, args...)

	// Build environment for Deno, ensuring DENO_DIR and HOME are set correctly
	// Filter out existing env vars we'll set explicitly
	cmd.Env = filterEnvVars(os.Environ(), bundlerEnvBlocklist...)
	denoDir := os.Getenv("DENO_DIR")
	if denoDir == "" {
		denoDir = "/tmp/deno"
	}
	home := os.Getenv("HOME")
	if home == "" {
		home = "/tmp"
	}
	cmd.Env = append(cmd.Env, "DENO_DIR="+denoDir, "HOME="+home)

	// Set custom npm registry if configured
	if b.npmRegistry != "" {
		cmd.Env = append(cmd.Env, "NPM_CONFIG_REGISTRY="+b.npmRegistry)
		log.Debug().Str("registry", b.npmRegistry).Msg("Using custom npm registry for bundling")
	}

	// Set custom JSR registry if configured
	if b.jsrRegistry != "" {
		cmd.Env = append(cmd.Env, "DENO_JSR_URL="+b.jsrRegistry)
		log.Debug().Str("registry", b.jsrRegistry).Msg("Using custom JSR registry for bundling")
	}

	// Capture stdout and stderr
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err = cmd.Run()

	// Check for timeout
	if bundleCtx.Err() == context.DeadlineExceeded {
		result.Error = "Bundling timeout after 30s - package may be too large or network issue"
		return nil, fmt.Errorf("bundling timeout: %s", result.Error)
	}

	// Check for bundling errors
	if err != nil {
		errMsg := stderr.String()
		if errMsg == "" {
			errMsg = stdout.String()
		}
		if errMsg == "" {
			errMsg = err.Error()
		}

		// Clean up error message for better user experience
		result.Error = cleanBundleError(errMsg)
		return nil, fmt.Errorf("bundle failed: %s", result.Error)
	}

	// Get bundled output from stdout
	result.BundledCode = stdout.String()
	result.IsBundled = true

	// Validate bundled size (50MB limit - allows for embedded GeoJSON data)
	if len(result.BundledCode) > 50*1024*1024 {
		result.Error = fmt.Sprintf("Bundled code exceeds 50MB limit (got %d bytes)", len(result.BundledCode))
		return nil, fmt.Errorf("%s", result.Error)
	}

	return result, nil
}

// BundleWithFiles bundles code with supporting files and shared modules
// mainCode: The main function code (index.ts)
// supportingFiles: Map of file paths to content (e.g., {"utils.ts": "...", "helpers/db.ts": "..."})
// sharedModules: Map of module paths to content (e.g., {"_shared/cors.ts": "..."})
func (b *Bundler) BundleWithFiles(ctx context.Context, mainCode string, supportingFiles map[string]string, sharedModules map[string]string) (*BundleResult, error) {
	result := &BundleResult{
		OriginalCode: mainCode,
	}

	// Validate imports for security
	if err := b.ValidateImports(mainCode); err != nil {
		result.Error = err.Error()
		return nil, err
	}

	// Also validate supporting files
	for _, content := range supportingFiles {
		if err := b.ValidateImports(content); err != nil {
			result.Error = err.Error()
			return nil, err
		}
	}

	// Inline data files (.geojson, etc.) before bundling
	// This is needed because deno bundle/esbuild don't have loaders for these file types
	dataFiles := extractDataFiles(supportingFiles, sharedModules)
	if len(dataFiles) > 0 {
		log.Debug().Int("count", len(dataFiles)).Msg("Inlining data files")
		mainCode = inlineDataFiles(mainCode, dataFiles)

		// Also inline in supporting code files
		for path, content := range supportingFiles {
			if strings.HasSuffix(path, ".ts") || strings.HasSuffix(path, ".js") ||
				strings.HasSuffix(path, ".mts") || strings.HasSuffix(path, ".mjs") {
				supportingFiles[path] = inlineDataFiles(content, dataFiles)
			}
		}

		// Also inline in shared modules
		for path, content := range sharedModules {
			if strings.HasSuffix(path, ".ts") || strings.HasSuffix(path, ".js") ||
				strings.HasSuffix(path, ".mts") || strings.HasSuffix(path, ".mjs") {
				sharedModules[path] = inlineDataFiles(content, dataFiles)
			}
		}
	}

	// Count actual code files (exclude deno.json and data files from count)
	codeFileCount := 0
	hasDenoJSON := false
	for filePath := range supportingFiles {
		if filePath == "deno.json" || filePath == "deno.jsonc" {
			hasDenoJSON = true
		} else if !isDataFile(filePath) {
			codeFileCount++
		}
	}

	// Optimization: For simple cases with only shared modules and no deno.json,
	// we can inline shared modules directly into the code instead of using deno bundle.
	// This creates a single-file bundle manually and is faster.
	// However, if there's a deno.json, we need to use deno bundle to preserve import maps.
	if len(sharedModules) > 0 && codeFileCount == 0 && !hasDenoJSON {
		// Simple case: only shared modules, no other files, no deno.json
		// We can inline them directly
		inlinedCode := inlineSharedModules(mainCode, sharedModules)

		// Try to bundle the inlined code (will handle npm: imports if any)
		if b.NeedsBundle(inlinedCode) {
			// Has npm imports, need to bundle
			bundleResult, err := b.Bundle(ctx, inlinedCode)
			if err != nil {
				// Bundling failed, but we can still use the inlined code
				result.BundledCode = inlinedCode
				result.IsBundled = true // We manually inlined it
				result.Error = ""       // Clear error, inlining worked
				return result, nil
			}
			return bundleResult, nil
		}

		// No npm imports, inlined code is ready to use
		result.BundledCode = inlinedCode
		result.IsBundled = true
		return result, nil
	}

	// Extract deno.json content before we start (we'll need it for inlining)
	var functionDenoJSON string
	for filePath, content := range supportingFiles {
		if filePath == "deno.json" || filePath == "deno.jsonc" {
			functionDenoJSON = content
			break
		}
	}

	// If function has deno.json with local path imports (like @fluxbase/sdk mapped to a file),
	// we have a choice: inline them manually (faster) or use deno bundle (simpler).
	// We inline when possible for better performance.
	if functionDenoJSON != "" {
		// Check if deno.json has npm: or URL imports that require deno bundle
		hasNpmOrUrlImports := strings.Contains(functionDenoJSON, "npm:") ||
			strings.Contains(functionDenoJSON, "https://") ||
			strings.Contains(functionDenoJSON, "http://")

		if hasNpmOrUrlImports {
			// Has npm/URL imports - must use deno bundle with config, can't inline these
			log.Debug().Msg("deno.json has npm/URL imports, will use deno bundle with config")
		} else {
			// Try to inline deno.json imports and shared modules together
			inlinedCode, err := inlineAllImports(mainCode, sharedModules, functionDenoJSON)
			if err != nil {
				// If inlining fails, fall back to original approach
				log.Warn().Err(err).Msg("Failed to inline imports, falling back to deno bundle")
			} else {
				// Successfully inlined, use the inlined code
				log.Info().Str("function", "unknown").Msg("Successfully inlined all imports, skipping deno bundle for better performance")
				mainCode = inlinedCode
				// Remove deno.json from supporting files since imports are resolved
				delete(supportingFiles, "deno.json")
				delete(supportingFiles, "deno.jsonc")

				// Return the inlined code directly without bundling
				// (manual inlining is faster than deno bundle for these cases)
				result.BundledCode = mainCode
				result.IsBundled = true
				return result, nil
			}
		}
	}

	// Create temporary directory for function files
	tmpDir, err := os.MkdirTemp("", "function-bundle-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	// Write main file (index.ts) with possibly inlined code
	mainPath := fmt.Sprintf("%s/index.ts", tmpDir)
	if err := os.WriteFile(mainPath, []byte(mainCode), 0o644); err != nil {
		return nil, fmt.Errorf("failed to write main file: %w", err)
	}

	// Write supporting files (excluding deno.json if it was used for inlining)
	for filePath, content := range supportingFiles {
		fullPath := fmt.Sprintf("%s/%s", tmpDir, filePath)

		// Create parent directory if needed
		dir := fullPath[:strings.LastIndex(fullPath, "/")]
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create directory for %s: %w", filePath, err)
		}

		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			return nil, fmt.Errorf("failed to write file %s: %w", filePath, err)
		}
	}

	// Write shared modules under _shared/ (if not already inlined)
	switch {
	case len(sharedModules) > 0:
		sharedDir := filepath.Join(tmpDir, "_shared")
		if err := os.MkdirAll(sharedDir, 0o755); err != nil {
			return nil, fmt.Errorf("failed to create _shared directory: %w", err)
		}

		for modulePath, content := range sharedModules {
			// Remove "_shared/" prefix if present
			cleanPath := strings.TrimPrefix(modulePath, "_shared/")

			// SECURITY: Validate module path to prevent path traversal attacks
			fullPath, err := sanitizeAndValidatePath(sharedDir, cleanPath)
			if err != nil {
				return nil, fmt.Errorf("invalid shared module path %s: %w", modulePath, err)
			}

			// Create parent directory if needed (for nested modules like _shared/utils/db.ts)
			dir := filepath.Dir(fullPath)
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("failed to create directory for %s: %w", modulePath, err)
			}

			if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
				return nil, fmt.Errorf("failed to write shared module %s: %w", modulePath, err)
			}
		}

		// Create merged deno.json with import maps
		mergedConfig, err := b.mergeDenoConfig(functionDenoJSON, len(sharedModules) > 0)
		if err != nil {
			return nil, fmt.Errorf("failed to merge deno.json: %w", err)
		}

		denoConfigPath := fmt.Sprintf("%s/deno.json", tmpDir)
		if err := os.WriteFile(denoConfigPath, []byte(mergedConfig), 0o644); err != nil {
			return nil, fmt.Errorf("failed to write deno.json: %w", err)
		}
	case functionDenoJSON != "":
		// No shared modules, but function has deno.json - write it as-is
		denoConfigPath := fmt.Sprintf("%s/deno.json", tmpDir)
		if err := os.WriteFile(denoConfigPath, []byte(functionDenoJSON), 0o644); err != nil {
			return nil, fmt.Errorf("failed to write deno.json: %w", err)
		}
		log.Debug().Str("path", denoConfigPath).Msg("Wrote function deno.json to temp directory")
	default:
		log.Debug().Msg("No deno.json found for function")
	}

	// Set timeout for bundling (30 seconds)
	// One deno at a time (see denoBundleMu). The timeout starts here, after
	// any wait for the lock, so a queued bundle is not timed out before it ran.
	denoBundleMu.Lock()
	defer denoBundleMu.Unlock()

	bundleCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Build deno bundle command (native bundler using esbuild internally)
	// Deno bundle automatically handles external imports (npm:*, https://, jsr:, etc.)
	// and supports JSON/GeoJSON imports natively
	// Output to stdout for maximum compatibility across Deno versions (1.x and 2.x)
	args := []string{
		"bundle",
		"--quiet",
		mainPath,
	}

	log.Debug().
		Str("command", b.denoPath).
		Strs("args", args).
		Str("dir", tmpDir).
		Msg("Running deno bundle for multi-file bundle")

	// Run deno bundle on the main file (index.ts)
	// Deno will automatically resolve local imports from the directory
	cmd := exec.CommandContext(bundleCtx, b.denoPath, args...)
	cmd.Dir = tmpDir

	// Build environment for Deno, ensuring DENO_DIR and HOME are set correctly
	// Filter out existing env vars we'll set explicitly
	cmd.Env = filterEnvVars(os.Environ(), bundlerEnvBlocklist...)
	denoDir := os.Getenv("DENO_DIR")
	if denoDir == "" {
		denoDir = "/tmp/deno"
	}
	home := os.Getenv("HOME")
	if home == "" {
		home = "/tmp"
	}
	cmd.Env = append(cmd.Env, "DENO_DIR="+denoDir, "HOME="+home)

	// Set custom npm registry if configured
	if b.npmRegistry != "" {
		cmd.Env = append(cmd.Env, "NPM_CONFIG_REGISTRY="+b.npmRegistry)
		log.Debug().Str("registry", b.npmRegistry).Msg("Using custom npm registry for multi-file bundling")
	}

	// Set custom JSR registry if configured
	if b.jsrRegistry != "" {
		cmd.Env = append(cmd.Env, "DENO_JSR_URL="+b.jsrRegistry)
		log.Debug().Str("registry", b.jsrRegistry).Msg("Using custom JSR registry for multi-file bundling")
	}

	// Capture stdout and stderr
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err = cmd.Run()

	// Check for timeout
	if bundleCtx.Err() == context.DeadlineExceeded {
		result.Error = "Bundling timeout after 30s - package may be too large or network issue"
		return nil, fmt.Errorf("bundling timeout: %s", result.Error)
	}

	// Check for bundling errors
	if err != nil {
		errMsg := stderr.String()
		if errMsg == "" {
			errMsg = stdout.String()
		}
		if errMsg == "" {
			errMsg = err.Error()
		}

		// Clean up error message
		result.Error = cleanBundleError(errMsg)
		return nil, fmt.Errorf("bundle failed: %s", result.Error)
	}

	// Get bundled output from stdout
	result.BundledCode = stdout.String()
	result.IsBundled = true

	// Validate bundled size (50MB limit - allows for embedded GeoJSON data)
	if len(result.BundledCode) > 50*1024*1024 {
		result.Error = fmt.Sprintf("Bundled code exceeds 50MB limit (got %d bytes)", len(result.BundledCode))
		return nil, fmt.Errorf("%s", result.Error)
	}

	return result, nil
}

// inlineSharedModules manually inlines shared module imports into the main code
// This optimization avoids using deno bundle for simple cases, improving performance
func inlineSharedModules(mainCode string, sharedModules map[string]string) string {
	// Build a map of module imports to their content
	// Format: import { x, y } from "_shared/cors.ts" -> actual cors.ts content

	var result strings.Builder

	// Don't collect external imports from inlined code - they should remain in main code
	// Only inline the shared modules' code without any import statements

	// Second pass: add all shared modules' code (minus imports)
	for modulePath, content := range sharedModules {
		// Clean the path - remove _shared/ prefix if present
		cleanPath := strings.TrimPrefix(modulePath, "_shared/")

		// Write the module content with a comment header
		fmt.Fprintf(&result, "// Inlined from _shared/%s\n", cleanPath)

		// Remove ALL imports from this shared module
		lines := strings.Split(content, "\n")
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)

			// Skip all import statements
			if strings.HasPrefix(trimmed, "import ") {
				continue
			}

			result.WriteString(line)
			result.WriteString("\n")
		}
		result.WriteString("\n")
	}

	// Now add the main code, but only remove _shared/ imports
	// Keep external imports in the main code
	lines := strings.Split(mainCode, "\n")
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Only skip _shared/ imports
		if strings.HasPrefix(trimmed, "import ") &&
			(strings.Contains(line, "'_shared/") || strings.Contains(line, "\"_shared/")) {
			continue
		}

		result.WriteString(line)
		result.WriteString("\n")
	}

	return result.String()
}

// dataFileExtensions lists file extensions that should be inlined as JSON data
// These are data files that esbuild/deno bundle don't have built-in loaders for
var dataFileExtensions = []string{".geojson"}

// isDataFile checks if a file path has a data file extension
func isDataFile(path string) bool {
	for _, ext := range dataFileExtensions {
		if strings.HasSuffix(path, ext) {
			return true
		}
	}
	return false
}

// extractDataFiles collects all data files (.geojson, etc.) from supporting files and shared modules
func extractDataFiles(supportingFiles, sharedModules map[string]string) map[string]string {
	dataFiles := make(map[string]string)
	for path, content := range supportingFiles {
		if isDataFile(path) {
			dataFiles[path] = content
		}
	}
	for path, content := range sharedModules {
		if isDataFile(path) {
			dataFiles[path] = content
		}
	}
	return dataFiles
}

// lookupDataFile finds a data file by path, trying various path normalizations
func lookupDataFile(filePath string, dataFiles map[string]string) string {
	// Try exact path
	if content, ok := dataFiles[filePath]; ok {
		return content
	}
	// Try with ./ prefix stripped
	cleanPath := strings.TrimPrefix(filePath, "./")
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
func inlineDataFiles(code string, dataFiles map[string]string) string {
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
		filePath := matches[2]

		// Look up the data file content
		content := lookupDataFile(filePath, dataFiles)
		if content == "" {
			// File not found - leave import as-is, will fail at bundle time with clear error
			log.Warn().
				Str("path", filePath).
				Msg("Data file not found for inlining, leaving import as-is")
			return match
		}

		log.Debug().
			Str("path", filePath).
			Str("var", varName).
			Int("size", len(content)).
			Msg("Inlining data file import")

		return fmt.Sprintf("const %s = %s", varName, content)
	})
}

// cleanBundleError cleans up Deno error messages for better user experience
func cleanBundleError(errMsg string) string {
	// Remove file paths from temp files
	errMsg = regexp.MustCompile(`/tmp/function-[a-zA-Z0-9]+\.ts`).ReplaceAllString(errMsg, "function.ts")
	errMsg = regexp.MustCompile(`/tmp/function-bundle-[a-zA-Z0-9]+/`).ReplaceAllString(errMsg, "")

	// Extract the most relevant error message
	lines := strings.Split(errMsg, "\n")
	var relevantLines []string

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		// Include error messages but skip noise
		if strings.Contains(line, "error:") ||
			strings.Contains(line, "Module not found") ||
			strings.Contains(line, "Expected") ||
			strings.Contains(line, "Unexpected") {
			relevantLines = append(relevantLines, line)
		}
	}

	if len(relevantLines) > 0 {
		return strings.Join(relevantLines, "\n")
	}

	// Fallback to full error if we couldn't extract anything
	return errMsg
}

// mergeDenoConfig merges global deno.json, function's deno.json, and _shared/ import map
func (b *Bundler) mergeDenoConfig(functionDenoJSON string, hasSharedModules bool) (string, error) {
	imports := make(map[string]string)

	// First, load global config if it exists
	globalConfigPath := b.getGlobalDenoConfig()
	if globalConfigPath != "" {
		globalConfigData, err := os.ReadFile(globalConfigPath)
		if err == nil {
			var globalConfig map[string]interface{}
			if err := json.Unmarshal(globalConfigData, &globalConfig); err == nil {
				// Extract imports from global config
				if importsField, ok := globalConfig["imports"].(map[string]interface{}); ok {
					for key, value := range importsField {
						if strValue, ok := value.(string); ok {
							imports[key] = strValue
						}
					}
				}
				log.Debug().Int("count", len(imports)).Msg("Loaded imports from global deno config")
			}
		}
	}

	// Add _shared/ mapping if we have shared modules (overrides global if present)
	if hasSharedModules {
		imports["_shared/"] = "./_shared/"
	}

	// Parse and merge function's deno.json if provided (function config takes precedence)
	if functionDenoJSON != "" {
		var config map[string]interface{}
		if err := json.Unmarshal([]byte(functionDenoJSON), &config); err != nil {
			return "", fmt.Errorf("failed to parse function's deno.json: %w", err)
		}

		// Extract imports from function's config
		if importsField, ok := config["imports"].(map[string]interface{}); ok {
			for key, value := range importsField {
				if strValue, ok := value.(string); ok {
					imports[key] = strValue
				}
			}
		}
	}

	// Build merged config
	mergedConfig := map[string]interface{}{
		"imports": imports,
	}

	// Marshal back to JSON
	configJSON, err := json.MarshalIndent(mergedConfig, "", "  ")
	if err != nil {
		return "", fmt.Errorf("failed to marshal merged config: %w", err)
	}

	log.Debug().Int("total_imports", len(imports)).Msg("Merged deno config created")
	return string(configJSON), nil
}

// inlineAllImports inlines both shared modules and deno.json import map imports into the main code
// This optimization provides better performance than deno bundle for functions with local path imports
func inlineAllImports(mainCode string, sharedModules map[string]string, denoJSON string) (string, error) {
	var result strings.Builder
	externalModules := make(map[string]string)

	// Parse deno.json to get import mappings
	if denoJSON != "" {
		var config map[string]interface{}
		if err := json.Unmarshal([]byte(denoJSON), &config); err != nil {
			return "", fmt.Errorf("failed to parse deno.json: %w", err)
		}

		// Extract imports from config
		if importsField, ok := config["imports"].(map[string]interface{}); ok {
			for key, value := range importsField {
				if strValue, ok := value.(string); ok {
					// Skip _shared/ mapping (handled separately)
					if key == "_shared/" {
						continue
					}

					// For absolute paths like /fluxbase-sdk/dist/index.js, read the file
					if strings.HasPrefix(strValue, "/") {
						content, err := os.ReadFile(strValue)
						if err != nil {
							log.Warn().
								Str("import", key).
								Str("path", strValue).
								Err(err).
								Msg("Failed to read external module, skipping inline")
							continue
						}
						externalModules[key] = string(content)
						log.Debug().
							Str("import", key).
							Str("path", strValue).
							Msg("Loaded external module for inlining")
					}
				}
			}
		}
	}

	// First, inline all external modules (like @fluxbase/sdk)
	// Wrap them in IIFEs to avoid scope conflicts and syntax errors
	for moduleName, content := range externalModules {
		fmt.Fprintf(&result, "// Inlined from %s\n", moduleName)

		// Extract export names from the module to create proper variable bindings
		exportNames := extractExportNames(content)

		// Start IIFE wrapper
		result.WriteString("const __external_module = (() => {\n")

		// Remove import/export statements from the external module
		lines := strings.Split(content, "\n")
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)

			// Skip import statements
			if strings.HasPrefix(trimmed, "import ") {
				continue
			}

			// Skip export statements (we'll handle them in the return)
			if strings.HasPrefix(trimmed, "export ") {
				continue
			}

			result.WriteString(line)
			result.WriteString("\n")
		}

		// Return the exports from the IIFE
		if len(exportNames) > 0 {
			result.WriteString("\nreturn { ")
			result.WriteString(strings.Join(exportNames, ", "))
			result.WriteString(" };\n")
		}

		result.WriteString("})();\n")

		// Destructure the exports
		if len(exportNames) > 0 {
			result.WriteString("const { ")
			result.WriteString(strings.Join(exportNames, ", "))
			result.WriteString(" } = __external_module;\n")
		}

		result.WriteString("\n")
	}

	// Second, inline all shared modules
	for modulePath, content := range sharedModules {
		cleanPath := strings.TrimPrefix(modulePath, "_shared/")
		fmt.Fprintf(&result, "// Inlined from _shared/%s\n", cleanPath)

		// Remove ALL import statements from shared modules since all dependencies are being inlined
		lines := strings.Split(content, "\n")
		for _, line := range lines {
			trimmed := strings.TrimSpace(line)

			// Skip all import statements in shared modules
			// Since we're inlining everything, all dependencies should already be available
			if strings.HasPrefix(trimmed, "import ") {
				continue
			}

			result.WriteString(line)
			result.WriteString("\n")
		}
		result.WriteString("\n")
	}

	// Finally, add the main code but skip ALL import statements
	// Since we've already inlined external modules and shared modules,
	// any remaining imports in the main code are for inlined dependencies
	lines := strings.Split(mainCode, "\n")
	inImport := false

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// Check if we're starting an import statement
		if strings.HasPrefix(trimmed, "import ") {
			inImport = true

			// Check if this is a single-line import (contains 'from')
			if strings.Contains(line, " from ") {
				inImport = false
			}
			continue // Skip this line
		}

		// If we're in a multi-line import, skip until we find the end
		if inImport {
			// Check if this is the last line (contains 'from')
			if strings.Contains(line, " from ") {
				inImport = false
			}
			continue // Skip this line
		}

		result.WriteString(line)
		result.WriteString("\n")
	}

	return result.String(), nil
}

// extractExportNames extracts exported names from ES6 export statements
// Handles: export { name1, name2, ... }
func extractExportNames(code string) []string {
	var exportNames []string

	// Regex to match: export { name1, name2, name3 }
	// This handles multi-line exports and various whitespace
	exportRegex := regexp.MustCompile(`export\s*\{\s*([^}]+)\s*\}`)
	matches := exportRegex.FindStringSubmatch(code)

	if len(matches) > 1 {
		// Split by comma and clean up whitespace
		namesStr := matches[1]
		parts := strings.Split(namesStr, ",")

		for _, part := range parts {
			name := strings.TrimSpace(part)
			if name != "" {
				// Handle "name as alias" syntax - we only want the original name
				if strings.Contains(name, " as ") {
					fields := strings.Fields(name)
					if len(fields) >= 3 {
						name = fields[0] // Take the name before "as"
					}
				}
				exportNames = append(exportNames, name)
			}
		}
	}

	return exportNames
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
