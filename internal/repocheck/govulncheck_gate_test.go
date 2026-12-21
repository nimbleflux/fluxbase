package repocheck

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// repoRoot resolves the repository root from this test file's location, so the
// checks work from any working directory.
func repoRoot(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve test file path")
	}
	dir := filepath.Dir(file)
	for i := 0; i < 6; i++ {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Fatal("go.mod not found above the test file")
	return ""
}

func requireBash(t *testing.T) string {
	t.Helper()

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	return bash
}

func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()

	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// runGate runs the gate script against a report and waiver file and returns its
// exit code and combined output.
func runGate(t *testing.T, report, waivers string) (int, string) {
	t.Helper()

	root := repoRoot(t)
	cmd := exec.Command(requireBash(t), filepath.Join(root, "scripts", "govulncheck-gate.sh"), report, waivers)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("run gate: %v", err)
	}
	return exitErr.ExitCode(), string(out)
}

// The real govulncheck text output for five reachable Go standard library
// vulnerabilities, as produced by govulncheck v1.8.0 on go1.26.11.
const fiveVulnReport = `Scanning your code and P packages across M dependent modules for known vulnerabilities...

Vulnerability #1: GO-2026-7052
    Excessive CPU usage in ReverseProxy when forwarding many trailers in net/http
    More info: https://pkg.go.dev/vuln/GO-2026-7052
    Module: std
    Found in: net/http@go1.26.11
    Fixed in: net/http@go1.26.12
    Example traces found:
      #1: net/http/httputil.ReverseProxy.ServeHTTP

Vulnerability #2: GO-2026-7051
    More info: https://pkg.go.dev/vuln/GO-2026-7051
    Found in: net/http@go1.26.11

Vulnerability #3: GO-2026-7049
    Found in: net/http@go1.26.11

Vulnerability #4: GO-2026-7039
    Found in: mime/multipart@go1.26.11

Vulnerability #5: GO-2026-7037
    Found in: net/http@go1.26.11

Your code is affected by 5 vulnerabilities from the Go standard library.
This scan also found 2 vulnerabilities in packages you import and 0 vulnerabilities
in modules you require, but your code doesn't seem to call these vulnerabilities.
`

func TestGovulncheckGate_WaiverFileWithComments_BlocksUnwaivedFindings(t *testing.T) {
	dir := t.TempDir()
	report := writeFile(t, dir, "govulncheck.out", fiveVulnReport)

	// The waiver file's own header comments, including a bare "#" line. A
	// substring filter (`grep -vFf`) treats that line as "exclude anything
	// containing '#'", which silently waived every "Vulnerability #N" line.
	waivers := writeFile(t, dir, "waivers", `# Vulnerabilities accepted as known risks.
#
# GO-2026-6909 — upstream fix unavailable.
GO-2026-6909
`)

	code, out := runGate(t, report, waivers)
	if code != 1 {
		t.Fatalf("expected exit 1 for unwaived findings, got %d\noutput:\n%s", code, out)
	}
	for _, id := range []string{"GO-2026-7037", "GO-2026-7039", "GO-2026-7049", "GO-2026-7051", "GO-2026-7052"} {
		if !strings.Contains(out, id) {
			t.Errorf("output does not name unwaived finding %s:\n%s", id, out)
		}
	}
	if strings.Contains(out, "GO-2026-6909") {
		t.Errorf("output names a waived finding:\n%s", out)
	}
}

func TestGovulncheckGate_ExactIDWaiver_RemovesOnlyThatFinding(t *testing.T) {
	dir := t.TempDir()
	report := writeFile(t, dir, "govulncheck.out", fiveVulnReport)
	waivers := writeFile(t, dir, "waivers", "# accepted risk\nGO-2026-7052\n")

	code, out := runGate(t, report, waivers)
	if code != 1 {
		t.Fatalf("expected exit 1 while four findings remain unwaived, got %d\noutput:\n%s", code, out)
	}
	if strings.Contains(out, "GO-2026-7052") {
		t.Errorf("waived finding GO-2026-7052 still reported:\n%s", out)
	}
	for _, id := range []string{"GO-2026-7037", "GO-2026-7039", "GO-2026-7049", "GO-2026-7051"} {
		if !strings.Contains(out, id) {
			t.Errorf("unwaived finding %s not reported:\n%s", id, out)
		}
	}
}

