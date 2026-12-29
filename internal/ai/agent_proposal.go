package ai

import (
	"encoding/json"
	"regexp"
	"strings"
)

// The client turns a specialist's fenced JSON proposal into the actionable
// card the user accepts — the trip-create chip, plan-item chips. Synthesis
// paraphrases specialist answers into one reply, and a paraphrase can drop
// the block or bend it; after that the user reads one plan and accepts
// another (the reported case: the reply proposed June 25–27, the chip the
// client recovered from the specialist's stored output created June 11–13).
//
// The synthesizer prompt binds the prose to the block; this file makes
// carrying the block deterministic, so the card the client parses out of the
// reply is always the specialist's, whatever the model did.

// fencedJSONBlock matches a closed fenced block and captures its content.
var fencedJSONBlock = regexp.MustCompile("(?s)```(?:json)?[ \t]*\\n(.*?)```")

// proposalBlocks returns the fenced JSON blocks across the specialist
// outputs that look like client-facing proposals: the content parses as
// JSON, and its objects carry a "target" (the chip contract) or a "title"
// together with a "day" (plan items). Tool-result echoes carry neither and
// are ignored. The action agent is scanned first — mutations and proposals
// live there — then the others in name order, so the proposal of the agent
// that can act wins when two specialists fenced something.
func proposalBlocks(outputs []AgentOutput) []string {
	byName := make(map[string]string, len(outputs))
	for _, o := range outputs {
		byName[o.Name] = o.Content
	}
	order := []string{"action", "web", "sql", "kb", "chat"}

	var blocks []string
	seen := make(map[string]bool)
	for _, name := range order {
		content, ok := byName[name]
		if !ok {
			continue
		}
		for _, m := range fencedJSONBlock.FindAllStringSubmatch(content, -1) {
			block := strings.TrimSpace(m[1])
			if !seen[block] && isProposalJSON(block) {
				seen[block] = true
				blocks = append(blocks, block)
			}
		}
	}
	return blocks
}

// isProposalJSON reports whether the block parses as JSON whose objects are
// client-facing proposals: an object with "target" (any chip) or with
// "title" and "day" (a plan item). A bare scalar, or rows echoing tool
// results, do not qualify.
func isProposalJSON(content string) bool {
	var parsed any
	if err := json.Unmarshal([]byte(content), &parsed); err != nil {
		return false
	}
	objects := jsonObjects(parsed)
	for _, obj := range objects {
		_, hasTarget := obj["target"]
		_, hasTitle := obj["title"]
		_, hasDay := obj["day"]
		if hasTarget || (hasTitle && hasDay) {
			return true
		}
	}
	return false
}

// jsonObjects flattens a parsed JSON value into the objects it holds, one
// level of array wrapping included — a proposal is one object or an array
// of them, never something deeper.
func jsonObjects(parsed any) []map[string]any {
	switch v := parsed.(type) {
	case map[string]any:
		return []map[string]any{v}
	case []any:
		var out []map[string]any
		for _, item := range v {
			if obj, ok := item.(map[string]any); ok {
				out = append(out, obj)
			}
		}
		return out
	default:
		return nil
	}
}

// ensureProposalBlock appends every specialist proposal the reply does not
// already carry, as a fenced block at the end — where the client looks
// first. A reply that already contains a block verbatim (the synthesizer is
// instructed to repeat it) is left alone; a mangled or missing one is
// repaired with the specialist's exact text. The returned suffix is what
// was appended ("" when nothing was): a streamed answer is already on the
// client, and only the difference still needs to reach it.
func ensureProposalBlock(final string, outputs []AgentOutput) (guaranteed, appended string) {
	if strings.TrimSpace(final) == "" {
		return final, ""
	}
	var missing []string
	for _, block := range proposalBlocks(outputs) {
		if !strings.Contains(final, block) {
			missing = append(missing, block)
		}
	}
	if len(missing) == 0 {
		return final, ""
	}
	appended = "\n\n"
	for i, block := range missing {
		if i > 0 {
			appended += "\n\n"
		}
		appended += "```json\n" + block + "\n```"
	}
	return final + appended, appended
}
