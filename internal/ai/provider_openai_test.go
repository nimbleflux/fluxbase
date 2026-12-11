package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewOpenAIProviderInternal(t *testing.T) {
	t.Run("creates provider with default base URL", func(t *testing.T) {
		config := OpenAIConfig{
			APIKey: "test-key",
			Model:  "gpt-4",
		}

		provider, err := newOpenAIProviderInternal("openai-test", config)
		require.NoError(t, err)
		assert.NotNil(t, provider)
		assert.Equal(t, "openai-test", provider.name)
		assert.Equal(t, defaultOpenAIBaseURL, provider.config.BaseURL)
	})

	t.Run("uses custom base URL", func(t *testing.T) {
		config := OpenAIConfig{
			APIKey:  "test-key",
			Model:   "gpt-4",
			BaseURL: "https://custom.api.com/",
		}

		provider, err := newOpenAIProviderInternal("custom", config)
		require.NoError(t, err)
		assert.Equal(t, "https://custom.api.com", provider.config.BaseURL)
	})
}

func TestOpenAIProvider_Name(t *testing.T) {
	provider := &openAIProvider{name: "my-openai-provider"}
	assert.Equal(t, "my-openai-provider", provider.Name())
}

func TestOpenAIProvider_Type(t *testing.T) {
	provider := &openAIProvider{}
	assert.Equal(t, ProviderTypeOpenAI, provider.Type())
}

func TestOpenAIProvider_ValidateConfig(t *testing.T) {
	tests := []struct {
		name        string
		config      OpenAIConfig
		expectError bool
		errorMsg    string
	}{
		{
			name: "valid config",
			config: OpenAIConfig{
				APIKey: "key",
				Model:  "gpt-4",
			},
			expectError: false,
		},
		{
			name: "missing API key",
			config: OpenAIConfig{
				Model: "gpt-4",
			},
			expectError: true,
			errorMsg:    "api_key is required",
		},
		{
			name: "missing model",
			config: OpenAIConfig{
				APIKey: "key",
			},
			expectError: true,
			errorMsg:    "model is required",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := &openAIProvider{config: tt.config}
			err := provider.ValidateConfig()
			if tt.expectError {
				assert.Error(t, err)
				assert.Contains(t, err.Error(), tt.errorMsg)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestOpenAIProvider_Close(t *testing.T) {
	provider := &openAIProvider{
		httpClient: &http.Client{},
	}
	err := provider.Close()
	assert.NoError(t, err)
}

func TestOpenAIProvider_Chat(t *testing.T) {
	t.Run("successful chat request", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "POST", r.Method)
			assert.Equal(t, "/chat/completions", r.URL.Path)
			assert.Equal(t, "Bearer test-api-key", r.Header.Get("Authorization"))

			response := openAIResponse{
				ID:    "chatcmpl-456",
				Model: "gpt-4",
				Choices: []openAIChoice{
					{
						Index: 0,
						Message: openAIMessage{
							Role:    "assistant",
							Content: "Hi there!",
						},
						FinishReason: "stop",
					},
				},
				Usage: &openAIUsage{
					PromptTokens:     5,
					CompletionTokens: 3,
					TotalTokens:      8,
				},
			}
			w.Header().Set("Content-Type", "application/json")
			err := json.NewEncoder(w).Encode(response)
			require.NoError(t, err)
		}))
		defer server.Close()

		provider := &openAIProvider{
			name: "test-openai",
			config: OpenAIConfig{
				APIKey:  "test-api-key",
				Model:   "gpt-4",
				BaseURL: server.URL,
			},
			httpClient: server.Client(),
		}

		req := &ChatRequest{
			Messages: []Message{
				{Role: RoleUser, Content: "Hi"},
			},
		}

		resp, err := provider.Chat(context.Background(), req)
		require.NoError(t, err)
		assert.Equal(t, "chatcmpl-456", resp.ID)
		assert.Equal(t, "Hi there!", resp.Choices[0].Message.Content)
	})

	t.Run("includes organization header when set", func(t *testing.T) {
		var receivedOrgHeader string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedOrgHeader = r.Header.Get("OpenAI-Organization")
			response := openAIResponse{
				Choices: []openAIChoice{{Message: openAIMessage{Role: "assistant"}}},
			}
			err := json.NewEncoder(w).Encode(response)
			require.NoError(t, err)
		}))
		defer server.Close()

		provider := &openAIProvider{
			config: OpenAIConfig{
				APIKey:         "key",
				Model:          "gpt-4",
				BaseURL:        server.URL,
				OrganizationID: "org-abc123",
			},
			httpClient: server.Client(),
		}

		req := &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "Hi"}}}
		_, err := provider.Chat(context.Background(), req)
		require.NoError(t, err)
		assert.Equal(t, "org-abc123", receivedOrgHeader)
	})

	t.Run("handles API error", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			response := openAIResponse{
				Error: &openAIError{
					Message: "Rate limit exceeded",
					Type:    "rate_limit_error",
					Code:    "rate_limit_exceeded",
				},
			}
			err := json.NewEncoder(w).Encode(response)
			require.NoError(t, err)
		}))
		defer server.Close()

		provider := &openAIProvider{
			config: OpenAIConfig{
				APIKey:  "key",
				Model:   "gpt-4",
				BaseURL: server.URL,
			},
			httpClient: server.Client(),
		}

		req := &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "Hi"}}}
		_, err := provider.Chat(context.Background(), req)
		assert.Error(t, err)
		assert.Contains(t, err.Error(), "Rate limit exceeded")
	})
}

