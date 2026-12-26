package integrations

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// searxngHit builds one result row in the instance's JSON shape.
func searxngHit(host, title, category string) string {
	return fmt.Sprintf(`{"url":"https://%s/","title":%q,"content":%q,"score":1.5,"engine":"duckduckgo","category":%q}`,
		host, title, "snippet of "+title, category)
}

// newSearXNGStub stands in for a SearXNG instance and hands the handler the
// query it received, so tests can assert on what the client asked for.
func newSearXNGStub(t *testing.T, reply http.HandlerFunc) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reply == nil {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[` + searxngHit("www.zooberlin.de", "Berlin Zoo", "general") + `]}`))
			return
		}
		reply(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestSearXNGClient_Search_BuildsCorrectRequest(t *testing.T) {
	var got *http.Request
	server := newSearXNGStub(t, func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[
			{"url":"https://www.zooberlin.de/","title":"Berlin Zoo","content":"Open 9-18:30","score":2.25,"engine":"duckduckgo","category":"general"},
			{"url":"https://en.wikipedia.org/wiki/Berlin_Zoo","title":"Berlin Zoo - Wikipedia","content":"…","category":"general"}
		]}`))
	})

	client := NewSearXNGClient(server.URL+"///", "nl-NL", nil)
	result, err := client.Search(context.Background(), SearchOptions{
		Query:         "Berlin zoo opening hours",
		MaxResults:    3,
		SearchDepth:   "advanced", // no SearXNG equivalent: must not be sent
		IncludeAnswer: true,       // no SearXNG equivalent: must not be promised
	})
	require.NoError(t, err)
	require.NotNil(t, result)

	require.NotNil(t, got)
	assert.Equal(t, http.MethodGet, got.Method, "SearXNG's search API is a plain GET")
	assert.Equal(t, "/search", got.URL.Path)
	assert.Equal(t, "application/json", got.Header.Get("Accept"))
	assert.NotEmpty(t, got.Header.Get("User-Agent"))
	q := got.URL.Query()
	assert.Equal(t, "Berlin zoo opening hours", q.Get("q"))
	assert.Equal(t, "json", q.Get("format"), "without format=json the instance answers with its HTML interface")
	assert.Equal(t, "general", q.Get("categories"))
	assert.Equal(t, "1", q.Get("pageno"))
	assert.Equal(t, "nl-NL", q.Get("language"), "a configured language reaches the instance")

	assert.Equal(t, "Berlin zoo opening hours", result.Query)
	assert.Empty(t, result.Answer, "SearXNG synthesizes nothing; the agent must not be handed a made-up answer")
	require.Len(t, result.Results, 2)
	assert.Equal(t, SearchItem{
		Title: "Berlin Zoo", URL: "https://www.zooberlin.de/", Content: "Open 9-18:30", Score: 2.25,
	}, result.Results[0])
}

func TestSearXNGClient_Search_OmitsLanguageWhenUnset(t *testing.T) {
	var query url.Values
	server := newSearXNGStub(t, func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.Query()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[]}`))
	})

	_, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(), SearchOptions{Query: "x"})
	require.NoError(t, err)
	assert.False(t, query.Has("language"), "no language configured means the instance's default")
}

func TestSearXNGClient_Search_TrimsToMaxResults(t *testing.T) {
	var hits []string
	for i := 0; i < 12; i++ {
		hits = append(hits, searxngHit(fmt.Sprintf("site%d.example", i), fmt.Sprintf("Hit %d", i), "general"))
	}
	server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[` + strings.Join(hits, ",") + `]}`))
	})

	result, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(),
		SearchOptions{Query: "x", MaxResults: 5})
	require.NoError(t, err)
	assert.Len(t, result.Results, 5, "the instance pages instead of counting; the client trims")

	result, err = NewSearXNGClient(server.URL, "", nil).Search(context.Background(),
		SearchOptions{Query: "x"})
	require.NoError(t, err)
	assert.Len(t, result.Results, 5, "an unset MaxResults falls back to the same 5 as Tavily")
}

