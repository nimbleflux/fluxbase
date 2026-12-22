package ai

import (
	"context"
	"fmt"

	"github.com/rs/zerolog/log"
)

// providerLoader is the storage read side of provider resolution. *Storage
// satisfies it; tests pass a fake so resolution can be checked without a
// database.
type providerLoader interface {
	GetProvider(ctx context.Context, id string) (*ProviderRecord, error)
	GetDefaultProvider(ctx context.Context) (*ProviderRecord, error)
	ListProviders(ctx context.Context, enabledOnly bool) ([]*ProviderRecord, error)
}

// getProvider returns the provider a chatbot's turn runs on: the provider
// pinned on the chatbot, else the instance default. Instances are cached by
// id so API keys and HTTP clients are not rebuilt per turn.
func (h *ChatHandler) getProvider(ctx context.Context, chatbot *Chatbot) (Provider, error) {
	return h.resolveProvider(ctx, chatbot, h.storage)
}

// resolveProvider is getProvider against an explicit loader.
func (h *ChatHandler) resolveProvider(ctx context.Context, chatbot *Chatbot, load providerLoader) (Provider, error) {
	// Check if chatbot has a specific provider configured
	if chatbot != nil && chatbot.ProviderID != nil && *chatbot.ProviderID != "" {
		providerID := *chatbot.ProviderID

		// Check cache first
		h.providersMu.RLock()
		provider, ok := h.providers[providerID]
		h.providersMu.RUnlock()
		if ok {
			return provider, nil
		}

		// Load chatbot-specific provider from database
		providerRecord, err := load.GetProvider(ctx, providerID)
		switch {
		case err != nil:
			log.Warn().
				Err(err).
				Str("chatbot", chatbot.Name).
				Str("provider_id", providerID).
				Msg("Failed to get chatbot's configured provider, falling back to default")
		case providerRecord == nil:
			log.Warn().
				Str("chatbot", chatbot.Name).
				Str("provider_id", providerID).
				Msg("Chatbot's configured provider not found, falling back to default")
		case !providerRecord.Enabled:
			log.Warn().
				Str("chatbot", chatbot.Name).
				Str("provider_id", providerID).
				Str("provider_name", providerRecord.Name).
				Msg("Chatbot's configured provider is disabled, falling back to default")
		default:
			// Create and cache the chatbot-specific provider
			return h.createAndCacheProvider(providerRecord)
		}
		// Fall through to default provider logic if chatbot's provider is unavailable
	}

	return h.defaultProvider(ctx, load)
}

// defaultProvider returns the instance's default provider, from the cache
// when it was resolved before.
//
// The cache is keyed by the default's own id, never by "whatever provider
// happens to be cached": providers pinned to other chatbots live in the same
// map, and the first one to get cached would otherwise serve every chatbot
// that has no provider of its own.
func (h *ChatHandler) defaultProvider(ctx context.Context, load providerLoader) (Provider, error) {
	h.providersMu.RLock()
	cached := h.providers[h.defaultProviderID]
	h.providersMu.RUnlock()
	if cached != nil {
		return cached, nil
	}

	providerRecord, err := load.GetDefaultProvider(ctx)
	if err != nil {
		return nil, err
	}

	if providerRecord == nil {
		// Fallback: if there's only one enabled provider, use it
		allProviders, listErr := load.ListProviders(ctx, true)
		if listErr == nil && len(allProviders) == 1 {
			providerRecord = allProviders[0]
			log.Info().Str("provider", providerRecord.Name).Msg("Using only available provider as default")
		} else {
			return nil, fmt.Errorf("no default AI provider configured")
		}
	}

	provider, err := h.createAndCacheProvider(providerRecord)
	if err != nil {
		return nil, err
	}
	h.providersMu.Lock()
	h.defaultProviderID = providerRecord.ID
	h.providersMu.Unlock()
	return provider, nil
}

// createAndCacheProvider creates a provider from a record and caches it
func (h *ChatHandler) createAndCacheProvider(providerRecord *ProviderRecord) (Provider, error) {
	providerConfig := ProviderConfig{
		Name:        providerRecord.Name,
		DisplayName: providerRecord.DisplayName,
		Type:        ProviderType(providerRecord.ProviderType),
		Config:      providerRecord.Config,
	}

	if providerRecord.Config != nil {
		if model, ok := providerRecord.Config["model"]; ok {
			providerConfig.Model = model
		}
	}

	provider, err := NewProvider(providerConfig)
	if err != nil {
		return nil, err
	}

	// Cache provider by ID
	h.providersMu.Lock()
	if h.providers == nil {
		h.providers = make(map[string]Provider)
	}
	h.providers[providerRecord.ID] = provider
	h.providersMu.Unlock()

	return provider, nil
}
