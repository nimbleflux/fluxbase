// Package eval provides the AI chatbot evaluation harness.
//
// It runs a corpus of routing cases against the supervisor and scores whether
// the supervisor routes to the expected specialist(s). This is the measurement
// layer that turns "the AI doesn't do what I want" from a guessing game into a
// regression-tested decision: every change to the supervisor prompt or routing
// config runs against this corpus.
//
// The pure corpus/CheckRoute types live here (reusable, no ai-package coupling).
// The actual supervisor execution lives in eval_test.go (package ai) so it can
// use the unexported test helpers (newFakeProvider etc.) without bloating the
// ai package's exported API.
package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Case is one routing eval case.
type Case struct {
	ID                    string   `json:"id"`
	Message               string   `json:"message"`
	PageContext           string   `json:"page_context"`
	ExpectedRouteIncludes []string `json:"expected_route_includes"`
	ExpectedRouteExcludes []string `json:"expected_route_excludes"`
	// ExpectedDropped lists the agents the deterministic plan names that the
	// page does not allow. The supervisor removes them from the route and
	// records them on the plan. Empty means nothing was removed.
	ExpectedDropped []string `json:"expected_dropped,omitempty"`
	// LiveRouteIncludes and LiveRouteExcludes replace the route expectations
	// in live mode, where a real model decides the route. Absent means the
	// same expectations as deterministic mode; an empty array means no
	// requirement. Deterministic mode pins where a fully filtered route
	// lands, which is not something to ask of a model.
	LiveRouteIncludes *[]string `json:"live_route_includes,omitempty"`
	LiveRouteExcludes *[]string `json:"live_route_excludes,omitempty"`
	Category          string    `json:"category"`
	Notes             string    `json:"notes"`
	// DeterministicPlan is the supervisor-plan JSON the fake provider returns
	// in deterministic mode. Required for the deterministic test; absent in
	// live mode (the real LLM produces the plan).
	DeterministicPlan string `json:"deterministic_plan,omitempty"`
}

// Corpus is the loaded eval file.
type Corpus struct {
	Comment string `json:"_comment"`
	// PageProfiles is the page-contexts array the cases run against, kept as
	// raw JSON because this package does not depend on the ai package's
	// types. Which agents a page allows decides what a route may contain, so
	// a corpus has to say; a case read without it measures nothing.
	PageProfiles json.RawMessage `json:"page_profiles"`
	Cases        []Case          `json:"cases"`
}

// LoadCorpus reads a JSON eval corpus from disk.
func LoadCorpus(path string) (*Corpus, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read corpus: %w", err)
	}
	var c Corpus
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse corpus: %w", err)
	}
	return &c, nil
}

// Result is the outcome of one case.
type Result struct {
	Case   Case
	Passed bool
	Reason string
	Route  []string
	// Dropped lists the agents the page profile removed from the planned
	// route.
	Dropped []string
}

// CheckRoute scores a produced route against the case's expectations.
// Returns whether it passed and a human-readable reason.
func CheckRoute(c Case, route []string) (bool, string) {
	routeSet := make(map[string]bool, len(route))
	for _, r := range route {
		routeSet[r] = true
	}
	for _, want := range c.ExpectedRouteIncludes {
		if !routeSet[want] {
			return false, fmt.Sprintf("expected route to include %q, got %v", want, route)
		}
	}
	for _, dont := range c.ExpectedRouteExcludes {
		if routeSet[dont] {
			return false, fmt.Sprintf("expected route to exclude %q, got %v", dont, route)
		}
	}
	return true, "ok"
}

// CheckDropped scores the agents the page profile removed from the route
// against the case's expectation. They are a set: the order the plan named
// them in does not matter.
func CheckDropped(c Case, dropped []string) (bool, string) {
	droppedSet := make(map[string]bool, len(dropped))
	for _, d := range dropped {
		droppedSet[d] = true
	}
	for _, want := range c.ExpectedDropped {
		if !droppedSet[want] {
			return false, fmt.Sprintf("expected the page to drop %q, dropped %v", want, dropped)
		}
	}
	if len(droppedSet) != len(c.ExpectedDropped) {
		return false, fmt.Sprintf("expected the page to drop exactly %v, dropped %v", c.ExpectedDropped, dropped)
	}
	return true, "ok"
}

// RouteExpectations returns the route a case expects. Live mode uses the
// case's live expectations when it has any; deterministic mode always uses
// the base ones.
func (c Case) RouteExpectations(live bool) (includes, excludes []string) {
	includes, excludes = c.ExpectedRouteIncludes, c.ExpectedRouteExcludes
	if live {
		if c.LiveRouteIncludes != nil {
			includes = *c.LiveRouteIncludes
		}
		if c.LiveRouteExcludes != nil {
			excludes = *c.LiveRouteExcludes
		}
	}
	return includes, excludes
}

// Score marks one case in the given mode. Deterministic mode scores the
// planned route and the agents the page removed against the case's fixed
// expectations. Live mode scores the route a real model chose against the
// case's live expectations, and counts any removed agent as a miss: the
// model was told which agents the page leaves out.
func Score(c Case, route, dropped []string, live bool) Result {
	r := Result{Case: c, Route: route, Dropped: dropped}

	expected := c
	expected.ExpectedRouteIncludes, expected.ExpectedRouteExcludes = c.RouteExpectations(live)
	if ok, reason := CheckRoute(expected, route); !ok {
		r.Reason = reason
		return r
	}

	if live {
		if len(dropped) > 0 {
			r.Reason = fmt.Sprintf("the model asked for agents the page does not allow: %v", dropped)
			return r
		}
		r.Reason = "ok"
		r.Passed = true
		return r
	}

	ok, reason := CheckDropped(c, dropped)
	r.Reason = reason
	r.Passed = ok
	return r
}

// SummaryReport renders a compact pass/fail summary string.
func SummaryReport(results []Result) string {
	var sb strings.Builder
	passed := 0
	for _, r := range results {
		if r.Passed {
			passed++
		}
	}
	fmt.Fprintf(&sb, "Eval: %d/%d passed\n", passed, len(results))
	for _, r := range results {
		mark := "✓"
		if !r.Passed {
			mark = "✗"
		}
		fmt.Fprintf(&sb, "  %s %s [%s] → route=%v", mark, r.Case.ID, r.Case.Category, r.Route)
		if len(r.Dropped) > 0 {
			fmt.Fprintf(&sb, " dropped=%v", r.Dropped)
		}
		sb.WriteString("\n")
		if !r.Passed {
			fmt.Fprintf(&sb, "      %s\n", r.Reason)
		}
	}
	return sb.String()
}

// CountPassed returns the number of passing results.
func CountPassed(results []Result) int {
	n := 0
	for _, r := range results {
		if r.Passed {
			n++
		}
	}
	return n
}
