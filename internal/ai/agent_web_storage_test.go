package ai

import (
	"bytes"
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
	"github.com/nimbleflux/fluxbase/internal/database"
)

// TestWebAgent_ResolvesAdminUISavedTavilyKey covers the path a deployment
// takes when the Tavily key is saved through the admin UI rather than an
// environment variable: a row in ai.tool_integrations. The web agent must
// resolve that row, decrypt the key, honour the row's settings, and record
// the search in ai.tool_audit_log.
//
// Row visibility follows the session's tenant scope (auth.has_tenant_access):
// a tenantless session sees instance-wide rows only, and a tenant session
// sees only that tenant's rows. Each case therefore pairs a row with a
// session in the same scope. An instance-wide key does not serve tenant
// sessions; deployments that want one key for everyone use the env var.
//
// Both the key lookup and the audit write run as service_role (no tenant)
// or tenant_service (tenant), so both tables need grants for those roles.
// A deployment whose app user is not a superuser fails with "permission
// denied" otherwise, and the audit failure is silent by design.
func TestWebAgent_ResolvesAdminUISavedTavilyKey(t *testing.T) {
	requireDB(t)

	cases := []struct {
		name     string
		tenantID string
	}{
		{name: "instance-wide row, tenantless chat session", tenantID: ""},
		{name: "tenant row, chat session in the same tenant", tenantID: uuid.NewString()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := aiTestCtx(t)
			if tc.tenantID != "" {
				ctx = database.ContextWithTenant(ctx, tc.tenantID)
			}
			userID := uuid.NewString()

			stub := newTavilyStub()
			defer stub.Close()

			// No env config, so the DB row is the only source of the key.
			storage := integrations.NewStorage(aiTestDB, bytes.Repeat([]byte("k"), 32), nil)
			created, err := storage.CreateIntegration(ctx, tc.tenantID, &integrations.CreateIntegrationRequest{
				Name:            "itest-tavily-" + uuid.NewString()[:8],
				IntegrationType: integrations.IntegrationTypeWebSearch,
				Provider:        integrations.ProviderTavily,
				Config: map[string]string{
					"api_key":       "tvly-saved-in-admin-ui",
					"base_url":      stub.server.URL,
					"default_depth": "advanced",
				},
				Enabled:   true,
				IsDefault: true,
			})
			require.NoError(t, err)
			t.Cleanup(func() {
				_ = storage.DeleteIntegration(ctx, tc.tenantID, created.ID)
				_ = aiTestDB.ExecuteWithAdminRole(context.Background(), func(tx pgx.Tx) error {
					_, err := tx.Exec(context.Background(),
						`DELETE FROM ai.tool_audit_log WHERE user_id = $1`, userID)
					return err
				})
			})

			provider := newFakeProvider("test")
			provider.QueueResponse(newWebToolCallResponse("call_1", "web_search", `{"query":"Berlin zoo"}`))
			provider.QueueResponse(newSimpleResponse("The zoo is open 9-18:30."))
			deps := &AgentDeps{
				Chatbot: &Chatbot{
					Name:             "test",
					Model:            "gpt-4",
					WebSearchEnabled: true,
				},
				Provider:        provider,
				Integrations:    storage,
				ToolAuditLogger: NewToolAuditLogger(aiTestDB),
				UserID:          userID,
				Sender:          newCaptureSender(),
				ConversationID:  uuid.NewString(),
			}
			state := NewState()
			state.SetUserMessage("what time does the zoo close?")
			require.NoError(t, NewWebAgent(deps).Run(ctx, state))

			assert.Equal(t, "The zoo is open 9-18:30.", state.FinalResponse())
			searches := stub.requests("/search")
			require.Len(t, searches, 1, "the saved key must let the search through")
			assert.Equal(t, []string{"Bearer tvly-saved-in-admin-ui"}, stub.authHeaders("/search"),
				"the key must be read back decrypted")
			assert.Equal(t, "advanced", searches[0]["search_depth"],
				"the row's default search depth must apply")

			// Read the row back through the same role switch that wrote it:
			// the audit logger runs as service_role or tenant_service, and
			// those are the roles the grants in the schema are for.
			var auditRows int
			require.NoError(t, (&database.TenantAware{DB: aiTestDB}).WithTenant(ctx, func(tx pgx.Tx) error {
				return tx.QueryRow(ctx,
					`SELECT count(*) FROM ai.tool_audit_log WHERE tool_name = 'web_search' AND user_id = $1`,
					userID).Scan(&auditRows)
			}))
			assert.Equal(t, 1, auditRows, "the search must be recorded in ai.tool_audit_log")
		})
	}
}
