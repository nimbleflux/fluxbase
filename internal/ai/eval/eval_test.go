package eval

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoadCorpus reads every bundled corpus and verifies it parses and says
// which agents each page allows. This also gives the eval package direct
// coverage so the package-threshold CI gate passes (the corpora are otherwise
// only exercised from package ai's eval_test.go).
func TestLoadCorpus(t *testing.T) {
	for _, name := range []string{"permissive_routing.eval.json", "restrictive_routing.eval.json"} {
		t.Run(name, func(t *testing.T) {
			corpus, err := LoadCorpus(filepath.Join("testdata", name))
			require.NoError(t, err)
			require.NotNil(t, corpus)
			assert.NotEmpty(t, corpus.Cases, "corpus should have cases")
			assert.NotEmpty(t, corpus.PageProfiles, "a corpus must say which agents each page allows")

			seen := map[string]bool{}
			for _, c := range corpus.Cases {
				assert.NotEmpty(t, c.ID, "every case needs an id")
				assert.False(t, seen[c.ID], "duplicate case id %q", c.ID)
				seen[c.ID] = true
				assert.NotEmpty(t, c.Message, "case %q needs a message", c.ID)
				assert.NotEmpty(t, c.DeterministicPlan, "case %q needs a deterministic_plan", c.ID)
			}
		})
	}
}

// TestLoadCorpus_MissingFile verifies the error path.
func TestLoadCorpus_MissingFile(t *testing.T) {
	_, err := LoadCorpus("testdata/does_not_exist.json")
	require.Error(t, err)
}

// TestLoadCorpus_InvalidJSON verifies a malformed file is rejected.
func TestLoadCorpus_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bad.json")
	require.NoError(t, os.WriteFile(p, []byte("{not json"), 0o644))
	_, err := LoadCorpus(p)
	require.Error(t, err)
}

// TestCheckRoute covers the include/exclude scoring logic.
func TestCheckRoute(t *testing.T) {
	c := Case{
		ExpectedRouteIncludes: []string{"web"},
		ExpectedRouteExcludes: []string{"sql"},
	}

	// Includes satisfied, excludes absent → pass.
	ok, reason := CheckRoute(c, []string{"web", "action"})
	assert.True(t, ok)
	assert.Equal(t, "ok", reason)

	// Missing an include → fail.
	ok, reason = CheckRoute(c, []string{"action"})
	assert.False(t, ok)
	assert.Contains(t, reason, "include")

	// Present an exclude → fail.
	ok, reason = CheckRoute(c, []string{"web", "sql"})
	assert.False(t, ok)
	assert.Contains(t, reason, "exclude")

	// Empty expectations → any route passes.
	empty := Case{}
	ok, _ = CheckRoute(empty, []string{"anything"})
	assert.True(t, ok)
}

// TestCheckDropped covers scoring the agents a page profile removed from a
// route. They are a set: the order the model named them in does not matter.
func TestCheckDropped(t *testing.T) {
	c := Case{ExpectedDropped: []string{"web", "chat"}}

	ok, reason := CheckDropped(c, []string{"chat", "web"})
	assert.True(t, ok)
	assert.Equal(t, "ok", reason)

	ok, reason = CheckDropped(c, []string{"web"})
	assert.False(t, ok)
	assert.Contains(t, reason, "chat")

	ok, reason = CheckDropped(c, []string{"web", "chat", "kb"})
	assert.False(t, ok)
	assert.Contains(t, reason, "kb")

	ok, _ = CheckDropped(Case{}, nil)
	assert.True(t, ok, "no expectation is satisfied by nothing dropped")
}

// TestScore covers marking a case in each mode. Deterministic mode scores the
// planned route and the removed agents against fixed expectations. Live mode
// scores the route a real model chose against the case's live expectations,
// and counts any removed agent as a miss: the model was told which agents
// the page leaves out.
func TestScore(t *testing.T) {
	none := []string{}
	c := Case{
		ExpectedRouteIncludes: []string{"sql"},
		ExpectedRouteExcludes: []string{"web"},
		ExpectedDropped:       []string{"web"},
		LiveRouteIncludes:     &none,
	}

	r := Score(c, []string{"sql"}, []string{"web"}, false)
	assert.True(t, r.Passed, "deterministic: route and dropped both match")

	r = Score(c, []string{"sql"}, nil, false)
	assert.False(t, r.Passed, "deterministic: the page was expected to drop web")
	assert.Contains(t, r.Reason, "drop")

	r = Score(c, []string{"kb"}, nil, true)
	assert.True(t, r.Passed, "live: any allowed agent is fine when the case sets no inclusion")

	r = Score(c, []string{"sql"}, []string{"web"}, true)
	assert.False(t, r.Passed, "live: naming a forbidden agent is a miss")
	assert.Contains(t, r.Reason, "web")

	// A case without live expectations is scored the same way in both modes.
	plain := Case{ExpectedRouteIncludes: []string{"sql"}}
	assert.True(t, Score(plain, []string{"sql"}, nil, true).Passed)
	assert.True(t, Score(plain, []string{"sql"}, nil, false).Passed)
}

// TestSummaryReport verifies the report rendering marks passes/fails and
// shows what the page profile removed.
func TestSummaryReport(t *testing.T) {
	results := []Result{
		{Case: Case{ID: "a", Category: "x"}, Passed: true, Route: []string{"web"}},
		{
			Case: Case{ID: "b", Category: "y"}, Passed: false, Reason: "expected route to include \"web\"",
			Route: []string{"action"}, Dropped: []string{"web"},
		},
	}
	report := SummaryReport(results)
	assert.Contains(t, report, "1/2 passed")
	assert.Contains(t, report, "✓ a")
	assert.Contains(t, report, "✗ b")
	assert.Contains(t, report, `expected route to include "web"`)
	assert.Contains(t, report, "dropped=[web]")
}

// TestCountPassed verifies the pass counter.
func TestCountPassed(t *testing.T) {
	results := []Result{
		{Passed: true},
		{Passed: false},
		{Passed: true},
	}
	assert.Equal(t, 2, CountPassed(results))
	assert.Equal(t, 0, CountPassed(nil))
}