func TestOpenAIProvider_BuildRequest(t *testing.T) {
	provider := &openAIProvider{
		config: OpenAIConfig{Model: "gpt-4"},
	}

	t.Run("uses request model over config model", func(t *testing.T) {
		req := &ChatRequest{
			Model:    "gpt-3.5-turbo",
			Messages: []Message{{Role: RoleUser, Content: "Hi"}},
		}

		openaiReq := provider.buildRequest(req)
		assert.Equal(t, "gpt-3.5-turbo", openaiReq.Model)
	})

	t.Run("falls back to config model", func(t *testing.T) {
		req := &ChatRequest{
			Messages: []Message{{Role: RoleUser, Content: "Hi"}},
		}

		openaiReq := provider.buildRequest(req)
		assert.Equal(t, "gpt-4", openaiReq.Model)
	})

	t.Run("converts all message fields", func(t *testing.T) {
		req := &ChatRequest{
			Messages: []Message{
				{Role: RoleSystem, Content: "System prompt"},
				{Role: RoleUser, Content: "User message"},
				{Role: RoleTool, Content: "Tool result", ToolCallID: "call_123", Name: "search"},
			},
		}

		openaiReq := provider.buildRequest(req)
		assert.Len(t, openaiReq.Messages, 3)
		assert.Equal(t, "tool", openaiReq.Messages[2].Role)
		assert.Equal(t, "call_123", openaiReq.Messages[2].ToolCallID)
		assert.Equal(t, "search", openaiReq.Messages[2].Name)
	})

	t.Run("sets parallel tool calls for tools", func(t *testing.T) {
		req := &ChatRequest{
			Messages: []Message{{Role: RoleUser, Content: "Hi"}},
			Tools: []Tool{
				{Type: "function", Function: ToolFunction{Name: "test"}},
			},
		}

		openaiReq := provider.buildRequest(req)
		assert.NotNil(t, openaiReq.ParallelToolCalls)
		assert.True(t, *openaiReq.ParallelToolCalls)
	})

	t.Run("does not set parallel tool calls without tools", func(t *testing.T) {
		req := &ChatRequest{
			Messages: []Message{{Role: RoleUser, Content: "Hi"}},
		}

		openaiReq := provider.buildRequest(req)
		assert.Nil(t, openaiReq.ParallelToolCalls)
	})
}

