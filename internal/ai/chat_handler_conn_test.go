package ai

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fws "github.com/fasthttp/websocket"
	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// These tests run the connection loop behind a real listener. What they
// check (a cancel read while a turn waits on the provider, a client that
// goes away, writes from two goroutines) only exists on a live socket.

// newSeededChatHandler builds a handler whose one chatbot runs on provider
// without any storage: the provider is pre-cached and the conversation is
// already open on the returned context.
func newSeededChatHandler(t *testing.T, provider Provider) (*ChatHandler, *Chatbot, *ChatContext) {
	t.Helper()

	chatbot := &Chatbot{ID: "bot-1", Name: "conn-test-bot", Enabled: true}
	chatbot.ApplyConfig(DefaultChatbotConfig())
	chatbot.ReasoningMode = "supervisor" // PopulateDerivedFields sets this on load

	h := &ChatHandler{
		providers:         map[string]Provider{"p": provider},
		defaultProviderID: "p",
		limiter:           &ChatbotLimiter{rateLimits: map[string]*rateLimitEntry{}, dailyUsage: map[string]*dailyUsageEntry{}},
		conversations:     NewConversationManager(nil, time.Hour, 50),
		schemaBuilder:     NewSchemaBuilder(nil),
	}
	// With the integration database, SQL can run and the schema can be read;
	// without it a turn must not need either.
	if !aiTestDBDown && aiTestDB != nil {
		h.schemaBuilder = NewSchemaBuilder(aiTestDB)
		h.executor = NewExecutor(aiTestDB, nil, 100, 5*time.Second)
	}
	state, err := h.conversations.CreateConversation(context.Background(), chatbot, nil, nil)
	require.NoError(t, err)

	chatCtx := &ChatContext{
		Ctx:           context.Background(),
		Conversations: map[string]*ConversationState{state.ID: state},
		ActiveChatbot: chatbot,
	}
	return h, chatbot, chatCtx
}

// serveSeeded runs serveConnection on a pre-built context, so a turn can be
// started with a plain message instead of start_chat (which needs storage).
func serveSeeded(t *testing.T, h *ChatHandler, chatCtx *ChatContext) string {
	t.Helper()
	connCtx, cancel := context.WithCancel(context.Background())
	chatCtx.Ctx, chatCtx.Cancel = connCtx, cancel

	app := fiber.New()
	app.Get("/ws", websocket.New(func(c *websocket.Conn) {
		chatCtx.Conn = c
		h.serveConnection(c, chatCtx)
	}))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	return "ws://" + ln.Addr().String() + "/ws"
}

// chatClient sends and reads chat messages with a deadline on every read.
type chatClient struct {
	t    *testing.T
	conn *fws.Conn
}

func dialChatClient(t *testing.T, url string) *chatClient {
	t.Helper()
	conn := dialChat(t, url)
	return &chatClient{t: t, conn: conn}
}

func (c *chatClient) send(v any) {
	c.t.Helper()
	data, err := json.Marshal(v)
	require.NoError(c.t, err)
	require.NoError(c.t, connWrite(c.conn, data))
}

// next reads one event, failing the test if none arrives in time.
func (c *chatClient) next() ServerMessage {
	c.t.Helper()
	_, data, err := c.conn.ReadMessage()
	require.NoError(c.t, err, "expected another event")
	var msg ServerMessage
	require.NoError(c.t, json.Unmarshal(data, &msg))
	return msg
}

// until reads until an event of one of types arrives and returns it with
// everything read before it.
func (c *chatClient) until(types ...string) (ServerMessage, []ServerMessage) {
	c.t.Helper()
	var before []ServerMessage
	for i := 0; i < 200; i++ {
		msg := c.next()
		for _, typ := range types {
			if msg.Type == typ {
				return msg, before
			}
		}
		before = append(before, msg)
	}
	c.t.Fatalf("no %s event among 200 events", strings.Join(types, "|"))
	return ServerMessage{}, nil
}

func connWrite(conn *fws.Conn, data []byte) error {
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return conn.WriteMessage(fws.TextMessage, data)
}

// routingResponse is the supervisor's plan for a turn answered by the chat
// specialist.
func routingResponse(route string) *ChatResponse {
	return newSimpleResponse(`{"user_language":"English","route":["` + route + `"],"requires_synthesis":false,"is_investigative":false,"min_tool_calls":0}`)
}

// isRoutingCall reports whether a request is the supervisor's.
func isRoutingCall(req *ChatRequest) bool {
	return req != nil && len(req.Messages) > 0 && strings.Contains(req.Messages[0].Content, "routing assistant")
}

// lastMessage is the user message of a request.
func lastMessage(req *ChatRequest) string {
	return req.Messages[len(req.Messages)-1].Content
}

