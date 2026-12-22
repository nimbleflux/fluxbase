package ai

import (
	"errors"
	"net"
	"time"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/rs/zerolog/log"
)

// chatPingInterval is how often this server pings an idle chat connection.
// Zero means no keepalive: no configuration, or a configured 0.
func (h *ChatHandler) chatPingInterval() time.Duration {
	if h.config == nil {
		return 0
	}
	return h.config.GetChatPingInterval()
}

// startKeepalive pings the connection every chatPingInterval and closes it
// when the client stops answering.
//
// Without it an idle chat connection is dropped by proxies and load
// balancers after their idle timeout (60 s is common), which the client
// sees as a disconnect it did not ask for. It also bounds how long a
// connection whose client vanished without a close handshake is kept.
//
// The read deadline is moved out with every pong and every ping from the
// client, so a connection that is merely idle (a long turn, a user reading)
// is never closed for being quiet. The returned function stops the pings and
// waits for them to end.
func (h *ChatHandler) startKeepalive(c *websocket.Conn, chatCtx *ChatContext) func() {
	interval := h.chatPingInterval()
	if interval <= 0 {
		return func() {}
	}
	// Two missed pings and a grace period: a client that is slow, not gone,
	// keeps its connection.
	pongWait := 2*interval + keepaliveGrace
	extend := func(string) error { return c.SetReadDeadline(time.Now().Add(pongWait)) }
	_ = extend("")
	c.SetPongHandler(extend)
	c.SetPingHandler(func(data string) error {
		_ = extend("")
		return c.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(writeWait))
	})

	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-chatCtx.Ctx.Done():
				return
			case <-ticker.C:
			}
			if err := c.WriteControl(websocket.PingMessage, nil, time.Now().Add(writeWait)); err != nil {
				log.Info().Err(err).Msg("AI WebSocket connection is not answering pings; closing it")
				chatCtx.Cancel()
				_ = c.Close()
				return
			}
		}
	}()
	// Cancelling first: the ping loop below exits on the connection's
	// context, and the read loop's own cancel runs after this.
	return func() {
		chatCtx.Cancel()
		<-done
	}
}

// keepaliveGrace is how much longer than two ping intervals a client may
// take to answer. A variable so tests can shorten it.
var keepaliveGrace = 10 * time.Second

// isPingTimeout reports whether a failed read was the keepalive's deadline:
// the client stopped answering pings.
func isPingTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