func TestOpenAIProvider_ConvertResponse(t *testing.T) {
	provider := &openAIProvider{}

	t.Run("converts response without usage", func(t *testing.T) {
		openaiResp := &openAIResponse{
			ID:    "resp-789",
			Model: "gpt-4",
			Choices: []openAIChoice{
				{
					Index:        0,
					Message:      openAIMessage{Role: "assistant", Content: "Response"},
					FinishReason: "stop",
				},
			},
			Usage: nil,
		}

		resp := provider.convertResponse(openaiResp)
		assert.Equal(t, "resp-789", resp.ID)
		assert.Nil(t, resp.Usage)
	})
}

func TestOpenAIRequest_Struct(t *testing.T) {
	t.Run("marshals all fields", func(t *testing.T) {
		parallel := true
		req := openAIRequest{
			Model: "gpt-4",
			Messages: []openAIMessage{
				{Role: "user", Content: "Hello"},
			},
			Tools: []openAITool{
				{Type: "function", Function: openAIToolFunc{Name: "test", Description: "Test func"}},
			},
			MaxTokens:         100,
			Temperature:       0.7,
			Stream:            true,
			StreamOptions:     &openAIStreamOptions{IncludeUsage: true},
			ToolChoice:        "auto",
			ParallelToolCalls: &parallel,
		}

		data, err := json.Marshal(req)
		require.NoError(t, err)
		assert.Contains(t, string(data), `"model":"gpt-4"`)
		assert.Contains(t, string(data), `"parallel_tool_calls":true`)
	})
}

func TestOpenAIMessage_Struct(t *testing.T) {
	t.Run("marshals tool call message", func(t *testing.T) {
		msg := openAIMessage{
			Role: "assistant",
			ToolCalls: []openAIToolCall{
				{
					Index: 0,
					ID:    "call_1",
					Type:  "function",
					Function: openAIFunctionCall{
						Name:      "search",
						Arguments: `{"query": "test"}`,
					},
				},
			},
		}

		data, err := json.Marshal(msg)
		require.NoError(t, err)
		assert.Contains(t, string(data), `"tool_calls"`)
		assert.Contains(t, string(data), `"call_1"`)
	})
}

func TestOpenAIResponse_Struct(t *testing.T) {
	t.Run("unmarshals complete response", func(t *testing.T) {
		jsonData := `{
			"id": "chatcmpl-123",
			"object": "chat.completion",
			"created": 1677652288,
			"model": "gpt-4",
			"choices": [{
				"index": 0,
				"message": {"role": "assistant", "content": "Hello!"},
				"finish_reason": "stop"
			}],
			"usage": {
				"prompt_tokens": 10,
				"completion_tokens": 5,
				"total_tokens": 15
			}
		}`

		var resp openAIResponse
		err := json.Unmarshal([]byte(jsonData), &resp)
		require.NoError(t, err)
		assert.Equal(t, "chatcmpl-123", resp.ID)
		assert.Equal(t, "chat.completion", resp.Object)
		assert.Equal(t, int64(1677652288), resp.Created)
		assert.Len(t, resp.Choices, 1)
		assert.Equal(t, 15, resp.Usage.TotalTokens)
	})
}

func TestOpenAIStreamChunk_Struct(t *testing.T) {
	t.Run("unmarshals streaming chunk", func(t *testing.T) {
		jsonData := `{
			"id": "chatcmpl-123",
			"object": "chat.completion.chunk",
			"created": 1677652288,
			"model": "gpt-4",
			"choices": [{
				"index": 0,
				"delta": {"content": "Hello"},
				"finish_reason": null
			}]
		}`

		var chunk openAIStreamChunk
		err := json.Unmarshal([]byte(jsonData), &chunk)
		require.NoError(t, err)
		assert.Equal(t, "chatcmpl-123", chunk.ID)
		assert.Equal(t, "Hello", chunk.Choices[0].Delta.Content)
	})
}

