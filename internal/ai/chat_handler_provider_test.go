package ai

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProviderLoader is an in-memory providerLoader that counts reads.
type fakeProviderLoader struct {
	providers map[string]*ProviderRecord
	// defaultID is the provider GetDefaultProvider returns; "" for none.
	defaultID string
	reads     []string
	err       error
}

func (f *fakeProviderLoader) GetProvider(_ context.Context, id string) (*ProviderRecord, error) {
	f.reads = append(f.reads, "get:"+id)
	if f.err != nil {
		return nil, f.err
	}
	return f.providers[id], nil
}

func (f *fakeProviderLoader) GetDefaultProvider(context.Context) (*ProviderRecord, error) {
	f.reads = append(f.reads, "default")
	if f.err != nil {
		return nil, f.err
	}
	return f.providers[f.defaultID], nil
}

func (f *fakeProviderLoader) ListProviders(context.Context, bool) ([]*ProviderRecord, error) {
	f.reads = append(f.reads, "list")
	var all []*ProviderRecord
	for _, p := range f.providers {
		if p.Enabled {
			all = append(all, p)
		}
	}
	return all, nil
}

func providerRecordForTest(id, name string) *ProviderRecord {
	return &ProviderRecord{
		ID:           id,
		Name:         name,
		ProviderType: "openai",
		Enabled:      true,
		Config:       map[string]string{"api_key": "test-key", "model": name + "-model"},
	}
}

// TestResolveProvider_UnpinnedChatbotGetsTheDefault covers the chatbot
// without a provider of its own. The default used to be "the first cached
// provider", so once any chatbot-specific provider had been loaded, every
// other chatbot on the instance ran on it and the configured default was
// never read.
func TestResolveProvider_UnpinnedChatbotGetsTheDefault(t *testing.T) {
	load := &fakeProviderLoader{
		providers: map[string]*ProviderRecord{
			"pinned":  providerRecordForTest("pinned", "other-model"),
			"default": providerRecordForTest("default", "default-model"),
		},
		defaultID: "default",
	}
	h := &ChatHandler{}
	pinned := "pinned"
	ctx := context.Background()

	// Another chatbot's provider gets cached first.
	first, err := h.resolveProvider(ctx, &Chatbot{Name: "pinned-bot", ProviderID: &pinned}, load)
	require.NoError(t, err)
	require.Equal(t, "other-model", first.Name())

	for i := 0; i < 3; i++ {
		got, err := h.resolveProvider(ctx, &Chatbot{Name: "unpinned-bot"}, load)
		require.NoError(t, err)
		assert.Equal(t, "default-model", got.Name(), "turn %d must run on the default provider", i+1)
	}
}

// TestDefaultProvider_ResolvedOnceThenCached checks that the default is read
// from storage once per invalidation and served from the cache in between.
func TestDefaultProvider_ResolvedOnceThenCached(t *testing.T) {
	load := &fakeProviderLoader{
		providers: map[string]*ProviderRecord{"a": providerRecordForTest("a", "model-a")},
		defaultID: "a",
	}
	h := &ChatHandler{}
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		_, err := h.resolveProvider(ctx, &Chatbot{Name: "bot"}, load)
		require.NoError(t, err)
	}
	assert.Equal(t, []string{"default"}, load.reads)

	// Making another provider the default invalidates only that provider.
	h.InvalidateProvider("b")
	load.providers["b"] = providerRecordForTest("b", "model-b")
	load.defaultID = "b"

	got, err := h.resolveProvider(ctx, &Chatbot{Name: "bot"}, load)
	require.NoError(t, err)
	assert.Equal(t, "model-b", got.Name(), "a default switch must take effect without a restart")
	assert.Equal(t, []string{"default", "default"}, load.reads)
}

// TestDefaultProvider_SingleEnabledProviderIsTheFallback covers an instance
// with no default flagged but exactly one enabled provider.
func TestDefaultProvider_SingleEnabledProviderIsTheFallback(t *testing.T) {
	load := &fakeProviderLoader{
		providers: map[string]*ProviderRecord{"only": providerRecordForTest("only", "only-model")},
	}
	h := &ChatHandler{}

	got, err := h.resolveProvider(context.Background(), &Chatbot{Name: "bot"}, load)
	require.NoError(t, err)
	assert.Equal(t, "only-model", got.Name())
}

// TestDefaultProvider_NoneConfigured covers an instance without any usable
// provider: the error says so, and nothing is cached.
func TestDefaultProvider_NoneConfigured(t *testing.T) {
	h := &ChatHandler{}

	_, err := h.resolveProvider(context.Background(), &Chatbot{Name: "bot"}, &fakeProviderLoader{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no default AI provider configured")
	assert.Empty(t, h.providers)
}

// TestResolveProvider_PinnedProviderUnavailableFallsBackToDefault covers the
// three ways a pinned provider can be unusable.
func TestResolveProvider_PinnedProviderUnavailableFallsBackToDefault(t *testing.T) {
	disabled := providerRecordForTest("off", "off-model")
	disabled.Enabled = false

	cases := []struct {
		name    string
		load    *fakeProviderLoader
		pinned  string
		wantErr string
	}{
		{name: "deleted", pinned: "gone", load: &fakeProviderLoader{
			providers: map[string]*ProviderRecord{"default": providerRecordForTest("default", "default-model")},
			defaultID: "default",
		}},
		{name: "disabled", pinned: "off", load: &fakeProviderLoader{
			providers: map[string]*ProviderRecord{"off": disabled, "default": providerRecordForTest("default", "default-model")},
			defaultID: "default",
		}},
		{name: "storage error", pinned: "default", wantErr: "boom", load: &fakeProviderLoader{
			providers: map[string]*ProviderRecord{"default": providerRecordForTest("default", "default-model")},
			defaultID: "default",
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.wantErr != "" {
				tc.load.err = errors.New(tc.wantErr)
			}
			h := &ChatHandler{}
			pinned := tc.pinned
			got, err := h.resolveProvider(context.Background(), &Chatbot{Name: "bot", ProviderID: &pinned}, tc.load)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "default-model", got.Name())
		})
	}
}
