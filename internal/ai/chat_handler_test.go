package ai

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestErrorWithDetail(t *testing.T) {
	providerErr := errors.New(`openai returned status 400: {"error":{"message":"Function tools with reasoning_effort are not supported for gpt-6.2-sol in /v1/chat/completions."}}`)

	t.Run("instance admin gets the provider's error", func(t *testing.T) {
		msg := errorWithDetail("conv-1", "STREAM_ERROR", "Error generating response", providerErr, true)
		assert.Equal(t, "Error generating response", msg.Error)
		assert.Equal(t, "STREAM_ERROR", msg.Code)
		assert.Equal(t, providerErr.Error(), msg.Detail)
		data, err := json.Marshal(msg)
		require.NoError(t, err)
		assert.Contains(t, string(data), `"detail":"openai returned status 400`)
	})

	t.Run("other users get the generic message only", func(t *testing.T) {
		msg := errorWithDetail("conv-1", "STREAM_ERROR", "Error generating response", providerErr, false)
		assert.Equal(t, "Error generating response", msg.Error)
		assert.Empty(t, msg.Detail)
		data, err := json.Marshal(msg)
		require.NoError(t, err)
		assert.NotContains(t, string(data), "detail")
	})

	t.Run("no cause leaves the detail out for admins too", func(t *testing.T) {
		msg := errorWithDetail("conv-1", "PROVIDER_ERROR", "AI provider not available", nil, true)
		assert.Empty(t, msg.Detail)
	})

	t.Run("a long cause is cut on a character boundary", func(t *testing.T) {
		msg := errorWithDetail("conv-1", "STREAM_ERROR", "Error generating response", errors.New(strings.Repeat("é", maxErrorDetailRunes+50)), true)
		runes := []rune(msg.Detail)
		assert.Len(t, runes, maxErrorDetailRunes+1)
		assert.Equal(t, "…", string(runes[len(runes)-1]))
		assert.True(t, utf8.ValidString(msg.Detail))
	})
}

func TestParseMCPExecuteSQLResult(t *testing.T) {
	h := &ChatHandler{} // Method doesn't use handler fields

	t.Run("parses valid execute_sql result", func(t *testing.T) {
		args := map[string]any{
			"sql":         "SELECT * FROM trips ORDER BY date DESC LIMIT 4",
			"description": "Get last 4 trips",
		}
		resultContent := `{
			"success": true,
			"row_count": 4,
			"columns": ["id", "destination", "date"],
			"rows": [
				{"id": 1, "destination": "Paris", "date": "2024-01-15"},
				{"id": 2, "destination": "Tokyo", "date": "2024-02-20"},
				{"id": 3, "destination": "London", "date": "2024-03-10"},
				{"id": 4, "destination": "Berlin", "date": "2024-04-05"}
			],
			"summary": "Returned 4 row(s) in 15ms",
			"duration_ms": 15,
			"tables": ["trips"]
		}`

		result := h.parseMCPExecuteSQLResult(args, resultContent)

		require.NotNil(t, result)
		assert.Equal(t, "SELECT * FROM trips ORDER BY date DESC LIMIT 4", result.Query)
		assert.Equal(t, "Returned 4 row(s) in 15ms", result.Summary)
		assert.Equal(t, 4, result.RowCount)
		assert.Len(t, result.Data, 4)
		assert.Equal(t, "Paris", result.Data[0]["destination"])
	})

	t.Run("returns nil for invalid JSON", func(t *testing.T) {
		args := map[string]any{
			"sql": "SELECT * FROM trips",
		}
		resultContent := "not valid json"

		result := h.parseMCPExecuteSQLResult(args, resultContent)

		assert.Nil(t, result)
	})

	t.Run("returns nil for failed query", func(t *testing.T) {
		args := map[string]any{
			"sql": "SELECT * FROM nonexistent",
		}
		resultContent := `{
			"success": false,
			"row_count": 0,
			"columns": [],
			"rows": [],
			"summary": "Query failed",
			"duration_ms": 5,
			"tables": []
		}`

		result := h.parseMCPExecuteSQLResult(args, resultContent)

		assert.Nil(t, result)
	})

	t.Run("handles empty rows", func(t *testing.T) {
		args := map[string]any{
			"sql": "SELECT * FROM trips WHERE 1=0",
		}
		resultContent := `{
			"success": true,
			"row_count": 0,
			"columns": ["id", "destination"],
			"rows": [],
			"summary": "Returned 0 row(s) in 5ms",
			"duration_ms": 5,
			"tables": ["trips"]
		}`

		result := h.parseMCPExecuteSQLResult(args, resultContent)

		require.NotNil(t, result)
		assert.Equal(t, 0, result.RowCount)
		assert.Empty(t, result.Data)
	})

	t.Run("handles missing sql in args", func(t *testing.T) {
		args := map[string]any{
			"description": "Some query",
		}
		resultContent := `{
			"success": true,
			"row_count": 1,
			"columns": ["id"],
			"rows": [{"id": 1}],
			"summary": "Returned 1 row(s) in 5ms",
			"duration_ms": 5,
			"tables": ["trips"]
		}`

		result := h.parseMCPExecuteSQLResult(args, resultContent)

		require.NotNil(t, result)
		assert.Equal(t, "", result.Query)
		assert.Equal(t, 1, result.RowCount)
	})
}
