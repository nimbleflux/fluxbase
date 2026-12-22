package runtime

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The stability guarantee behind job timeouts and cancellations: a Deno
// process that never finishes must be killed, not left running while the
// worker waits forever. These tests run real hung Deno processes and assert
// Execute returns near the deadline with the process gone.

// hungCode never produces a result line; the process only ends if the runtime
// kills it.
const hungCode = `export default async function handler(req) {
  while (true) {
    await new Promise((resolve) => setTimeout(resolve, 100));
  }
}`

func hungJobRequest() ExecutionRequest {
	return ExecutionRequest{
		ID:        uuid.New(),
		Name:      "hung-job",
		Namespace: "default",
		TenantID:  "00000000-0000-0000-0000-000000000001",
	}
}

// denoProcsFor returns the deno processes whose command line names the script
// we wrote (the runtime names the temp file after the execution id).
func denoProcsFor(t *testing.T, reqID uuid.UUID) []byte {
	t.Helper()
	if _, err := exec.LookPath("pgrep"); err != nil {
		// Without pgrep this returns nothing, and "the process is gone" below
		// would pass without having looked.
		t.Skipf("pgrep is not installed (%v): cannot look for a leftover deno process", err)
	}
	out, _ := exec.Command("pgrep", "-af", "deno").CombinedOutput() // exit 1 = no match, which is success
	lines := []byte("")
	for _, line := range strings.Split(string(out), "\n") {
		if strings.Contains(line, reqID.String()) {
			lines = append(lines, []byte(line+"\n")...)
		}
	}
	return lines
}

func TestExecute_TimeoutKillsAHungDenoProcess(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skipf("deno is not installed (%v): cannot run a real hung process", err)
	}
	r := NewRuntime(RuntimeTypeJob, "secret", "http://localhost:8080")
	req := hungJobRequest()
	timeout := 3 * time.Second

	start := time.Now()
	result, execErr := r.Execute(context.Background(), hungCode, req, DefaultJobPermissions(), nil, &timeout, nil)
	elapsed := time.Since(start)

	require.Error(t, execErr, "a hung execution must surface an error")
	assert.Contains(t, execErr.Error(), "timeout")
	require.NotNil(t, result)
	assert.False(t, result.Success)
	assert.Contains(t, result.Error, "Execution timeout")

	// Killed near the deadline, not left running: allow Deno's own startup
	// plus the kill grace, but a hung job must never take the full test
	// budget (the previous behavior would hold the worker forever).
	assert.Less(t, elapsed, timeout+5*time.Second, "Execute returned after %v", elapsed)

	// The process is gone: no deno process references this execution's script.
	require.Eventually(t, func() bool {
		return len(denoProcsFor(t, req.ID)) == 0
	}, 3*time.Second, 200*time.Millisecond, "a deno process survived the timeout kill: %s", denoProcsFor(t, req.ID))
}

func TestExecute_CancelKillsAHungDenoProcess(t *testing.T) {
	if _, err := exec.LookPath("deno"); err != nil {
		t.Skipf("deno is not installed (%v): cannot run a real hung process", err)
	}
	r := NewRuntime(RuntimeTypeJob, "secret", "http://localhost:8080")
	req := hungJobRequest()
	signal := NewCancelSignal()
	// Long timeout: only the cancel signal can end this execution.
	longTimeout := 60 * time.Second

	go func() {
		time.Sleep(1500 * time.Millisecond)
		signal.Cancel()
	}()

	start := time.Now()
	result, execErr := r.Execute(context.Background(), hungCode, req, DefaultJobPermissions(), signal, &longTimeout, nil)
	elapsed := time.Since(start)

	require.Error(t, execErr, "a cancelled execution must surface an error")
	assert.Contains(t, execErr.Error(), "cancel")
	require.NotNil(t, result)
	assert.False(t, result.Success)

	assert.Less(t, elapsed, 10*time.Second, "Execute returned after %v — the process was not killed on cancel", elapsed)

	require.Eventually(t, func() bool {
		return len(denoProcsFor(t, req.ID)) == 0
	}, 3*time.Second, 200*time.Millisecond, "a deno process survived the cancellation: %s", denoProcsFor(t, req.ID))
}
