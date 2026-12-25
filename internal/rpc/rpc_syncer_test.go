package rpc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestRPCSyncer_Preprocess_ReadOnlyDeclaration covers the deploy-time half of
// the @fluxbase:readonly check: a procedure that declares itself read-only
// but carries a writing statement is refused by the filesystem sync, so the
// mistake surfaces where it is made rather than when a chatbot skips a
// confirmation for it.
func TestRPCSyncer_Preprocess_ReadOnlyDeclaration(t *testing.T) {
	s := newRPCSyncer(&Handler{validator: NewValidator()}, context.Background(), "", "filesystem")

	t.Run("refused when the statement can write", func(t *testing.T) {
		code := "-- @fluxbase:readonly\nINSERT INTO visits (name) VALUES ($name);"
		err := s.Preprocess(context.Background(), procedureSyncItem{loaded: &LoadedProcedure{
			Name: "add_visit", Code: code, SQLQuery: "INSERT INTO visits (name) VALUES ($name);",
		}})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "@fluxbase:readonly")
	})

	t.Run("a plain select passes", func(t *testing.T) {
		code := "-- @fluxbase:readonly\nSELECT * FROM visits WHERE user_id = $user_id;"
		err := s.Preprocess(context.Background(), procedureSyncItem{loaded: &LoadedProcedure{
			Name: "list_visits", Code: code, SQLQuery: "SELECT * FROM visits WHERE user_id = $user_id;",
		}})
		require.NoError(t, err)
	})
}