func TestGovulncheckGate_WaiverIsNotAPrefixOrSubstringMatch(t *testing.T) {
	dir := t.TempDir()
	report := writeFile(t, dir, "govulncheck.out", fiveVulnReport)

	// A truncated ID and a descriptive line must not waive anything.
	waivers := writeFile(t, dir, "waivers", "GO-2026-705\nGO-2026-7052 is fine, see ticket OPS-1\n")

	code, out := runGate(t, report, waivers)
	if code != 1 {
		t.Fatalf("expected exit 1: partial IDs must not waive findings, got %d\noutput:\n%s", code, out)
	}
	if !strings.Contains(out, "GO-2026-7052") {
		t.Errorf("GO-2026-7052 should remain unwaived:\n%s", out)
	}
}

func TestGovulncheckGate_AllFindingsWaived_Passes(t *testing.T) {
	dir := t.TempDir()
	report := writeFile(t, dir, "govulncheck.out", fiveVulnReport)
	waivers := writeFile(t, dir, "waivers", strings.Join([]string{
		"GO-2026-7037", "GO-2026-7039", "GO-2026-7049", "GO-2026-7051", "GO-2026-7052",
	}, "\n")+"\n")

	code, out := runGate(t, report, waivers)
	if code != 0 {
		t.Fatalf("expected exit 0 when every finding is waived, got %d\noutput:\n%s", code, out)
	}
}

func TestGovulncheckGate_CleanReport_Passes(t *testing.T) {
	dir := t.TempDir()
	report := writeFile(t, dir, "govulncheck.out", `Scanning your code and P packages across M dependent modules for known vulnerabilities...

No vulnerabilities found.
`)
	waivers := writeFile(t, dir, "waivers", "#\nGO-2026-6909\n")

	code, out := runGate(t, report, waivers)
	if code != 0 {
		t.Fatalf("expected exit 0 for a clean report, got %d\noutput:\n%s", code, out)
	}
}

func TestGovulncheckGate_InformationalOnlyReport_Passes(t *testing.T) {
	dir := t.TempDir()
	// govulncheck prints "Vulnerability #N" only for called symbols. Findings in
	// imported-but-uncalled packages are summarized without that header and must
	// not gate.
	report := writeFile(t, dir, "govulncheck.out", `Your code is affected by 0 vulnerabilities from the Go standard library.
This scan also found 2 vulnerabilities in packages you import and 1 vulnerability
in modules you require, but your code doesn't seem to call these vulnerabilities.
`)
	waivers := writeFile(t, dir, "waivers", "")

	if code, out := runGate(t, report, waivers); code != 0 {
		t.Fatalf("expected exit 0 for a report without reachable findings, got %d\n%s", code, out)
	}
}

func TestGovulncheckGate_MissingReport_IsUsageError(t *testing.T) {
	if code, _ := runGate(t, filepath.Join(t.TempDir(), "missing.out"), filepath.Join(t.TempDir(), "waivers")); code != 2 {
		t.Fatalf("expected exit 2 for a missing report, got %d", code)
	}
}

// The workflow must delegate the decision to the gate script: matching waivers by
// substring with `grep -vFf` made the gate a no-op from 2026-09-25 to 2026-12.
func TestSecurityWorkflow_GateUsesExactIDScriptAndHonorsToolFailure(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot(t), ".github", "workflows", "security.yml"))
	if err != nil {
		t.Fatalf("read security.yml: %v", err)
	}
	wf := string(raw)

	if !strings.Contains(wf, "govulncheck-gate.sh govulncheck.out") {
		t.Error("security.yml must run scripts/govulncheck-gate.sh on the text report")
	}
	if regexp.MustCompile(`grep\s+-\S*v\S*f\s+\S*\.govulncheck-waivers`).MatchString(wf) {
		t.Error("security.yml filters findings by substring against .govulncheck-waivers; " +
			"that waived every 'Vulnerability #N' line and made the gate a no-op")
	}
	if strings.Contains(wf, "govulncheck ./... > govulncheck.out 2>&1 || true") {
		t.Error("security.yml discards govulncheck's exit status; a crashed scanner must fail the job")
	}
}
