package ai

import (
	"strings"
	"testing"
)

// The synthesis contract for actionable proposals: whatever plan a
// specialist put up as a fenced JSON block is what the client parses into
// the card the user accepts. A synthesis that paraphrases it into different
// dates or items hands the user two different plans — the text they read
// above, the trip they get below. These tests pin the prompt lines that
// bind the prose to the block, and the same for the repair pass, whose
// rewrite must not turn the block into a different proposal either.
func TestSynthesizerPrompt_ProposalsBindTheProse(t *testing.T) {
	prompt := BuildSynthesizerPrompt(nil)

	for _, want := range []string{
		"fenced JSON block",
		"repeat the block unchanged",
		"identical to the block",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("synthesizer prompt lacks %q", want)
		}
	}
}

func TestRepairPrompt_KeepsProposalBlocks(t *testing.T) {
	if !strings.Contains(repairSystemPrompt, "fenced JSON block") {
		t.Error("repair prompt does not tell the model to keep fenced JSON blocks")
	}
}
