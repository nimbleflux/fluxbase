package integrations

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// searxngUserAgent names the caller to the instance, the way the http
	// request tool does, so a SearXNG access log can tell these apart.
	searxngUserAgent = "Fluxbase-Chatbot/1.0"

	// searxngMaxResponseBytes caps what is read from the instance. A page of
	// results is a few KB; anything far larger is not a search answer.
	searxngMaxResponseBytes = 4 << 20
)

// SearXNGClient calls the JSON search API of a SearXNG instance.
//
// SearXNG is a self-hosted metasearch engine, so there is no key and no
// public default instance: the integration's base_url names the instance.
// The instance must list `json` under `search.formats` in its settings.yml;
// otherwise it answers 403 with its HTML interface, which Search reports
// as an actionable error rather than a parse failure.
//
// API reference: https://docs.searxng.org/dev/search_api.html
type SearXNGClient struct {
	baseURL    string
	language   string
	httpClient *http.Client
}

// NewSearXNGClient constructs a SearXNGClient for the instance at baseURL.
// language is a SearXNG language code for the results ("en-US", "nl-NL",
// "all"); empty leaves the choice to the instance. The HTTP client defaults
// to a 30s timeout if nil.
func NewSearXNGClient(baseURL, language string, httpClient *http.Client) *SearXNGClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	// The instance URL is what is wanted; a pasted search endpoint still works.
	baseURL = strings.TrimSuffix(baseURL, "/search")
	return &SearXNGClient{
		baseURL:    baseURL,
		language:   strings.TrimSpace(language),
		httpClient: httpClient,
	}
}

