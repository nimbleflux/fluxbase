package ai

import (
	"encoding/json"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/fasthttp/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/config"
)

// The chat socket caps the size of one inbound message. The cap lives in the
// websocket library's connection, so these tests run the real handler behind
// a real TCP listener instead of a fake connection.

// startChatSocket serves h.HandleWebSocket on a loopback listener and returns
// its ws:// URL.
func startChatSocket(t *testing.T, h *ChatHandler) string {
	t.Helper()
	app := fiber.New()
	app.Get("/ws", h.HandleWebSocket)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	return "ws://" + ln.Addr().String() + "/ws"
}

// dialChat opens a chat connection and reads with a deadline, so a socket that
// never answers fails the test instead of hanging it.
func dialChat(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		// Close with a handshake, so the server does not log a dropped client.
		_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
		_ = conn.Close()
	})
	deadline := time.Now().Add(10 * time.Second)
	require.NoError(t, conn.SetReadDeadline(deadline))
	return conn
}

// assertClosedTooBig reads until the server closes the connection and checks
// that it said why: 1009, the code for a message over the limit.
func assertClosedTooBig(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	_, _, err := conn.ReadMessage()
	require.Error(t, err, "the server should close the connection")
	var closeErr *websocket.CloseError
	if errors.As(err, &closeErr) {
		assert.Equal(t, websocket.CloseMessageTooBig, closeErr.Code)
	}
}

func TestChatHandler_MaxMessageSize(t *testing.T) {
	testCases := []struct {
		name   string
		config *config.AIConfig
		want   int64
	}{
		{"no config", nil, config.DefaultAIChatMaxMessageSize},
		{"unset", &config.AIConfig{}, config.DefaultAIChatMaxMessageSize},
		{"configured", &config.AIConfig{ChatMaxMessageSize: 4096}, 4096},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, (&ChatHandler{config: tc.config}).maxMessageSize())
		})
	}
}

func TestChatHandler_InboundMessageOverTheLimitClosesTheConnection(t *testing.T) {
	const limit = 256
	url := startChatSocket(t, &ChatHandler{config: &config.AIConfig{ChatMaxMessageSize: limit}})

	t.Run("a message within the limit is read and answered", func(t *testing.T) {
		conn := dialChat(t, url)
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":`+strings.Repeat(" ", limit-32))))

		_, reply, err := conn.ReadMessage()
		require.NoError(t, err)
		var msg ServerMessage
		require.NoError(t, json.Unmarshal(reply, &msg))
		assert.Equal(t, "error", msg.Type)
		assert.Equal(t, "INVALID_MESSAGE", msg.Code)
	})

	t.Run("a message over the limit is never read", func(t *testing.T) {
		conn := dialChat(t, url)
		_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"message","content":"`+strings.Repeat("a", limit)+`"}`))

		assertClosedTooBig(t, conn)
	})
}

func TestChatHandler_DefaultLimitAppliesWithoutConfiguration(t *testing.T) {
	url := startChatSocket(t, &ChatHandler{})

	// A message at the default cap is still read (and, as malformed JSON, answered).
	atCap := strings.Repeat("a", int(config.DefaultAIChatMaxMessageSize))
	t.Run("at the cap", func(t *testing.T) {
		conn := dialChat(t, url)
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(atCap)))

		_, reply, err := conn.ReadMessage()
		require.NoError(t, err)
		assert.Contains(t, string(reply), "INVALID_MESSAGE")
	})

	t.Run("just over the cap", func(t *testing.T) {
		conn := dialChat(t, url)
		_ = conn.WriteMessage(websocket.TextMessage, []byte(atCap+"a"))

		assertClosedTooBig(t, conn)
	})
}
