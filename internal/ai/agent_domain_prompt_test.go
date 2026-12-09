package ai

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/ai/integrations"
	"github.com/nimbleflux/fluxbase/internal/mcp"
)

// TestSpecialists_ReceiveTheChatbotsPrompt runs every specialist and checks
// what the model is sent. In supervisor mode a specialist used to get only
// Fluxbase's generic prompt for it, so the prompt the chatbot's author wrote
// — persona, domain rules, output format — never reached the model. It now
// travels as its own system message between that generic prompt and the
// turn's dynamic context, where it does not break the cacheable prefix.
func TestSpecialists_ReceiveTheChatbotsPrompt(t *testing.T) {
	const prompt = "You are Ferro, an assistant for a model railway club. Call members 'crew'."

	withPrompt := func(body string) string {
		return "/**\n * @fluxbase:model gpt-4\n" + body + " */\nexport default `" + prompt + "`;\n"
	}
	variants := []struct {
		name string
		code string
		// wantDomain is whether a third system message carries the prompt.
		wantDomain bool
	}{
		{name: "delivered by default", code: withPrompt(""), wantDomain: true},
		{
			name:       "author opts out",
			code:       withPrompt(" * @fluxbase:supervisor-domain-prompt false\n"),
			wantDomain: false,
		},
		{
			name:       "chatbot has no prompt",
			code:       "/**\n * @fluxbase:model gpt-4\n */\n",
			wantDomain: false,
		},
	}

	type spec struct {
		name  string
		deps  func() *AgentDeps
		agent func(*AgentDeps) Node
	}
	base := func() *AgentDeps {
		return &AgentDeps{Sender: newCaptureSender(), ConversationID: "conv-test"}
	}
	specs := []spec{
		{
			name: "sql",
			deps: func() *AgentDeps {
				d := base()
				// Required to be non-nil; never used because the fake model
				// runs no query.
				d.SQLExecutor = &Executor{}
				return d
			},
			agent: func(d *AgentDeps) Node { return NewSQLAgent(d) },
		},
		{name: "kb", deps: base, agent: func(d *AgentDeps) Node { return NewKBAgent(d) }},
		{
			name: "action",
			deps: func() *AgentDeps {
				// The action agent answers without the model when the
				// chatbot has no action tool, so give it one. The fake model
				// never calls it.
				registry := mcp.NewToolRegistry()
				registry.Register(&fakeCustomTool{name: "custom:standalone_tool"})
				d := base()
				d.MCPExecutor = NewMCPToolExecutor(registry)
				return d
			},
			agent: func(d *AgentDeps) Node { return NewActionAgent(d) },
		},
		{name: "chat", deps: base, agent: func(d *AgentDeps) Node { return NewChatAgent(d) }},
		{
			name: "web",
			deps: func() *AgentDeps {
				d := base()
				// The key comes from config, so no database is touched, and
				// the fake model never asks for a search.
				d.Integrations = integrations.NewStorage(nil, nil, &integrations.EnvConfig{TavilyAPIKey: "tvly-test"})
				return d
			},
			agent: func(d *AgentDeps) Node { return NewWebAgent(d) },
		},
	}

	for _, s := range specs {
		for _, v := range variants {
			t.Run(s.name+" / "+v.name, func(t *testing.T) {
				chatbot := &Chatbot{
					Name: "test", Model: "gpt-4", Enabled: true, Code: v.code,
					MCPTools: []string{"custom:standalone_tool"},
				}
				chatbot.PopulateDerivedFields()

				provider := newFakeProvider("test")
				var sent *ChatRequest
				provider.SetChatFn(func(req *ChatRequest) (*ChatResponse, error) {
					if sent == nil {
						sent = req
					}
					return newSimpleResponse("ok"), nil
				})

				deps := s.deps()
				deps.Chatbot = chatbot
				deps.Provider = provider
				state := NewState()
				state.SetUserMessage("who is the station master?")
				require.NoError(t, s.agent(deps).Run(context.Background(), state))
				require.NotNil(t, sent, "the specialist must call the model")

				var system []string
				for _, m := range sent.Messages {
					if m.Role == RoleSystem {
						system = append(system, m.Content)
					}
				}
				if !v.wantDomain {
					assert.Len(t, system, 2, "only the specialist prompt and the dynamic context")
					return
				}

				require.Len(t, system, 3, "specialist prompt, chatbot prompt, dynamic context")
				assert.Contains(t, system[1], prompt, "the author's prompt must reach the model")
				assert.True(t, strings.HasPrefix(system[1], domainPromptFrame),
					"the specialist must be told how to read the chatbot's prompt")
				assert.Equal(t, DomainPrompt(chatbot), system[1])
			})
		}
	}
}

func TestDomainPrompt(t *testing.T) {
	t.Run("unescapes the template literal", func(t *testing.T) {
		chatbot := &Chatbot{Code: "export default `Match \\`name\\` loosely.`;"}
		assert.Equal(t, domainPromptFrame+"Match `name` loosely.", DomainPrompt(chatbot))
	})

	t.Run("nothing to deliver", func(t *testing.T) {
		assert.Equal(t, "", DomainPrompt(&Chatbot{}))
		assert.Equal(t, "", DomainPrompt(nil))
	})
}