func TestOpenAIError_Struct(t *testing.T) {
	t.Run("unmarshals error response", func(t *testing.T) {
		jsonData := `{
			"error": {
				"message": "Invalid API key",
				"type": "invalid_request_error",
				"code": "invalid_api_key"
			}
		}`

		var resp openAIResponse
		err := json.Unmarshal([]byte(jsonData), &resp)
		require.NoError(t, err)
		assert.NotNil(t, resp.Error)
		assert.Equal(t, "Invalid API key", resp.Error.Message)
		assert.Equal(t, "invalid_request_error", resp.Error.Type)
		assert.Equal(t, "invalid_api_key", resp.Error.Code)
	})
}

func TestOpenAIProvider_ReasoningEffort(t *testing.T) {
	req := &ChatRequest{
		Messages:    []Message{{Role: RoleUser, Content: "Hi"}},
		Temperature: 0.7,
	}

	t.Run("is sent when configured", func(t *testing.T) {
		provider := &openAIProvider{config: OpenAIConfig{Model: "gpt-6.1-terra", ReasoningEffort: "none"}}
		data, err := json.Marshal(provider.buildRequest(req))
		require.NoError(t, err)
		assert.Contains(t, string(data), `"reasoning_effort":"none"`)
	})

	t.Run("is omitted when not configured", func(t *testing.T) {
		provider := &openAIProvider{config: OpenAIConfig{Model: "gpt-6.1-terra"}}
		data, err := json.Marshal(provider.buildRequest(req))
		require.NoError(t, err)
		assert.NotContains(t, string(data), "reasoning_effort")
	})

	t.Run("is read from the provider config and tidied", func(t *testing.T) {
		provider, err := NewOpenAIProvider(ProviderConfig{
			Name:  "openai-main",
			Type:  ProviderTypeOpenAI,
			Model: "gpt-6.1-terra",
			Config: map[string]string{
				"api_key":          "test-key",
				"reasoning_effort": " Low ",
			},
		})
		require.NoError(t, err)
		openai, ok := provider.(*openAIProvider)
		require.True(t, ok)
		assert.Equal(t, "low", openai.config.ReasoningEffort)
	})

	t.Run("a GPT-6 request carries neither temperature nor the legacy token limit", func(t *testing.T) {
		provider := &openAIProvider{config: OpenAIConfig{Model: "gpt-6.2-sol"}}
		req := &ChatRequest{
			Messages:  []Message{{Role: RoleUser, Content: "Hi"}},
			MaxTokens: 4096,
		}
		data, err := json.Marshal(provider.buildRequest(req))
		require.NoError(t, err)
		assert.NotContains(t, string(data), "temperature")
		assert.Contains(t, string(data), `"max_completion_tokens":4096`)
	})
}

func TestSupportsTemperature(t *testing.T) {
	cases := []struct {
		model     string
		supported bool
	}{
		{"gpt-4o", true},
		{"gpt-4.1", true},
		{"chatgpt-4o-latest", true},
		{"claude-sonnet-4-5", true},
		{"o3-mini", false},
		{"gpt-5", false},
		{"gpt-5.1-codex", false},
		{"gpt-6-astra", false},
		{"GPT-6.2-Sol", false},
	}
	for _, tc := range cases {
		t.Run(tc.model, func(t *testing.T) {
			assert.Equal(t, tc.supported, supportsTemperature(tc.model))
		})
	}
}

