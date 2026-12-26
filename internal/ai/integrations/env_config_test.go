package integrations

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEnvConfig_HasIntegration verifies the gate logic that the storage
// layer uses to decide whether to inject a synthetic FROM_CONFIG row.
func TestEnvConfig_HasIntegration(t *testing.T) {
	t.Run("nil config returns false for everything", func(t *testing.T) {
		var nc *EnvConfig
		assert.False(t, nc.HasIntegration(IntegrationTypeWebSearch))
		assert.False(t, nc.HasIntegration(IntegrationTypeFetchURL))
	})

	t.Run("empty config returns false for everything", func(t *testing.T) {
		empty := &EnvConfig{}
		assert.False(t, empty.HasIntegration(IntegrationTypeWebSearch))
		assert.False(t, empty.HasIntegration(IntegrationTypeFetchURL))
	})

	t.Run("TavilyAPIKey set enables both web_search and fetch_url", func(t *testing.T) {
		c := &EnvConfig{TavilyAPIKey: "tvly-test"}
		assert.True(t, c.HasIntegration(IntegrationTypeWebSearch),
			"web_search must be available when TavilyAPIKey is set")
		assert.True(t, c.HasIntegration(IntegrationTypeFetchURL),
			"fetch_url is auto-derived from web_search; must be available too")
	})

	t.Run("empty TavilyAPIKey disables everything", func(t *testing.T) {
		c := &EnvConfig{TavilyDefaultDepth: "advanced"} // key not set
		assert.False(t, c.HasIntegration(IntegrationTypeWebSearch))
		assert.False(t, c.HasIntegration(IntegrationTypeFetchURL))
	})
}

// TestEnvConfig_ToIntegration_BuildsSyntheticRow verifies the shape of
// the FROM_CONFIG integration produced from env/YAML config. This row
// must be marked read_only so the API/UI refuses mutations and tagged
// from_config so the UI can render a "Read-only" badge.
func TestEnvConfig_ToIntegration_BuildsSyntheticRow(t *testing.T) {
	c := &EnvConfig{
		TavilyAPIKey:       "tvly-test",
		TavilyDefaultDepth: "advanced",
		TavilyBaseURL:      "https://custom.tavily.example",
	}

	t.Run("web_search produces a full synthetic row", func(t *testing.T) {
		i := c.ToIntegration(IntegrationTypeWebSearch)
		require.NotNil(t, i)
		assert.Equal(t, "FROM_CONFIG", i.ID, "stable ID so the UI can detect it")
		assert.Equal(t, "config", i.Name)
		assert.Equal(t, IntegrationTypeWebSearch, i.IntegrationType)
		assert.Equal(t, ProviderTavily, i.Provider)
		assert.True(t, i.Enabled, "env-configured integrations are enabled by default")
		assert.True(t, i.IsDefault, "env-configured integration is the default for its type")
		assert.True(t, i.FromConfig, "from_config flag must be set so UI shows the badge")
		assert.True(t, i.ReadOnly, "read_only must be set so API refuses mutations")
		assert.Equal(t, "tvly-test", i.Config["api_key"],
			"api_key carried through verbatim — encryption happens at write time, not here")
	})

	t.Run("fetch_url auto-derives from web_search", func(t *testing.T) {
		i := c.ToIntegration(IntegrationTypeFetchURL)
		require.NotNil(t, i)
		assert.Equal(t, IntegrationTypeFetchURL, i.IntegrationType)
		assert.Equal(t, ProviderTavily, i.Provider, "fetch_url uses the same Tavily provider credentials")
	})

	t.Run("default depth and base URL ride along on the synthetic row", func(t *testing.T) {
		i := c.ToIntegration(IntegrationTypeWebSearch)
		require.NotNil(t, i)
		assert.Equal(t, "advanced", i.Config["default_depth"],
			"FLUXBASE_AI_TAVILY_DEFAULT_DEPTH must reach the web agent through the synthetic row")
		assert.Equal(t, "https://custom.tavily.example", i.Config["base_url"],
			"FLUXBASE_AI_TAVILY_BASE_URL must reach the Tavily client through the synthetic row")
	})

	t.Run("unset depth and base URL are omitted rather than sent as empty strings", func(t *testing.T) {
		i := (&EnvConfig{TavilyAPIKey: "tvly-test"}).ToIntegration(IntegrationTypeWebSearch)
		require.NotNil(t, i)
		_, hasDepth := i.Config["default_depth"]
		assert.False(t, hasDepth, "no depth configured must mean 'use the client default'")
		_, hasBaseURL := i.Config["base_url"]
		assert.False(t, hasBaseURL, "no base URL configured must mean 'use the Tavily default'")
	})

	t.Run("unknown integration type returns nil", func(t *testing.T) {
		// ponytail: there's no "unknown" IntegrationType today (the type
		// is a closed enum), but if a future type is added without an
		// env-config path, ToIntegration must return nil rather than a
		// misleading synthetic row.
		i := c.ToIntegration(IntegrationType("future_type"))
		assert.Nil(t, i)
	})
}

