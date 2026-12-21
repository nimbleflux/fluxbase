package api

import (
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/config"
)

// Regression: route parameters (and other request strings) are views into the
// connection's request buffer, which fasthttp recycles for the next request.
// A handler that keeps one past its response, as background document
// processing did with the knowledge-base ID, reads the next request's bytes.
// In production that surfaced as chunk inserts failing with
// `invalid input syntax for type uuid: "55-ef2d-.../docum"`: a window into a
// later request's URL. Had the overwritten bytes formed a valid ID, the write
// would have landed in another knowledge base.
func TestRequestStrings_StayValidAfterTheHandlerReturns(t *testing.T) {
	const (
		firstID  = "3a7dafe8-423c-4c4a-9c87-40758f561463"
		secondID = "36545255-ef2d-4871-8b7e-ee13ee3135dd"
	)

	// The server's own app configuration must keep request strings stable.
	app := newFiberApp(&config.Config{}, "test")
	require.True(t, app.Config().Immutable, "Immutable must stay enabled: handlers keep request strings past the response")

	var kept paramSnapshot
	app.Get("/admin/ai/knowledge-bases/:id/documents/upload", func(c fiber.Ctx) error {
		kept = paramSnapshot{id: c.Params("id"), tenant: c.Get("X-FB-Tenant"), title: c.FormValue("title")}
		return c.SendString("accepted")
	})
	app.Get("/ai/knowledge-bases/:id/documents", func(c fiber.Ctx) error { return c.SendString("ok") })

	req := httptest.NewRequest("GET", "/admin/ai/knowledge-bases/"+firstID+"/documents/upload?title=scan", nil)
	req.Header.Set("X-FB-Tenant", "acme")
	_, err := app.Test(req)
	require.NoError(t, err)
	require.Equal(t, paramSnapshot{firstID, "acme", "scan"}, kept)

	// A different, shorter path reuses the recycled buffer.
	_, err = app.Test(httptest.NewRequest("GET", "/ai/knowledge-bases/"+secondID+"/documents", nil))
	require.NoError(t, err)

	assert.Equal(t, paramSnapshot{firstID, "acme", "scan"}, kept, "request strings kept past the handler must not change")
}

type paramSnapshot struct {
	id     string
	tenant string
	title  string
}
