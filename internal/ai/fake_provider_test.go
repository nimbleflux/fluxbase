package ai

import (
	"context"
	"fmt"
	"sync"
)

// fakeProvider is a test Provider that returns canned responses. It is
// defined here (in the ai package) so all *_test.go files in this package
// can use it without re-declaring.
type fakeProvider struct {
	name      string
	mu        sync.Mutex
	responses []*ChatResponse
	errors    []error
	calls     int
	streamFn  func(callback StreamCallback) error
	chatFn    func(req *ChatRequest) (*ChatResponse, error)
	// chatWithContext replaces Chat entirely and sees the turn's context,
	// so a test can block a call until the turn is cancelled.
	chatWithContext func(ctx context.Context, req *ChatRequest) (*ChatResponse, error)
	// streamWithContext replaces ChatStream entirely, with the context.
	streamWithContext func(ctx context.Context, req *ChatRequest, callback StreamCallback) error
	// requests holds every request in call order, whichever method served it.
	requests []*ChatRequest
}

func newFakeProvider(name string) *fakeProvider {
	return &fakeProvider{name: name}
}

func (p *fakeProvider) Name() string          { return p.name }
func (p *fakeProvider) Type() ProviderType    { return ProviderTypeOpenAI }
func (p *fakeProvider) ValidateConfig() error { return nil }
func (p *fakeProvider) Close() error          { return nil }

// QueueResponse queues a canned response for the next Chat() call.
func (p *fakeProvider) QueueResponse(resp *ChatResponse) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.responses = append(p.responses, resp)
}

// QueueError queues an error for the next Chat() call.
func (p *fakeProvider) QueueError(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.errors = append(p.errors, err)
}

// SetChatFn overrides the default Chat() behavior with a custom function.
// Use this when the canned response queue isn't flexible enough.
func (p *fakeProvider) SetChatFn(fn func(req *ChatRequest) (*ChatResponse, error)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.chatFn = fn
}

// Calls returns the number of Chat() invocations.
func (p *fakeProvider) Calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// Chat returns the next queued response or error.
func (p *fakeProvider) Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	p.mu.Lock()
	p.calls++
	p.requests = append(p.requests, req)
	withContext, chatFn := p.chatWithContext, p.chatFn
	var nextResp *ChatResponse
	var nextErr error
	if len(p.responses) > 0 {
		nextResp = p.responses[0]
		p.responses = p.responses[1:]
	}
	if len(p.errors) > 0 {
		nextErr = p.errors[0]
		p.errors = p.errors[1:]
	}
	p.mu.Unlock()

	if withContext != nil {
		return withContext(ctx, req)
	}
	if chatFn != nil {
		return chatFn(req)
	}
	if nextErr != nil {
		return nil, nextErr
	}
	if nextResp != nil {
		return nextResp, nil
	}
	return nil, fmt.Errorf("fakeProvider: no queued response")
}

// Requests returns every request the provider received, in call order.
func (p *fakeProvider) Requests() []*ChatRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]*ChatRequest(nil), p.requests...)
}

// ChatStream serves the scripted stream. Without one, it serves the queued
// Chat response as a single delta — the way a provider's stream carries a
// short answer — so agents that stream can be tested with the same queue as
// agents that do not.
func (p *fakeProvider) ChatStream(ctx context.Context, req *ChatRequest, callback StreamCallback) error {
	p.mu.Lock()
	p.calls++
	p.requests = append(p.requests, req)
	streamCtx, streamFn, chatCtx, chatFn := p.streamWithContext, p.streamFn, p.chatWithContext, p.chatFn
	// The queue is only consumed by the fallback paths below; a scripted
	// stream serves itself.
	var nextResp *ChatResponse
	var nextErr error
	if streamCtx == nil && streamFn == nil && chatCtx == nil && chatFn == nil {
		if len(p.responses) > 0 {
			nextResp = p.responses[0]
			p.responses = p.responses[1:]
		}
		if len(p.errors) > 0 {
			nextErr = p.errors[0]
			p.errors = p.errors[1:]
		}
	}
	p.mu.Unlock()

	// A scripted stream sees the turn's context and emits its own events.
	if streamCtx != nil {
		return streamCtx(ctx, req, callback)
	}
	if streamFn != nil {
		return streamFn(callback)
	}
	// Otherwise the scripted Chat hook or queue is replayed as one delta.
	if chatCtx != nil {
		resp, err := chatCtx(ctx, req)
		if err != nil {
			return err
		}
		if resp == nil {
			return fmt.Errorf("fakeProvider: no response")
		}
		return emitWholeResponse(resp, callback)
	}
	if chatFn != nil {
		var err error
		nextResp, err = chatFn(req)
		if err != nil {
			return err
		}
		if nextResp == nil {
			return fmt.Errorf("fakeProvider: no response")
		}
		nextErr = nil
	}
	if nextErr != nil {
		return nextErr
	}
	if nextResp == nil {
		return fmt.Errorf("fakeProvider: no queued response")
	}
	return emitWholeResponse(nextResp, callback)
}

// emitWholeResponse replays a whole ChatResponse as one content delta and a
// done event.
func emitWholeResponse(resp *ChatResponse, callback StreamCallback) error {
	if err := callback(StreamEvent{Type: "content", Delta: resp.Choices[0].Message.Content}); err != nil {
		return err
	}
	done := StreamEvent{Type: "done", FinishReason: resp.Choices[0].FinishReason}
	if done.FinishReason == "" {
		done.FinishReason = "stop"
	}
	if resp.Usage != nil {
		done.Usage = resp.Usage
	}
	return callback(done)
}

// Compile-time assertion.
var _ Provider = (*fakeProvider)(nil)

// newSimpleResponse builds a ChatResponse with one text choice.
func newSimpleResponse(text string) *ChatResponse {
	return &ChatResponse{
		ID:      "resp-test",
		Model:   "test-model",
		Choices: []Choice{{Index: 0, Message: Message{Role: RoleAssistant, Content: text}, FinishReason: "stop"}},
		Usage:   &UsageStats{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
	}
}