func TestOpenAIProvider_ReasoningEffortDefault(t *testing.T) {
	tools := []Tool{{
		Type:     "function",
		Function: ToolFunction{Name: "lookup", Description: "d", Parameters: map[string]interface{}{}},
	}}
	cases := []struct {
		name     string
		model    string
		effort   string
		hasTools bool
		want     string
		baseURL  string // empty is OpenAI's own API
	}{
		{"gpt-6 with tools and no configured effort defaults to none", "gpt-6.1-terra", "", true, "none", ""},
		{"a bare GPT-6 generation also defaults", "gpt-6", "", true, "none", ""},
		{"mixed case is still detected", "GPT-6.2-Sol", "", true, "none", ""},
		{"an explicit effort wins over the default", "gpt-6.2-sol", "high", true, "high", ""},
		{"GPT-5 keeps its default with tools", "gpt-5.2", "", true, "", ""},
		{"GPT-6 without tools keeps its default", "gpt-6-astra", "", false, "", ""},
		{"a non-GPT model is untouched", "gpt-4o", "", true, "", ""},
		{"the default is recognised on OpenAI's own address", "gpt-6.1-terra", "", true, "none", "https://api.openai.com/v1"},
		{"a custom base URL gets no default", "gpt-6.1-terra", "", true, "", "https://gateway.example/v1"},
		{"a custom base URL still sends a configured effort", "gpt-6.1-terra", "low", true, "low", "https://gateway.example/v1"},
		{"a host that merely contains OpenAI's is not OpenAI", "gpt-6.1-terra", "", true, "", "https://api.openai.com.example.net/v1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			provider := &openAIProvider{config: OpenAIConfig{Model: tc.model, ReasoningEffort: tc.effort, BaseURL: tc.baseURL}}
			req := &ChatRequest{Messages: []Message{{Role: RoleUser, Content: "Hi"}}}
			if tc.hasTools {
				req.Tools = tools
			}
			data, err := json.Marshal(provider.buildRequest(req))
			require.NoError(t, err)
			if tc.want == "" {
				assert.NotContains(t, string(data), "reasoning_effort")
			} else {
				assert.Contains(t, string(data), `"reasoning_effort":"`+tc.want+`"`)
			}
		})
	}
}

// The refusal a reasoning-by-default model returns for function tools with a
// reasoning_effort other than none on Chat Completions — the production
// error shape from 2026-12-11.
const reasoningEffortRefusal = `{"error":{"message":"Function tools with reasoning_effort are not supported for gpt-6.2-sol in /v1/chat/completions. To use function tools, use /v1/responses or set reasoning_effort to 'none'.","type":"invalid_request_error","param":"reasoning_effort","code":null}}`

func reasoningEffortTools() []Tool {
	return []Tool{{
		Type:     "function",
		Function: ToolFunction{Name: "lookup", Description: "d", Parameters: map[string]interface{}{}},
	}}
}

