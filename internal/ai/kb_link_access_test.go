package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Chatbot↔KB link management is user-scoped: the caller must have access to
// the knowledge base being linked, updated or unlinked, and principals
// without a user identity are refused.
func TestLinkKnowledgeBase_RequiresKBAccess(t *testing.T) {
	if testing.Short() || aiTestDBDown || aiTestDB == nil {
		t.Skip("Skipping integration test in short mode or without database")
	}

	ctx := context.Background()
	st := NewKnowledgeBaseStorage(aiTestDB)

	insertUser := func(label string) string {
		var id uuid.UUID
		err := aiTestDB.Pool().QueryRow(ctx, `
			INSERT INTO auth.users (email, password_hash, email_verified)
			VALUES ($1, 'x', TRUE) RETURNING id
		`, "kblink-"+label+"-"+uuid.NewString()+"@example.com").Scan(&id)
		require.NoError(t, err)
		t.Cleanup(func() {
			_, _ = aiTestDB.Pool().Exec(ctx, "DELETE FROM auth.users WHERE id = $1", id)
		})
		return id.String()
	}
	owner := insertUser("owner")
	other := insertUser("other")

	var kbID string
	err := aiTestDB.Pool().QueryRow(ctx, `
		INSERT INTO ai.knowledge_bases (name, owner_id, created_by)
		VALUES ($1, $2, $2) RETURNING id
	`, "linktest-"+uuid.NewString(), owner).Scan(&kbID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = aiTestDB.Pool().Exec(ctx, "DELETE FROM ai.knowledge_bases WHERE id = $1", kbID)
	})

	var chatbotID string
	err = aiTestDB.Pool().QueryRow(ctx, `
		INSERT INTO ai.chatbots (name, code, created_by)
		VALUES ($1, 'export default {}', $2) RETURNING id
	`, "linktest-"+uuid.NewString(), other).Scan(&chatbotID)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = aiTestDB.Pool().Exec(ctx, "DELETE FROM ai.chatbots WHERE id = $1", chatbotID)
	})

	handler := NewKnowledgeBaseHandler(st, nil)
	newApp := func(userID string) *fiber.App {
		app := fiber.New()
		app.Use(func(c fiber.Ctx) error {
			if userID != "" {
				c.Locals("user_id", userID)
			}
			return c.Next()
		})
		app.Post("/ai/chatbots/:id/knowledge-bases", handler.LinkKnowledgeBase)
		return app
	}
	linkBody := `{"knowledge_base_id":"` + kbID + `"}`

	// A user without access to the knowledge base cannot link it.
	req := httptest.NewRequest(http.MethodPost, "/ai/chatbots/"+chatbotID+"/knowledge-bases", strings.NewReader(linkBody))
	req.Header.Set("Content-Type", "application/json")
	resp, err := newApp(other).Test(req)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusForbidden, resp.StatusCode)

	// A principal without a user identity is refused.
	req2 := httptest.NewRequest(http.MethodPost, "/ai/chatbots/"+chatbotID+"/knowledge-bases", strings.NewReader(linkBody))
	req2.Header.Set("Content-Type", "application/json")
	resp, err = newApp("").Test(req2)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusForbidden, resp.StatusCode)

	// The knowledge base owner can link it.
	req3 := httptest.NewRequest(http.MethodPost, "/ai/chatbots/"+chatbotID+"/knowledge-bases", strings.NewReader(linkBody))
	req3.Header.Set("Content-Type", "application/json")
	resp, err = newApp(owner).Test(req3)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusCreated, resp.StatusCode)
	var linked map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&linked))

	// With the link in place, a user without KB access cannot update or
	// remove it.
	app2 := fiber.New()
	app2.Use(func(c fiber.Ctx) error {
		c.Locals("user_id", other)
		return c.Next()
	})
	app2.Put("/ai/chatbots/:id/knowledge-bases/:kb_id", handler.UpdateChatbotKnowledgeBase)
	app2.Delete("/ai/chatbots/:id/knowledge-bases/:kb_id", handler.UnlinkKnowledgeBase)

	req4 := httptest.NewRequest(http.MethodPut, "/ai/chatbots/"+chatbotID+"/knowledge-bases/"+kbID, strings.NewReader(`{"priority":2}`))
	req4.Header.Set("Content-Type", "application/json")
	resp, err = app2.Test(req4)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusForbidden, resp.StatusCode)

	resp, err = app2.Test(httptest.NewRequest(http.MethodDelete, "/ai/chatbots/"+chatbotID+"/knowledge-bases/"+kbID, nil))
	require.NoError(t, err)
	require.Equal(t, fiber.StatusForbidden, resp.StatusCode)
}
