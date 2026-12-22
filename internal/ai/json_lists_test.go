package ai

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOrEmpty(t *testing.T) {
	t.Run("a nil slice becomes an empty one", func(t *testing.T) {
		var s []string
		got := orEmpty(s)
		require.NotNil(t, got)
		assert.Empty(t, got)
	})

	t.Run("an existing slice passes through", func(t *testing.T) {
		s := []string{"a"}
		assert.Same(t, &s[0], &orEmpty(s)[0])
	})

	t.Run("a handler list marshals as [] not null", func(t *testing.T) {
		var results []map[string]any // what a storage layer returns for no rows
		body, err := json.Marshal(map[string]any{"results": orEmpty(results)})
		require.NoError(t, err)
		assert.JSONEq(t, `{"results": []}`, string(body))
	})
}
