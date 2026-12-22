package ai

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func rows(n int) []map[string]any {
	out := make([]map[string]any, n)
	for i := range out {
		out[i] = map[string]any{"id": i, "name": "row"}
	}
	return out
}

// TestFormatRowsForLLM_SmallResultsArriveComplete covers the budget's point:
// a result that fit was previously cut at five rows and the model guessed
// about the rest.
func TestFormatRowsForLLM_SmallResultsArriveComplete(t *testing.T) {
	payload, shown, total := formatRowsForLLM(rows(12))
	assert.Equal(t, 12, shown)
	assert.Equal(t, 12, total)
	assert.Contains(t, payload, "12 of 12 rows")
	assert.NotContains(t, payload, "rows shown;")

	var parsed []map[string]any
	data := payload[strings.Index(payload, "["):]
	assert.NoError(t, json.Unmarshal([]byte(data[:strings.LastIndex(data, "]")+1]), &parsed))
	assert.Len(t, parsed, 12)
}

// TestFormatRowsForLLM_LargeResultsStayBounded covers the cap: a wide result
// hands over what fits and says what was left out.
func TestFormatRowsForLLM_LargeResultsStayBounded(t *testing.T) {
	big := make([]map[string]any, 500)
	for i := range big {
		big[i] = map[string]any{"id": i, "blob": strings.Repeat("x", 100)}
	}
	payload, shown, total := formatRowsForLLM(big)
	assert.Less(t, shown, 500)
	assert.Equal(t, 500, total)
	assert.Contains(t, payload, "rows shown;")
	assert.Less(t, len(payload), maxRowsPayloadChars+400, "the payload stays near the budget plus the note")
}

// TestFormatRowsForLLM_OversizedRowIsStillDelivered covers a single row over
// the budget: it is cut, not dropped.
func TestFormatRowsForLLM_OversizedRowIsStillDelivered(t *testing.T) {
	payload, shown, total := formatRowsForLLM([]map[string]any{{"blob": strings.Repeat("y", maxRowsPayloadChars*2)}})
	assert.Equal(t, 1, shown)
	assert.Equal(t, 1, total)
	assert.Contains(t, payload, "1 of 1 rows")
	assert.Less(t, len(payload), maxRowsPayloadChars+200)
}

// TestFormatRowsForLLM_EmptyResult covers the empty case.
func TestFormatRowsForLLM_EmptyResult(t *testing.T) {
	payload, shown, total := formatRowsForLLM(nil)
	assert.Empty(t, payload)
	assert.Zero(t, shown)
	assert.Zero(t, total)
}
