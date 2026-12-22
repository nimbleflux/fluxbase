package runtime

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests in this file run wrapped user code in a real Deno process, built
// the way the runtime builds it: the same argument and environment builders
// and the same default sandbox. The string tests in wrap_test.go cannot tell a
// bridge that calls the handler from one that only looks like it would, which
// is how two "No handler found"/"is not a function" regressions got out. They
// skip when Deno is not installed.

// runInDeno executes code through the bridge and returns the JSON it reports
// on its __RESULT__ line, the full process output, and whether that line was
// found at all. With withSDKTokens false the execution is given no URL and no
// tokens, as when the server cannot mint them.
func runInDeno(t *testing.T, r *DenoRuntime, req ExecutionRequest, code string, withSDKTokens bool) (map[string]any, string, bool) {
	t.Helper()
	deno, err := exec.LookPath(r.denoPath)
	if err != nil {
		t.Skipf("deno is not installed (%v): cannot execute wrapped code", err)
	}

	execDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(execDir, "deno-cache"), 0o750))
	script := filepath.Join(execDir, "main-test.ts")
	require.NoError(t, os.WriteFile(script, []byte(r.wrapCode(code, req)), 0o600))

	permissions := DefaultPermissions()
	switch r.runtimeType {
	case RuntimeTypeFunction:
		permissions = DefaultFunctionPermissions()
	case RuntimeTypeJob:
		permissions = DefaultJobPermissions()
	}
	publicURL, userToken, serviceToken := r.publicURL, "user-token", "service-token"
	if !withSDKTokens {
		publicURL, userToken, serviceToken = "", "", ""
	}
	env := buildEnv(req, r.runtimeType, execDir, publicURL, userToken, serviceToken, nil, nil)
	names := make([]string, 0, len(env))
	for _, e := range env {
		if i := strings.IndexByte(e, '='); i > 0 {
			names = append(names, e[:i])
		}
	}
	args, _, _ := buildDenoArgs(denoArgsConfig{
		RuntimeType:   r.runtimeType,
		DenoPath:      deno,
		PublicURL:     publicURL,
		MemoryLimitMB: r.memoryLimitMB,
		ExecDir:       execDir,
		EnvVarNames:   names,
	}, permissions, nil, script)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, deno, args...)
	cmd.Env = env
	out, runErr := cmd.CombinedOutput()
	output := string(out)
	if runErr != nil && !strings.Contains(output, "__RESULT__::") {
		return nil, output, false
	}

	const prefix = "__RESULT__::"
	_, line, found := strings.Cut(output, prefix)
	if !found {
		return nil, output, false
	}
	line, _, _ = strings.Cut(line, "\n")
	result := map[string]any{}
	if err := json.Unmarshal([]byte(line), &result); err != nil {
		t.Fatalf("the bridge reported something that is not JSON: %v\n%s", err, line)
	}
	return result, output, true
}

// Every way of exporting an edge function handler. None ends in a semicolon:
// the bridge has to end the user's last statement itself.
var functionHandlerShapes = map[string]string{
	"named default export":                 `export default async function handler(req) { return new Response("ok") }`,
	"named default export multiline":       "export default async function handler(req) {\n  return new Response(\"ok\")\n}",
	"anonymous arrow default":              `export default async (req) => { return new Response("ok") }`,
	"anonymous function default":           `export default function (req) { return new Response("ok") }`,
	"named handler":                        `export function handler(req) { return new Response("ok") }`,
	"main":                                 `export async function main(req) { return new Response("ok") }`,
	"unterminated statement after handler": "export function handler(req) { return new Response(\"ok\") }\nconst unused = (() => 1)",
}

func TestWrapFunctionCode_HandlerShapesRunInDeno(t *testing.T) {
	r := NewRuntime(RuntimeTypeFunction, "secret", "http://localhost:8080")
	for name, code := range functionHandlerShapes {
		t.Run(name, func(t *testing.T) {
			result, output, found := runInDeno(t, r, ExecutionRequest{
				ID: uuid.New(), Name: "shape", Method: "POST", URL: "http://localhost/shape",
			}, code, true)

			require.True(t, found, "the bridge never reported a result:\n%s", output)
			assert.Equal(t, float64(200), result["status"], "handler output:\n%s", result["body"])
			assert.Equal(t, "ok", result["body"])
		})
	}
}