// TestServeConnection_CancelStopsTheTurnAndKeepsTheConnection covers the
// cancel message. It used to be read only after the turn it meant to stop
// had finished, and answering it closed the socket.
func TestServeConnection_CancelStopsTheTurnAndKeepsTheConnection(t *testing.T) {
	provider := newFakeProvider("p")
	blocked := make(chan struct{}, 1)
	var calls atomic.Int32
	provider.chatWithContext = func(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
		switch calls.Add(1) {
		case 1:
			// The turn's first call waits on the provider until it is cancelled.
			blocked <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		case 2:
			return routingResponse("chat"), nil
		default:
			return newSimpleResponse("Hello there."), nil
		}
	}
	h, _, chatCtx := newSeededChatHandler(t, provider)
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))
	conversationID := firstKey(chatCtx.Conversations)

	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "hi"})
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never reached the provider")
	}

	sentAt := time.Now()
	client.send(ClientMessage{Type: "cancel", ConversationID: conversationID})
	cancelled, before := client.until("cancelled", "done", "error")
	assert.Equal(t, "cancelled", cancelled.Type, "the turn ends with cancelled, not with done or an error (got %v first)", types(before))
	assert.Equal(t, conversationID, cancelled.ConversationID)
	assert.Less(t, time.Since(sentAt), 3*time.Second, "cancel is answered as soon as the provider call is cut short")

	// The same socket takes the next message.
	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "and again?"})
	done, events := client.until("done", "error")
	assert.Equal(t, "done", done.Type)
	assert.Contains(t, contents(events), "Hello there.")
	assert.Equal(t, int32(3), calls.Load(), "the cancelled turn made one call; the next turn made its two")
}

// TestServeConnection_ClientLeavingStopsTheTurn covers a client that goes
// away mid-turn. The provider call is cut short instead of running on.
func TestServeConnection_ClientLeavingStopsTheTurn(t *testing.T) {
	provider := newFakeProvider("p")
	started := make(chan struct{})
	aborted := make(chan error, 1)
	provider.chatWithContext = func(ctx context.Context, _ *ChatRequest) (*ChatResponse, error) {
		close(started)
		<-ctx.Done()
		aborted <- ctx.Err()
		return nil, ctx.Err()
	}
	h, _, chatCtx := newSeededChatHandler(t, provider)
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))

	client.send(ClientMessage{Type: "message", ConversationID: firstKey(chatCtx.Conversations), Content: "hi"})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never reached the provider")
	}

	require.NoError(t, client.conn.Close()) // no close handshake: the socket just goes away
	select {
	case err := <-aborted:
		assert.ErrorIs(t, err, context.Canceled)
	case <-time.After(3 * time.Second):
		t.Fatal("the provider call kept running after the client left")
	}
}

// TestServeConnection_MessagesRunInOrder covers two messages sent while the
// first is still generating. They used to queue in the socket; they queue
// in the connection now, and still run one after the other.
func TestServeConnection_MessagesRunInOrder(t *testing.T) {
	provider := newFakeProvider("p")
	gate := make(chan struct{})
	var mu sync.Mutex
	var order []string
	provider.chatWithContext = func(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
		if isRoutingCall(req) {
			mu.Lock()
			order = append(order, "start:"+lastMessage(req))
			mu.Unlock()
			if lastMessage(req) == "first" {
				select {
				case <-gate:
				case <-ctx.Done():
				}
			}
			return routingResponse("chat"), nil
		}
		mu.Lock()
		order = append(order, "answered:"+lastMessage(req))
		mu.Unlock()
		return newSimpleResponse("reply to " + lastMessage(req)), nil
	}
	h, _, chatCtx := newSeededChatHandler(t, provider)
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))
	conversationID := firstKey(chatCtx.Conversations)

	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "first"})
	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "second"})

	// The second message waits for the first turn.
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	assert.Equal(t, []string{"start:first"}, order, "the second turn must not start while the first is generating")
	mu.Unlock()
	close(gate)

	firstDone, firstEvents := client.until("done", "error")
	assert.Equal(t, "done", firstDone.Type)
	assert.Equal(t, []string{"reply to first"}, contents(firstEvents))
	secondDone, secondEvents := client.until("done", "error")
	assert.Equal(t, "done", secondDone.Type)
	assert.Equal(t, []string{"reply to second"}, contents(secondEvents))

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{"start:first", "answered:first", "start:second", "answered:second"}, order)
}

// TestServeConnection_CancelDropsQueuedMessages covers a cancel that
// arrives with a turn running and another message waiting behind it.
func TestServeConnection_CancelDropsQueuedMessages(t *testing.T) {
	provider := newFakeProvider("p")
	blocked := make(chan struct{}, 2)
	provider.chatWithContext = func(ctx context.Context, _ *ChatRequest) (*ChatResponse, error) {
		blocked <- struct{}{}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	h, _, chatCtx := newSeededChatHandler(t, provider)
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))
	conversationID := firstKey(chatCtx.Conversations)

	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "first"})
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatal("the turn never reached the provider")
	}
	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "second"})
	time.Sleep(50 * time.Millisecond) // let it queue
	client.send(ClientMessage{Type: "cancel", ConversationID: conversationID})

	cancelled, _ := client.until("cancelled", "done", "error")
	assert.Equal(t, "cancelled", cancelled.Type)

	// Nothing else runs: one cancelled event, and the provider is not asked again.
	_ = client.conn.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	_, _, err := client.conn.ReadMessage()
	assert.Error(t, err, "the queued message must not run after a cancel")
	assert.Equal(t, 1, len(provider.Requests()))
}