func TestSearXNGClient_Search_KeepsOneResultPerURLAndOnlyGeneral(t *testing.T) {
	server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[
			` + searxngHit("a.example", "A via Google", "general") + `,
			` + searxngHit("a.example", "A via DuckDuckGo", "general") + `,
			` + searxngHit("img.example", "A photo of A", "images") + `,
			` + searxngHit("b.example", "B", "general") + `,
			` + searxngHit("c.example", "C without a category", "") + `
		]}`))
	})

	result, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(),
		SearchOptions{Query: "x", MaxResults: 10})
	require.NoError(t, err)

	titles := make([]string, 0, len(result.Results))
	for _, r := range result.Results {
		titles = append(titles, r.Title)
	}
	assert.Equal(t, []string{"A via Google", "B", "C without a category"}, titles,
		"several engines find the same URL, and an image is not an answer to a text search")
}

func TestSearXNGClient_Search_DomainFilters(t *testing.T) {
	t.Run("the filters become site: operators", func(t *testing.T) {
		cases := []struct {
			name             string
			include, exclude []string
			want             string
		}{
			{name: "none", want: "opening hours"},
			{name: "one include", include: []string{"zooberlin.de"}, want: "opening hours site:zooberlin.de"},
			{
				name:    "several includes are alternatives, not a conjunction",
				include: []string{"wikipedia.org", "docs.python.org"},
				want:    "opening hours (site:wikipedia.org OR site:docs.python.org)",
			},
			{
				name:    "an annotation value with scheme, path and wildcard is reduced to a hostname",
				include: []string{"https://News.YCombinator.com/newest", "*.python.org"},
				want:    "opening hours (site:news.ycombinator.com OR site:python.org)",
			},
			{name: "excludes", exclude: []string{"pinterest.com"}, want: "opening hours -site:pinterest.com"},
			{name: "blank entries are dropped", include: []string{" ", "*."}, want: "opening hours"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, searxngQuery(SearchOptions{
					Query: "opening hours", IncludeDomains: tc.include, ExcludeDomains: tc.exclude,
				}))
			})
		}
	})

	t.Run("the filters are enforced on what comes back", func(t *testing.T) {
		// An engine that ignores the operator still returns the others.
		server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[
				` + searxngHit("www.zooberlin.de", "Zoo", "general") + `,
				` + searxngHit("tickets.example.net", "Reseller", "general") + `,
				` + searxngHit("en.wikipedia.org", "Wikipedia", "general") + `,
				` + searxngHit("pinterest.com", "Pins", "general") + `
			]}`))
		})
		client := NewSearXNGClient(server.URL, "", nil)

		result, err := client.Search(context.Background(), SearchOptions{
			Query: "zoo", IncludeDomains: []string{"zooberlin.de", "wikipedia.org"}, MaxResults: 10,
		})
		require.NoError(t, err)
		titles := make([]string, 0, len(result.Results))
		for _, r := range result.Results {
			titles = append(titles, r.Title)
		}
		assert.Equal(t, []string{"Zoo", "Wikipedia"}, titles, "an include list is an allowlist, whatever the engines returned")

		result, err = client.Search(context.Background(), SearchOptions{Query: "zoo", ExcludeDomains: []string{"example.net"}})
		require.NoError(t, err)
		for _, r := range result.Results {
			assert.NotEqual(t, "Reseller", r.Title, "the exclude list covers subdomains")
		}
	})

	t.Run("a subdomain satisfies its parent, and only its parent", func(t *testing.T) {
		assert.True(t, hostMatchesDomain("docs.python.org", "python.org"))
		assert.True(t, hostMatchesDomain("python.org", "python.org"))
		assert.False(t, hostMatchesDomain("notpython.org", "python.org"))
		assert.False(t, hostMatchesDomain("evil.org", ""))
	})

	t.Run("an unparsable URL is dropped whenever a filter is in force", func(t *testing.T) {
		assert.True(t, searxngDomainAllowed("https://x.org/%zz", nil, nil), "no filter: nothing to satisfy")
		assert.False(t, searxngDomainAllowed("https://x.org/%zz", []string{"x.org"}, nil))
	})
}

func TestSearXNGClient_Search_ReportsAnInstanceThatAnswersHTML(t *testing.T) {
	// The common misconfiguration: json is missing from search.formats, so
	// the instance serves its interface with a 403.
	server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<!DOCTYPE html><html><title>Forbidden</title></html>"))
	})

	_, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(), SearchOptions{Query: "x"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "403")
	assert.Contains(t, err.Error(), "search.formats", "the error must say what to change in settings.yml")
}

func TestSearXNGClient_Search_ReportsOtherFailures(t *testing.T) {
	t.Run("rate limited by the limiter", func(t *testing.T) {
		server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
		})
		_, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(), SearchOptions{Query: "x"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "429")
		assert.Contains(t, err.Error(), "limiter")
	})

	t.Run("JSON that is not JSON", func(t *testing.T) {
		server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<html>a reverse proxy's error page</html>"))
		})
		_, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(), SearchOptions{Query: "x"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "did not return JSON")
	})

	t.Run("every engine failed: not the same as no hits", func(t *testing.T) {
		server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[],"unresponsive_engines":[{"name":"duckduckgo","error":"CAPTCHA required"}]}`))
		})
		_, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(), SearchOptions{Query: "x"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duckduckgo")
		assert.Contains(t, err.Error(), "CAPTCHA required")
	})

	t.Run("no hits is a valid, empty answer", func(t *testing.T) {
		server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[],"unresponsive_engines":[]}`))
		})
		result, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(), SearchOptions{Query: "x"})
		require.NoError(t, err)
		assert.Empty(t, result.Results)
	})

	t.Run("an unexpected status carries a bounded excerpt of the body", func(t *testing.T) {
		server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(strings.Repeat("boom", 200)))
		})
		_, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(), SearchOptions{Query: "x"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "500")
		assert.Less(t, len(err.Error()), 300, "a page of HTML must not be echoed into the model's context")
	})
}

func TestSearXNGClient_Search_RequiresAnInstanceURL(t *testing.T) {
	for _, baseURL := range []string{"", "   ", "ftp://searx.example", "searx.example"} {
		_, err := NewSearXNGClient(baseURL, "", nil).Search(context.Background(), SearchOptions{Query: "x"})
		require.Error(t, err, "base_url %q", baseURL)
		assert.Contains(t, err.Error(), "base_url")
	}

	// A private-network address is a normal instance, not a refusal.
	server := newSearXNGStub(t, nil)
	result, err := NewSearXNGClient(server.URL, "", nil).Search(context.Background(), SearchOptions{Query: "x"})
	require.NoError(t, err)
	assert.Len(t, result.Results, 1)
}

func TestSearXNGClient_Ping(t *testing.T) {
	t.Run("a working instance", func(t *testing.T) {
		server := newSearXNGStub(t, nil)
		require.NoError(t, NewSearXNGClient(server.URL, "", nil).Ping(context.Background()))
	})

	t.Run("an instance that answers HTML fails the test with the reason", func(t *testing.T) {
		server := newSearXNGStub(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		})
		err := NewSearXNGClient(server.URL, "", nil).Ping(context.Background())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "search.formats")
	})
}