// TestEnvConfig_ToIntegration_NilOrEmptyReturnsNil is the contract the
// storage layer relies on: if env config is missing, the synthetic row
// is missing too — GetDefaultIntegration falls through to DB rows.
func TestEnvConfig_ToIntegration_NilOrEmptyReturnsNil(t *testing.T) {
	t.Run("nil config returns nil for every type", func(t *testing.T) {
		var nc *EnvConfig
		assert.Nil(t, nc.ToIntegration(IntegrationTypeWebSearch))
		assert.Nil(t, nc.ToIntegration(IntegrationTypeFetchURL))
	})

	t.Run("empty config returns nil for every type", func(t *testing.T) {
		empty := &EnvConfig{}
		assert.Nil(t, empty.ToIntegration(IntegrationTypeWebSearch))
		assert.Nil(t, empty.ToIntegration(IntegrationTypeFetchURL))
	})

	t.Run("config without TavilyAPIKey returns nil", func(t *testing.T) {
		c := &EnvConfig{TavilyDefaultDepth: "advanced"}
		assert.Nil(t, c.ToIntegration(IntegrationTypeWebSearch))
	})
}

// TestEnvConfig_SearXNG covers the second provider: an instance URL on its
// own is a complete configuration, and the choice between the two is
// predictable when both are set.
func TestEnvConfig_SearXNG(t *testing.T) {
	t.Run("an instance URL alone enables web_search and fetch_url", func(t *testing.T) {
		c := &EnvConfig{SearXNGURL: "http://searxng:8080"}
		assert.True(t, c.HasIntegration(IntegrationTypeWebSearch))
		assert.True(t, c.HasIntegration(IntegrationTypeFetchURL))
		assert.Equal(t, ProviderSearXNG, c.ToIntegration(IntegrationTypeWebSearch).Provider)
	})

	t.Run("the synthetic row carries the instance URL and the language", func(t *testing.T) {
		c := &EnvConfig{SearXNGURL: " https://searx.example.com/ ", SearXNGLanguage: "nl-NL"}
		i := c.ToIntegration(IntegrationTypeWebSearch)
		require.NotNil(t, i)
		assert.Equal(t, "https://searx.example.com/", i.Config["base_url"],
			"FLUXBASE_AI_SEARXNG_URL must reach the client through the synthetic row")
		assert.Equal(t, "nl-NL", i.Config["language"])
		assert.True(t, i.ReadOnly)
		assert.True(t, i.FromConfig)
		_, hasKey := i.Config["api_key"]
		assert.False(t, hasKey, "SearXNG has no key; the agent must not wait for one")
	})

	t.Run("an unset language is omitted", func(t *testing.T) {
		i := (&EnvConfig{SearXNGURL: "https://searx.example.com"}).ToIntegration(IntegrationTypeWebSearch)
		require.NotNil(t, i)
		_, hasLanguage := i.Config["language"]
		assert.False(t, hasLanguage)
	})

	t.Run("both configured, nothing chosen: Tavily wins", func(t *testing.T) {
		c := &EnvConfig{TavilyAPIKey: "tvly-test", SearXNGURL: "https://searx.example.com"}
		i := c.ToIntegration(IntegrationTypeWebSearch)
		require.NotNil(t, i)
		assert.Equal(t, ProviderTavily, i.Provider)
		assert.Equal(t, "tvly-test", i.Config["api_key"])
		_, hasURL := i.Config["base_url"]
		assert.False(t, hasURL, "the Tavily row must not inherit the SearXNG instance as its base URL")
	})

	t.Run("web_search_provider chooses SearXNG although a key is present", func(t *testing.T) {
		c := &EnvConfig{TavilyAPIKey: "tvly-test", SearXNGURL: "https://searx.example.com", WebSearchProvider: " SearXNG "}
		i := c.ToIntegration(IntegrationTypeWebSearch)
		require.NotNil(t, i)
		assert.Equal(t, ProviderSearXNG, i.Provider)
		assert.Equal(t, "https://searx.example.com", i.Config["base_url"])
	})

	t.Run("a named provider without its own settings is not a configuration", func(t *testing.T) {
		tavilyOnly := &EnvConfig{TavilyAPIKey: "tvly-test", WebSearchProvider: "searxng"}
		assert.False(t, tavilyOnly.HasIntegration(IntegrationTypeWebSearch))
		assert.Nil(t, tavilyOnly.ToIntegration(IntegrationTypeWebSearch))

		searxngOnly := &EnvConfig{SearXNGURL: "https://searx.example.com", WebSearchProvider: "tavily"}
		assert.False(t, searxngOnly.HasIntegration(IntegrationTypeWebSearch),
			"asking for Tavily without a key must not quietly run something else")
	})

	t.Run("a name that is not a provider configures nothing", func(t *testing.T) {
		// Config validation refuses the name at startup; the resolution
		// must still not pick a provider on its own.
		c := &EnvConfig{TavilyAPIKey: "tvly-test", WebSearchProvider: "brave"}
		assert.False(t, c.HasIntegration(IntegrationTypeWebSearch))
	})

	t.Run("a blank instance URL is not an instance", func(t *testing.T) {
		c := &EnvConfig{SearXNGURL: "   ", SearXNGLanguage: "en-US"}
		assert.False(t, c.HasIntegration(IntegrationTypeWebSearch))
		assert.Nil(t, c.ToIntegration(IntegrationTypeWebSearch))
	})

	t.Run("Tavily settings never leak into a SearXNG row", func(t *testing.T) {
		c := &EnvConfig{TavilyDefaultDepth: "advanced", TavilyBaseURL: "https://mirror.example", SearXNGURL: "https://searx.example.com"}
		i := c.ToIntegration(IntegrationTypeWebSearch)
		require.NotNil(t, i)
		assert.Equal(t, map[string]string{"base_url": "https://searx.example.com"}, i.Config)
	})
}