// TestServeConnection_CancelWithNothingRunningIsAcknowledged covers a cancel
// that arrives between turns.
func TestServeConnection_CancelWithNothingRunningIsAcknowledged(t *testing.T) {
	h, _, chatCtx := newSeededChatHandler(t, newFakeProvider("p"))
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))

	client.send(ClientMessage{Type: "cancel", ConversationID: "c-1"})
	msg := client.next()
	assert.Equal(t, "cancelled", msg.Type)
	assert.Equal(t, "c-1", msg.ConversationID)
}

// TestServeConnection_UnknownTypeAndBadJSONAreAnsweredOnTheSocket covers the
// read loop's own replies while no turn runs.
func TestServeConnection_UnknownTypeAndBadJSONAreAnsweredOnTheSocket(t *testing.T) {
	h, _, chatCtx := newSeededChatHandler(t, newFakeProvider("p"))
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))

	require.NoError(t, connWrite(client.conn, []byte("{not json")))
	assert.Equal(t, "INVALID_MESSAGE", client.next().Code)

	client.send(ClientMessage{Type: "nope", ConversationID: "c-1"})
	msg := client.next()
	assert.Equal(t, "UNKNOWN_TYPE", msg.Code)
	assert.Equal(t, "c-1", msg.ConversationID)
}

// TestConfirmations_AnsweredByRequestID covers the registry the read loop
// delivers confirm messages through.
func TestConfirmations_AnsweredByRequestID(t *testing.T) {
	chatCtx := &ChatContext{}

	approved := chatCtx.askConfirmation("q1")
	assert.False(t, chatCtx.answerConfirmation("unknown", true), "no question has that id")
	assert.True(t, chatCtx.answerConfirmation("q1", true))
	assert.Equal(t, true, <-approved)
	assert.False(t, chatCtx.answerConfirmation("q1", false), "a question is answered once")

	declined := chatCtx.askConfirmation("q2")
	chatCtx.closeConfirmation("q2") // the turn ended first
	assert.False(t, chatCtx.answerConfirmation("q2", true), "a closed question cannot be answered")
	select {
	case <-declined:
		t.Fatal("a closed question delivers no answer")
	default:
	}
}

// TestHandleConfirm_RejectsIncompleteAnswers covers a confirm message that
// names no question or gives no answer.
func TestHandleConfirm_RejectsIncompleteAnswers(t *testing.T) {
	h := &ChatHandler{}
	client := dialChatClient(t, startChatSocket(t, h))

	no := false
	client.send(ClientMessage{Type: "confirm", ConversationID: "c-1", Approve: &no})
	assert.Equal(t, "INVALID_CONFIRMATION", client.next().Code)
	client.send(ClientMessage{Type: "confirm", ConversationID: "c-1", ConfirmationID: "q1"})
	assert.Equal(t, "INVALID_CONFIRMATION", client.next().Code)
}

func firstKey(m map[string]*ConversationState) string {
	for k := range m {
		return k
	}
	return ""
}

// contents joins the deltas of the content events.
func contents(events []ServerMessage) []string {
	var out []string
	for _, e := range events {
		if e.Type == "content" {
			out = append(out, e.Delta)
		}
	}
	return out
}

func types(events []ServerMessage) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Type
	}
	return out
}

// TestServeConnection_APanickingTurnIsReportedAndTheConnectionSurvives
// covers the guard around the turn. It runs on its own goroutine, where a
// panic would have taken the server down.
func TestServeConnection_APanickingTurnIsReportedAndTheConnectionSurvives(t *testing.T) {
	provider := newFakeProvider("p")
	var calls atomic.Int32
	provider.chatWithContext = func(_ context.Context, req *ChatRequest) (*ChatResponse, error) {
		if calls.Add(1) == 1 {
			panic("a bug in some chatbot configuration")
		}
		if isRoutingCall(req) {
			return routingResponse("chat"), nil
		}
		return newSimpleResponse("still here"), nil
	}
	h, _, chatCtx := newSeededChatHandler(t, provider)
	client := dialChatClient(t, serveSeeded(t, h, chatCtx))
	conversationID := firstKey(chatCtx.Conversations)

	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "hi"})
	failed, _ := client.until("error", "done", "cancelled")
	assert.Equal(t, "error", failed.Type)
	assert.Equal(t, "INTERNAL_ERROR", failed.Code)
	assert.Equal(t, conversationID, failed.ConversationID)

	client.send(ClientMessage{Type: "message", ConversationID: conversationID, Content: "and now?"})
	done, events := client.until("done", "error")
	assert.Equal(t, "done", done.Type)
	assert.Equal(t, []string{"still here"}, contents(events))
}