func TestWrapFunctionCode_HandlerErrorIsReportedNotHung(t *testing.T) {
	r := NewRuntime(RuntimeTypeFunction, "secret", "http://localhost:8080")
	code := `export default async function handler(req) { throw new Error("boom") }`

	result, output, found := runInDeno(t, r, ExecutionRequest{
		ID: uuid.New(), Name: "throws", Method: "POST", URL: "http://localhost/throws",
	}, code, true)

	require.True(t, found, "the bridge never reported a result:\n%s", output)
	assert.Equal(t, float64(500), result["status"])
	assert.Contains(t, result["body"], "boom")
}

var jobHandlerShapes = map[string]string{
	"named default export":    `export default async function handler(req) { return { success: true } }`,
	"anonymous arrow default": "export default async (req) => {\n  return { success: true }\n}",
	"named handler":           `export function handler(req) { return { success: true } }`,
}

func TestWrapJobCode_HandlerShapesRunInDeno(t *testing.T) {
	r := NewRuntime(RuntimeTypeJob, "secret", "http://localhost:8080")
	for name, code := range jobHandlerShapes {
		t.Run(name, func(t *testing.T) {
			result, output, found := runInDeno(t, r, ExecutionRequest{
				ID: uuid.New(), Name: "shape", Payload: map[string]any{"n": 1},
			}, code, true)

			require.True(t, found, "the bridge never reported a result:\n%s", output)
			assert.Equal(t, true, result["success"], "job output:\n%s", output)
			assert.Equal(t, map[string]any{"success": true}, result["result"])
		})
	}
}

// Without a public URL or minted tokens the server passes none of them, which
// also removes them from --allow-env. The bridge must still run the handler,
// only without an SDK client.
func TestWrapFunctionCode_RunsWithoutSDKTokens(t *testing.T) {
	r := NewRuntime(RuntimeTypeFunction, "secret", "")
	code := `export default async function handler(req) { return new Response("ok") }`

	result, output, found := runInDeno(t, r, ExecutionRequest{
		ID: uuid.New(), Name: "no-sdk", Method: "POST",
	}, code, false)

	require.True(t, found, "the bridge never reported a result:\n%s", output)
	assert.Equal(t, float64(200), result["status"], "handler output:\n%s", result["body"])
	assert.Equal(t, "ok", result["body"])
}

func TestWrapJobCode_RunsWithoutSDKTokens(t *testing.T) {
	r := NewRuntime(RuntimeTypeJob, "secret", "")
	code := `export default async function handler(req) { return { success: true } }`

	result, output, found := runInDeno(t, r, ExecutionRequest{ID: uuid.New(), Name: "no-sdk"}, code, false)

	require.True(t, found, "the bridge never reported a result:\n%s", output)
	assert.Equal(t, true, result["success"], "job output:\n%s", output)
}

func TestWrapCode_UserCodeSeesTheRequestAndTheUtils(t *testing.T) {
	r := NewRuntime(RuntimeTypeFunction, "secret", "http://localhost:8080")
	code := `export default async function handler(req, fluxbase, service, utils) {
  const ctx = utils.getExecutionContext();
  return Response.json({ method: req.method, readsBody: await req.text(), name: ctx.function_name, hasClient: typeof fluxbase.from === "function" });
}`

	result, output, found := runInDeno(t, r, ExecutionRequest{
		ID: uuid.New(), Name: "echo", Method: "POST", URL: "http://localhost/echo", Body: `{"a":1}`,
	}, code, true)

	require.True(t, found, "the bridge never reported a result:\n%s", output)
	require.Equal(t, float64(200), result["status"], "handler output:\n%s", result["body"])
	var body map[string]any
	require.NoError(t, json.Unmarshal([]byte(result["body"].(string)), &body))
	assert.Equal(t, map[string]any{"method": "POST", "readsBody": `{"a":1}`, "name": "echo", "hasClient": true}, body)
}