func TestOpenAIProvider_ReasoningEffortRetry(t *testing.T) {
	// refusalServer answers the first request with the tools-vs-reasoning
	// refusal and records every request body; later requests get `second`.
	refusalServer := func(t *testing.T, bodies *[]string, second func(w http.ResponseWriter)) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			*bodies = append(*bodies, string(body))
			if len(*bodies) == 1 {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(reasoningEffortRefusal))
				return
			}
			second(w)
		}))
	}
	completion := func(w http.ResponseWriter) {
		response := openAIResponse{
			ID:    "chatcmpl-retry",
			Model: "gpt-6.2-sol",
			Choices: []openAIChoice{{
				Index:        0,
				Message:      openAIMessage{Role: "assistant", Content: "ok"},
				FinishReason: "stop",
			}},
			Usage: &openAIUsage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2},
		}
		w.Header().Set("Content-Type", "application/json")
		require.NoError(t, json.NewEncoder(w).Encode(response))
	}
	newProvider := func(baseURL string) *openAIProvider {
		return &openAIProvider{
			config:     OpenAIConfig{APIKey: "k", Model: "gpt-6.2-sol", BaseURL: baseURL, ReasoningEffort: "high"},
			httpClient: &http.Client{},
		}
	}
	req := &ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "Hi"}},
		Tools:    reasoningEffortTools(),
	}

	t.Run("an explicit effort the model refuses is retried once with none", func(t *testing.T) {
		var bodies []string
		server := refusalServer(t, &bodies, completion)
		defer server.Close()
		resp, err := newProvider(server.URL).Chat(context.Background(), req)
		require.NoError(t, err)
		assert.Equal(t, "ok", resp.Choices[0].Message.Content)
		require.Len(t, bodies, 2)
		assert.Contains(t, bodies[1], `"reasoning_effort":"none"`)
	})

	t.Run("no retry when the effort is already none", func(t *testing.T) {
		var bodies []string
		server := refusalServer(t, &bodies, completion)
		defer server.Close()
		p := newProvider(server.URL)
		p.config.ReasoningEffort = "none"
		_, err := p.Chat(context.Background(), req)
		require.Error(t, err)
		assert.Len(t, bodies, 1)
	})

	t.Run("no retry for a different invalid_request_error param", func(t *testing.T) {
		var bodies []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(body))
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"bad","type":"invalid_request_error","param":"messages","code":null}}`))
		}))
		defer server.Close()
		_, err := newProvider(server.URL).Chat(context.Background(), req)
		require.Error(t, err)
		assert.Len(t, bodies, 1)
	})
}

func TestOpenAIProvider_ChatStream_ReasoningEffortRetry(t *testing.T) {
	var bodies []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		if len(bodies) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(reasoningEffortRefusal))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()

	provider := &openAIProvider{
		config:     OpenAIConfig{APIKey: "k", Model: "gpt-6.2-sol", BaseURL: server.URL, ReasoningEffort: "medium"},
		httpClient: &http.Client{},
	}
	var events []string
	err := provider.ChatStream(context.Background(), &ChatRequest{
		Messages: []Message{{Role: RoleUser, Content: "Hi"}},
		Tools:    reasoningEffortTools(),
	}, func(ev StreamEvent) error {
		events = append(events, ev.Type+":"+ev.Delta)
		return nil
	})
	require.NoError(t, err)
	// content delta, then the done event [DONE] produces
	require.Len(t, events, 2)
	assert.Equal(t, "content:ok", events[0])
	assert.Equal(t, "done:", events[1])
	require.Len(t, bodies, 2)
	assert.Contains(t, bodies[1], `"reasoning_effort":"none"`)
}

// A retry the model refuses as well must not read like a first attempt, on
// either path of either provider.
func TestProvider_ReasoningEffortRetry_RefusedTwice(t *testing.T) {
	refusesAlways := func(bodies *[]string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			*bodies = append(*bodies, string(body))
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(reasoningEffortRefusal))
		}))
	}
	openAI := func(baseURL string) Provider {
		return &openAIProvider{
			config:     OpenAIConfig{APIKey: "k", Model: "gpt-6.2-sol", BaseURL: baseURL, ReasoningEffort: "high"},
			httpClient: &http.Client{},
		}
	}
	azure := func(baseURL string) Provider {
		return &azureProvider{
			config: AzureConfig{
				APIKey:          "k",
				Endpoint:        baseURL,
				DeploymentName:  "gpt-6.2-sol",
				APIVersion:      "2024-10-21",
				ReasoningEffort: "high",
			},
			httpClient: &http.Client{},
		}
	}
	chat := func(ctx context.Context, p Provider, req *ChatRequest) error {
		_, err := p.Chat(ctx, req)
		return err
	}
	chatStream := func(ctx context.Context, p Provider, req *ChatRequest) error {
		return p.ChatStream(ctx, req, func(StreamEvent) error { return nil })
	}
	cases := []struct {
		name     string
		provider func(baseURL string) Provider
		call     func(ctx context.Context, p Provider, req *ChatRequest) error
	}{
		{"OpenAI Chat", openAI, chat},
		{"OpenAI ChatStream", openAI, chatStream},
		{"Azure Chat", azure, chat},
		{"Azure ChatStream", azure, chatStream},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var bodies []string
			server := refusesAlways(&bodies)
			defer server.Close()

			err := tc.call(context.Background(), tc.provider(server.URL), &ChatRequest{
				Messages: []Message{{Role: RoleUser, Content: "Hi"}},
				Tools:    reasoningEffortTools(),
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "after retry with reasoning_effort=none")
			require.Len(t, bodies, 2)
			assert.Contains(t, bodies[1], `"reasoning_effort":"none"`)
		})
	}
}
