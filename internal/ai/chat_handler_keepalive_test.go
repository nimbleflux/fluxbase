package ai

import (
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	fws "github.com/fasthttp/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/config"
)

// withKeepaliveGrace shortens the time a client may take to answer a ping,
// so a test can watch a silent client being closed.
func withKeepaliveGrace(t *testing.T, grace time.Duration) {
	t.Helper()
	before := keepaliveGrace
	keepaliveGrace = grace
	t.Cleanup(func() { keepaliveGrace = before })
}

// TestKeepalive_PingsAnIdleConnection covers the keepalive: a connection
// with nothing to say is pinged, so proxies do not drop it as idle.
func TestKeepalive_PingsAnIdleConnection(t *testing.T) {
	url := startChatSocket(t, &ChatHandler{config: &config.AIConfig{ChatPingInterval: 40 * time.Millisecond}})
	conn := dialChat(t, url)

	var pings atomic.Int32
	conn.SetPingHandler(func(data string) error {
		pings.Add(1)
		return conn.WriteControl(fws.PongMessage, []byte(data), time.Now().Add(time.Second))
	})

	// Pings are read while a read is pending (the library handles control
	// frames inside ReadMessage), so one read with a deadline is enough.
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, data, err := conn.ReadMessage()
	require.Error(t, err, "the read ends with its deadline")
	assert.Nil(t, data, "the server sends no data message on an idle connection")
	assert.GreaterOrEqual(t, pings.Load(), int32(3), "an idle connection is pinged repeatedly")
}

// TestKeepalive_ClosesAConnectionThatStopsAnswering covers a client that
// vanishes without a close handshake: its connection is closed once it has
// missed two pings, instead of being kept until the TCP stack gives up.
func TestKeepalive_ClosesAConnectionThatStopsAnswering(t *testing.T) {
	withKeepaliveGrace(t, 100*time.Millisecond)
	url := startChatSocket(t, &ChatHandler{config: &config.AIConfig{ChatPingInterval: 40 * time.Millisecond}})
	conn := dialChat(t, url)
	// Swallow the server's pings: no pong is ever sent.
	conn.SetPingHandler(func(string) error { return nil })

	closed := make(chan error, 1)
	go func() {
		_, _, err := conn.ReadMessage()
		closed <- err
	}()
	select {
	case err := <-closed:
		require.Error(t, err, "the server closes the connection")
	case <-time.After(3 * time.Second):
		t.Fatal("the server kept a connection whose client stopped answering")
	}
}

// TestKeepalive_OffWithoutAnInterval covers a configuration without
// keepalive: nothing is sent on an idle connection.
func TestKeepalive_OffWithoutAnInterval(t *testing.T) {
	for name, cfg := range map[string]*config.AIConfig{"no config": nil, "disabled": {ChatPingInterval: 0}} {
		t.Run(name, func(t *testing.T) {
			url := startChatSocket(t, &ChatHandler{config: cfg})
			conn := dialChat(t, url)

			var pings atomic.Int32
			conn.SetPingHandler(func(string) error {
				pings.Add(1)
				return nil
			})
			_ = conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
			_, data, err := conn.ReadMessage()
			var netErr net.Error
			require.True(t, errors.As(err, &netErr) && netErr.Timeout(), "nothing arrives, not even a close: %v", err)
			assert.Nil(t, data)
			assert.Zero(t, pings.Load())
		})
	}
}
