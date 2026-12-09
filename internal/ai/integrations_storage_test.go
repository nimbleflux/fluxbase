package ai

import (
	"bytes"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
)

// TestIntegrationsStorage_ReadsInstanceWideRow covers an integration saved
// through the admin UI for the whole instance, which has no tenant. Its
// tenant_id is NULL, and every read path scans that column, so each one has
// to tolerate the NULL. Before this they all failed with "cannot scan NULL
// into *string": the key could be saved but never read back, and the admin
// UI's list failed as soon as one such row existed.
func TestIntegrationsStorage_ReadsInstanceWideRow(t *testing.T) {
	requireDB(t)
	ctx := aiTestCtx(t)

	storage := integrations.NewStorage(aiTestDB, bytes.Repeat([]byte("k"), 32), nil)
	created, err := storage.CreateIntegration(ctx, "", &integrations.CreateIntegrationRequest{
		Name:            "itest-instance-wide-" + uuid.NewString()[:8],
		IntegrationType: integrations.IntegrationTypeWebSearch,
		Provider:        integrations.ProviderTavily,
		Config:          map[string]string{"api_key": "tvly-instance-wide"},
		Enabled:         true,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = storage.DeleteIntegration(ctx, "", created.ID) })

	// assertReadable checks that one read path returned the saved row intact.
	assertReadable := func(t *testing.T, got *integrations.Integration, err error) {
		t.Helper()
		require.NoError(t, err)
		require.NotNil(t, got)
		assert.Equal(t, created.ID, got.ID)
		assert.Empty(t, got.TenantID, "an instance-wide row has no tenant")
		assert.Equal(t, "tvly-instance-wide", got.Config["api_key"],
			"the key must be read back decrypted")
	}

	t.Run("by id", func(t *testing.T) {
		got, err := storage.GetIntegration(ctx, created.ID)
		assertReadable(t, got, err)
	})

	t.Run("by name", func(t *testing.T) {
		got, err := storage.GetIntegrationByName(ctx, created.Name)
		assertReadable(t, got, err)
	})

	t.Run("default for the type", func(t *testing.T) {
		got, err := storage.GetDefaultIntegration(ctx, integrations.IntegrationTypeWebSearch)
		assertReadable(t, got, err)
	})

	t.Run("list", func(t *testing.T) {
		webSearch := integrations.IntegrationTypeWebSearch
		for _, tc := range []struct {
			name string
			typ  *integrations.IntegrationType
		}{
			{name: "all types", typ: nil},
			{name: "one type", typ: &webSearch},
		} {
			t.Run(tc.name, func(t *testing.T) {
				rows, err := storage.ListIntegrations(ctx, tc.typ)
				require.NoError(t, err, "one instance-wide row must not break the list")

				var found *integrations.Integration
				for _, r := range rows {
					if r.ID == created.ID {
						found = r
					}
				}
				require.NotNil(t, found, "the list must contain the instance-wide row")
				assertReadable(t, found, nil)
			})
		}
	})
}
