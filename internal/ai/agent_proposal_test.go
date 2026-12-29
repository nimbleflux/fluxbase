package ai

import (
	"strings"
	"testing"
)

// The chip the user accepts must be the proposal a specialist put up, not
// the synthesizer's paraphrase of it. ensureProposalBlock is the
// deterministic half of that guarantee: whatever synthesis did, the reply
// the client parses ends with the specialist's block.

// A trip-create chip as the action agent writes it, and the same plan the
// synthesizer might paraphrase wrongly.
const parisChip = `{"target":"trip","action":"create","day":0,"title":"Paris Summer Weekend","type":"trip","time":null,"start_date":"2027-06-11","end_date":"2027-06-13","plan_items":[{"day":1,"title":"Explore Le Marais","time":"16:00"}]}`

func outputsFor(pairs ...string) []AgentOutput {
	out := make([]AgentOutput, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, AgentOutput{Name: pairs[i], Content: pairs[i+1]})
	}
	return out
}

func TestEnsureProposalBlock_AppendsWhatSynthesisDropped(t *testing.T) {
	action := "I propose a trip.\n\n```json\n" + parisChip + "\n```"
	final := "## Paris weekend: June 25–27, 2027\n\nI'd pick June 25–27 for long summer evenings."

	guaranteed, appended := ensureProposalBlock(final, outputsFor(
		"web", "The Louvre is open 9–18 ([source](https://louvre.fr)).",
		"action", action,
	))

	if !strings.Contains(guaranteed, parisChip) {
		t.Fatal("the reply must carry the specialist's proposal verbatim")
	}
	if !strings.HasSuffix(guaranteed, "```json\n"+parisChip+"\n```") {
		t.Fatalf("the block must land at the end, where the client parses first; got tail %q", guaranteed[len(guaranteed)-80:])
	}
	if appended == "" {
		t.Fatal("the appended suffix must be reported so a streamed client receives it")
	}
	if !strings.Contains(appended, parisChip) {
		t.Fatalf("the suffix is what reaches the streamed client; got %q", appended)
	}
}

func TestEnsureProposalBlock_LeavesARepeatedBlockAlone(t *testing.T) {
	action := "Proposal:\n\n```json\n" + parisChip + "\n```"
	final := "## Paris weekend: June 11–13, 2027\n\nArrive Friday afternoon.\n\n```json\n" + parisChip + "\n```"

	guaranteed, appended := ensureProposalBlock(final, outputsFor("action", action))

	if guaranteed != final {
		t.Fatalf("a reply that already carries the block must be untouched; appended %q", appended)
	}
}

func TestEnsureProposalBlock_ReplacesAMangledBlockInTheClientsReadOrder(t *testing.T) {
	// The client parses fenced blocks last-first. The synthesizer was told to
	// repeat the block but paraphrased the dates instead; appending the real
	// block at the end puts it where the client looks first.
	action := "Proposal:\n\n```json\n" + parisChip + "\n```"
	final := "Weekend of June 25–27.\n\n```json\n{\"target\":\"trip\",\"action\":\"create\",\"title\":\"Paris\",\"start_date\":\"2027-06-25\",\"end_date\":\"2027-06-27\"}\n```"

	guaranteed, _ := ensureProposalBlock(final, outputsFor("action", action))

	if !strings.Contains(guaranteed, parisChip) {
		t.Fatal("the real proposal must be in the reply")
	}
	// The client takes the last fenced block first.
	if !strings.HasSuffix(guaranteed, parisChip+"\n```") {
		t.Fatal("the real block must be the last one the client parses")
	}
}

func TestEnsureProposalBlock_IgnoresToolResultEchoes(t *testing.T) {
	sql := "Here is what I found:\n\n```json\n[{\"id\":\"t1\",\"title\":\"Japan 2025\",\"status\":\"completed\"}]\n```"

	guaranteed, appended := ensureProposalBlock("Here is what I found about your trips.", outputsFor("sql", sql))

	if guaranteed != "Here is what I found about your trips." || appended != "" {
		t.Fatalf("rows echoing tool results are not proposals; appended %q", appended)
	}
}

func TestEnsureProposalBlock_PicksTheActionAgentsBlockFirst(t *testing.T) {
	action := "```json\n" + parisChip + "\n```"
	web := "Events:\n\n```json\n{\"target\":\"navigate\",\"action\":\"create\",\"title\":\"Fête de la Musique\"}\n```"

	guaranteed, _ := ensureProposalBlock("Here is my plan for Paris.", outputsFor("web", web, "action", action))

	if !strings.Contains(guaranteed, parisChip) {
		t.Fatal("the action agent's proposal must be carried")
	}
}

func TestEnsureProposalBlock_CarriesPlanItemArrays(t *testing.T) {
	items := "[{\"day\":1,\"title\":\"Louvre at opening\",\"type\":\"sightseeing\",\"time\":\"09:00\"},{\"day\":2,\"title\":\"Seine cruise\",\"type\":\"activity\",\"time\":\"19:00\"}]"
	web := "Opening hours checked. Proposal:\n\n```json\n" + items + "\n```"

	guaranteed, appended := ensureProposalBlock("A day-by-day plan follows.", outputsFor("web", web))

	if !strings.Contains(guaranteed, items) || appended == "" {
		t.Fatal("a plan-item proposal without a target is still a proposal")
	}
}

func TestEnsureProposalBlock_LeavesAnEmptyReplyAlone(t *testing.T) {
	action := "```json\n" + parisChip + "\n```"

	guaranteed, appended := ensureProposalBlock("", outputsFor("action", action))

	if guaranteed != "" || appended != "" {
		t.Fatal("an empty reply is the error path's business, not the net's")
	}
}