// Search runs one query against the instance. MaxResults caps what is
// returned; SearXNG pages rather than counts, so the first page is trimmed.
//
// The domain filters become site: operators in the query and are then
// enforced on the results, so an engine that ignores the operator cannot let
// a result through. SearchDepth and IncludeAnswer have no SearXNG
// equivalent and are ignored.
func (c *SearXNGClient) Search(ctx context.Context, opts SearchOptions) (*SearchResult, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if opts.Query == "" {
		return nil, fmt.Errorf("searxng: query is required")
	}
	if opts.MaxResults <= 0 {
		opts.MaxResults = 5
	}

	endpoint, err := url.Parse(c.baseURL + "/search")
	if err != nil {
		return nil, fmt.Errorf("searxng: invalid base_url %q: %w", c.baseURL, err)
	}
	query := endpoint.Query()
	query.Set("q", searxngQuery(opts))
	query.Set("format", "json")
	query.Set("categories", "general")
	query.Set("pageno", "1")
	if c.language != "" {
		query.Set("language", c.language)
	}
	endpoint.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("searxng: build request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", searxngUserAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("searxng: HTTP call: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, searxngMaxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("searxng: read response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, searxngStatusError(resp.StatusCode, body)
	}

	var raw searxngSearchResponse
	if err := json.Unmarshal(body, &raw); err != nil {
		// The usual cause is the HTML interface: json is not in search.formats.
		return nil, fmt.Errorf("searxng: the instance at %s did not return JSON. "+
			"Add \"json\" to search.formats in its settings.yml", c.baseURL)
	}
	if len(raw.Results) == 0 && len(raw.UnresponsiveEngines) > 0 {
		first := raw.UnresponsiveEngines[0]
		return nil, fmt.Errorf("searxng: none of the instance's engines answered (first failure: %s: %s)",
			first.Name, first.Error)
	}

	out := &SearchResult{Query: opts.Query}
	seen := make(map[string]bool)
	for _, r := range raw.Results {
		// One URL is one result, whichever engines found it.
		if r.URL == "" || seen[r.URL] {
			continue
		}
		// Engines can file a result under another category (images, videos);
		// its snippet is not an answer to a text search.
		if r.Category != "" && r.Category != "general" {
			continue
		}
		if !searxngDomainAllowed(r.URL, opts.IncludeDomains, opts.ExcludeDomains) {
			continue
		}
		seen[r.URL] = true
		out.Results = append(out.Results, SearchItem{
			Title:   r.Title,
			URL:     r.URL,
			Content: r.Content,
			Score:   r.Score,
		})
		if len(out.Results) == opts.MaxResults {
			break
		}
	}
	return out, nil
}

// Ping verifies the instance answers JSON searches. Used by the
// test-connection endpoint in the admin UI. It is a real (tiny) query,
// because answering with HTML is the common misconfiguration.
func (c *SearXNGClient) Ping(ctx context.Context) error {
	_, err := c.Search(ctx, SearchOptions{Query: "test", MaxResults: 1})
	return err
}

// Validate reports whether the instance is addressable, so a misconfigured
// integration fails before a turn spends a model call on it. http is
// allowed on purpose: an instance on a private network is the normal
// deployment.
func (c *SearXNGClient) Validate() error {
	if c.baseURL == "" {
		return fmt.Errorf("searxng: base_url is required — the instance URL, e.g. https://searx.example.com")
	}
	u, err := url.Parse(c.baseURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("searxng: base_url %q is not an http(s) URL", c.baseURL)
	}
	return nil
}

// searxngSearchResponse is the raw JSON shape from /search?format=json. The
// fields the agent needs plus unresponsive_engines, which tells a broken
// instance apart from one with no hits.
type searxngSearchResponse struct {
	Results []struct {
		URL      string  `json:"url"`
		Title    string  `json:"title"`
		Content  string  `json:"content"`
		Score    float64 `json:"score"`
		Category string  `json:"category"`
	} `json:"results"`
	UnresponsiveEngines []struct {
		Name  string `json:"name"`
		Error string `json:"error"`
	} `json:"unresponsive_engines"`
}

// searxngStatusError names the two refusals an instance commonly gives a
// server-side caller; any other status is reported with its body.
func searxngStatusError(status int, body []byte) error {
	switch status {
	case http.StatusForbidden:
		return fmt.Errorf("searxng: the instance answered HTTP 403. Add \"json\" to search.formats in its " +
			"settings.yml; if its limiter is enabled, allow this server's address")
	case http.StatusTooManyRequests:
		return fmt.Errorf("searxng: the instance rate-limited the request (HTTP 429). Loosen its limiter " +
			"or add this server's address to limiter.trusted_ips")
	}
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > 200 {
		snippet = snippet[:200] + "..."
	}
	if snippet == "" {
		return fmt.Errorf("searxng: HTTP %d", status)
	}
	return fmt.Errorf("searxng: HTTP %d: %s", status, snippet)
}

// searxngQuery carries the domain filters into the query: SearXNG has no
// include or exclude parameters, but the engines behind it read site:
// operators.
func searxngQuery(opts SearchOptions) string {
	var b strings.Builder
	b.WriteString(opts.Query)

	var sites []string
	for _, d := range opts.IncludeDomains {
		if d = normalizeDomain(d); d != "" {
			sites = append(sites, "site:"+d)
		}
	}
	switch len(sites) {
	case 1:
		b.WriteString(" " + sites[0])
	case 0:
	default:
		// "site:a site:b" reads as "both" to most engines; the filters are alternatives.
		b.WriteString(" (" + strings.Join(sites, " OR ") + ")")
	}
	for _, d := range opts.ExcludeDomains {
		if d = normalizeDomain(d); d != "" {
			b.WriteString(" -site:" + d)
		}
	}
	return b.String()
}

// searxngDomainAllowed enforces the filters on a result URL, the way Tavily
// enforces them on its side. A host matches a domain when it is that domain
// or one of its subdomains. A URL that does not parse is dropped whenever a
// filter is in force: it cannot be shown to satisfy it.
func searxngDomainAllowed(resultURL string, include, exclude []string) bool {
	if len(include) == 0 && len(exclude) == 0 {
		return true
	}
	u, err := url.Parse(resultURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, d := range exclude {
		if hostMatchesDomain(host, d) {
			return false
		}
	}
	if len(include) == 0 {
		return true
	}
	for _, d := range include {
		if hostMatchesDomain(host, d) {
			return true
		}
	}
	return false
}

// hostMatchesDomain reports whether host is domain or a subdomain of it.
func hostMatchesDomain(host, domain string) bool {
	domain = normalizeDomain(domain)
	return domain != "" && (host == domain || strings.HasSuffix(host, "."+domain))
}

// normalizeDomain reduces a configured domain filter to a bare hostname:
// "https://docs.python.org/tutorial/", "*.python.org", "python.org:443" and
// "DOCS.PYTHON.ORG" all come out as a hostname the site: operator takes.
func normalizeDomain(raw string) string {
	raw = strings.TrimSpace(strings.ToLower(raw))
	if i := strings.Index(raw, "://"); i >= 0 {
		raw = raw[i+3:]
	}
	if i := strings.IndexAny(raw, "/?#"); i >= 0 {
		raw = raw[:i]
	}
	if host, _, err := net.SplitHostPort(raw); err == nil {
		raw = host
	}
	return strings.TrimPrefix(raw, "*.")
}
