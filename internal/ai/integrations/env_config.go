package integrations

import (
	"strings"
	"time"

	"github.com/google/uuid"
)

// EnvConfig holds web-search credentials loaded from YAML or env vars.
// When populated, the integrations storage injects a synthetic FROM_CONFIG
// row (read-only) so instance-level deployments work the same as
// multi-tenant dashboard deployments.
//
// Mirrors the pattern in internal/ai/provider_storage.go:buildConfigBasedProvider.
type EnvConfig struct {
	// TavilyAPIKey enables websearch via Tavily. When non-empty, a
	// synthetic web_search integration row is exposed.
	TavilyAPIKey string

	// TavilyDefaultDepth is the default search depth: "basic" or
	// "advanced". Empty defaults to "basic" at the client layer.
	TavilyDefaultDepth string

	// TavilyBaseURL overrides the Tavily API endpoint (rare; mostly for
	// self-hosted mirrors or testing).
	TavilyBaseURL string

	// SearXNGURL enables websearch via a SearXNG instance (self-hosted
	// metasearch; no key). Either Tavily or SearXNG is enough on its own.
	SearXNGURL string

	// SearXNGLanguage is the language code results are requested in
	// ("en-US", "nl-NL", "all"). Empty leaves it to the instance.
	SearXNGLanguage string

	// WebSearchProvider picks the provider when both are configured:
	// "tavily" or "searxng". Empty prefers Tavily, and falls back to
	// SearXNG when there is no Tavily key.
	WebSearchProvider string
}

// webSearchProvider resolves which provider env/YAML config provides, or ""
// when it provides none. A named provider counts only when its own settings
// are present: asking for Tavily without a key is not a configuration.
func (c *EnvConfig) webSearchProvider() ProviderName {
	if c == nil {
		return ""
	}
	tavily, searxng := c.TavilyAPIKey != "", strings.TrimSpace(c.SearXNGURL) != ""
	switch strings.ToLower(strings.TrimSpace(c.WebSearchProvider)) {
	case string(ProviderTavily):
		if tavily {
			return ProviderTavily
		}
	case string(ProviderSearXNG):
		if searxng {
			return ProviderSearXNG
		}
	case "":
		if tavily {
			return ProviderTavily
		}
		if searxng {
			return ProviderSearXNG
		}
	}
	return ""
}

// HasIntegration reports whether env/YAML config provides an integration
// of the given type. Currently only web_search is configurable via env.
func (c *EnvConfig) HasIntegration(t IntegrationType) bool {
	if c == nil {
		return false
	}
	switch t {
	case IntegrationTypeWebSearch, IntegrationTypeFetchURL:
		// fetch_url is always auto-derived from web_search
		return c.webSearchProvider() != ""
	}
	return false
}

// ToIntegration returns the synthetic FROM_CONFIG row for the given
// integration type, or nil if env config doesn't provide one.
//
// The returned row has a stable ID ("FROM_CONFIG") and ReadOnly=true
// so the API/UI can display it but refuse mutations.
func (c *EnvConfig) ToIntegration(t IntegrationType) *Integration {
	if c == nil || !c.HasIntegration(t) {
		return nil
	}
	provider := c.webSearchProvider()
	now := time.Now()
	integration := &Integration{
		ID:              "FROM_CONFIG",
		Name:            "config",
		IntegrationType: t,
		Provider:        provider,
		Enabled:         true,
		IsDefault:       true,
		FromConfig:      true,
		ReadOnly:        true,
		CreatedAt:       now,
		UpdatedAt:       now,
		Config:          map[string]string{},
	}
	// Same config keys the admin UI writes, so the web agent reads env/YAML
	// and DB-stored integrations through one code path. Empty values are
	// omitted: the client layer treats "absent" as "use the default".
	switch provider {
	case ProviderTavily:
		integration.Config["api_key"] = c.TavilyAPIKey
		if c.TavilyDefaultDepth != "" {
			integration.Config["default_depth"] = c.TavilyDefaultDepth
		}
		if c.TavilyBaseURL != "" {
			integration.Config["base_url"] = c.TavilyBaseURL
		}
	case ProviderSearXNG:
		integration.Config["base_url"] = strings.TrimSpace(c.SearXNGURL)
		if c.SearXNGLanguage != "" {
			integration.Config["language"] = c.SearXNGLanguage
		}
	}
	return integration
}

// compileTimeUUIDImport keeps the uuid import non-empty for the
// ToIntegration helper above (used in case future revisions return
// uuid-based IDs). Remove when stable.
var _ = uuid.New
