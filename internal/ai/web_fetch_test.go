package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckPageURL(t *testing.T) {
	cases := []struct {
		raw     string
		refusal string // empty means accepted
	}{
		{raw: "https://example.com/a/b?c=d#e"},
		{raw: "http://example.com:80/"},
		{raw: "https://example.com:443/"},
		{raw: "https://93.184.216.34/"},
		{raw: "https://[2606:2800:220:1:248:1893:25c8:1946]/"},
		{raw: "example.com/page", refusal: `only http and https pages can be fetched, not ""`},
		{raw: "ftp://example.com/pub", refusal: `only http and https pages can be fetched, not "ftp"`},
		{raw: "file:///etc/passwd", refusal: `not "file"`},
		{raw: "gopher://example.com/", refusal: `not "gopher"`},
		{raw: "https://user:secret@example.com/", refusal: "embedded credentials"},
		{raw: "https://example.com:8443/", refusal: "not port 8443"},
		{raw: "http://169.254.169.254/latest/meta-data/"}, // its address, not its shape, is what stops this one
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			u, err := url.Parse(tc.raw)
			require.NoError(t, err)
			err = checkPageURL(u)
			if tc.refusal == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "refused")
			assert.Contains(t, err.Error(), tc.refusal)
		})
	}
}

// TestFetchPublicPage_RefusesEverythingButPublicHosts runs the production
// fetcher against targets a model-chosen URL must never reach: this
// machine, the private ranges, the cloud metadata address. Each is refused
// without a request reaching the local server, which counts the attempts.
func TestFetchPublicPage_RefusesEverythingButPublicHosts(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("internal service"))
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	require.NoError(t, err)

	targets := []string{
		server.URL,
		"http://localhost:" + port + "/",
		"http://ip6-localhost:" + port + "/",
		"http://0.0.0.0:" + port + "/",
		"http://[::]:" + port + "/",
		"http://[::1]:" + port + "/",
		"http://127.0.0.1.nip.io:" + port + "/", // a public name that resolves to loopback
		"http://10.0.0.5/", "http://172.16.0.5/", "http://192.168.1.5/",
		"http://169.254.169.254/latest/meta-data/", // cloud metadata
		"http://100.64.0.1/", "http://[fd00::1]/", "http://[fe80::1]/",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://kubernetes.default.svc/",
		"http://printer.local/",
	}
	for _, target := range targets {
		t.Run(target, func(t *testing.T) {
			content, err := fetchPublicPage(context.Background(), target)
			require.Error(t, err)
			assert.Empty(t, content)
			assert.Contains(t, err.Error(), "refused")
		})
	}
	assert.Zero(t, hits.Load(), "not one request may reach a non-public server")
}

// TestDialPinned covers the connection itself: the address the dialer is
// given is the one that was checked, never a second resolution of the name.
func TestDialPinned(t *testing.T) {
	var dialed []string
	// failNext makes the next dial fail with the given message, as an
	// unreachable address would.
	failNext := ""
	orig := dialTCP
	dialTCP = func(_ context.Context, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		if failNext != "" {
			err := errors.New(failNext)
			failNext = ""
			return nil, err
		}
		return nil, errors.New("no network in this test")
	}
	t.Cleanup(func() { dialTCP = orig })

	with := func(plan dialPlan) context.Context {
		return context.WithValue(context.Background(), dialPlanKey{}, plan)
	}
	checked := []netip.Addr{
		netip.MustParseAddr("93.184.216.34"),
		netip.MustParseAddr("2606:2800:220:1:248:1893:25c8:1946"),
	}

	t.Run("the checked addresses are tried in order", func(t *testing.T) {
		dialed = nil
		_, err := dialPinned(with(dialPlan{ips: checked}), "tcp", "example.com:443")
		require.Error(t, err)
		assert.Equal(t, []string{"93.184.216.34:443", "[2606:2800:220:1:248:1893:25c8:1946]:443"}, dialed)
	})

	t.Run("a failed address is followed by the next checked one", func(t *testing.T) {
		dialed = nil
		failNext = "unreachable"
		_, err := dialPinned(with(dialPlan{ips: checked}), "tcp", "example.com:443")
		require.Error(t, err)
		assert.Equal(t, []string{"93.184.216.34:443", "[2606:2800:220:1:248:1893:25c8:1946]:443"}, dialed,
			"the name is not resolved again to find another address")
	})

	t.Run("nothing checked means nothing dialed", func(t *testing.T) {
		dialed = nil
		_, err := dialPinned(context.Background(), "tcp", "example.com:443")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "refused")
		assert.Empty(t, dialed, "a request without a checked address must not fall back to resolving")
	})

	t.Run("behind an egress proxy the connection goes to the proxy", func(t *testing.T) {
		dialed = nil
		_, err := dialPinned(with(dialPlan{viaProxy: true}), "tcp", "squid.internal:3128")
		require.Error(t, err)
		assert.Equal(t, []string{"squid.internal:3128"}, dialed)
	})
}

// TestPublicOnlyTransport_PinsTheCheckedAddress verifies the handoff from
// the transport to the dialer: the dial is asked for the hostname, and the
// checked addresses travel with the request's context.
func TestPublicOnlyTransport_PinsTheCheckedAddress(t *testing.T) {
	var dialed string
	var got dialPlan
	base := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			dialed = addr
			got, _ = ctx.Value(dialPlanKey{}).(dialPlan)
			return nil, errors.New("no network in this test")
		},
	}
	var lookedUp []string
	tr := &publicOnlyTransport{base: base, lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
		lookedUp = append(lookedUp, host)
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}}

	_, err := (&http.Client{Transport: tr}).Get("https://example.com/page")
	require.Error(t, err)
	assert.Equal(t, []string{"example.com"}, lookedUp)
	assert.Equal(t, "example.com:443", dialed, "the hostname is what the dialer is asked for")
	assert.Equal(t, dialPlan{ips: []netip.Addr{netip.MustParseAddr("93.184.216.34")}}, got,
		"the checked addresses must reach the dialer")
}

// TestPublicOnlyTransport_BehindAProxy: the proxy resolves the name, so
// there is no address to pin. The name is still checked, and the dial is
// left to the proxy's.
func TestPublicOnlyTransport_BehindAProxy(t *testing.T) {
	var lookedUp []string
	var got dialPlan
	base := &http.Transport{
		Proxy: func(*http.Request) (*url.URL, error) {
			return url.Parse("http://squid.internal:3128")
		},
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			got, _ = ctx.Value(dialPlanKey{}).(dialPlan)
			return nil, errors.New("no network in this test")
		},
	}
	tr := &publicOnlyTransport{base: base, lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
		lookedUp = append(lookedUp, host)
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}}

	_, err := (&http.Client{Transport: tr}).Get("http://example.com/page")
	require.Error(t, err)
	assert.Equal(t, []string{"example.com"}, lookedUp, "the name is still checked")
	assert.True(t, got.viaProxy)
	assert.Empty(t, got.ips)
}

// localPinnedTransport stands in for the production transport in tests that
// need a real HTTP exchange. Each host in ports is "resolved" to the local
// server standing in for it and every other host is refused; the dialer
// connects to the address that was checked, which is what dialPinned does.
// Every lookup and dial is appended to lookedUp and dialed.
func localPinnedTransport(ports map[string]string, lookedUp, dialed *[]string) *publicOnlyTransport {
	var mu sync.Mutex
	record := func(sink *[]string, v string) {
		mu.Lock()
		defer mu.Unlock()
		*sink = append(*sink, v)
	}
	base := &http.Transport{
		DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
			plan, _ := ctx.Value(dialPlanKey{}).(dialPlan)
			host, _, _ := net.SplitHostPort(addr)
			record(dialed, fmt.Sprintf("%s via %v", host, plan.ips))
			if len(plan.ips) != 1 {
				return nil, fmt.Errorf("expected exactly one checked address for %s, got %v", host, plan.ips)
			}
			d := net.Dialer{}
			return d.DialContext(ctx, "tcp", net.JoinHostPort(plan.ips[0].String(), ports[host]))
		},
	}
	return &publicOnlyTransport{base: base, lookup: func(_ context.Context, host string) ([]netip.Addr, error) {
		record(lookedUp, host)
		if ports[host] == "" {
			return nil, fmt.Errorf("hostname %q is not part of this test", host)
		}
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	}}
}

func portOf(t *testing.T, s *httptest.Server) string {
	t.Helper()
	_, port, err := net.SplitHostPort(s.Listener.Addr().String())
	require.NoError(t, err)
	return port
}

// TestPublicOnlyTransport_EveryRedirectHopIsChecked drives a real redirect
// from one host to another. The second hop is a new request and must be
// resolved and checked like the first.
func TestPublicOnlyTransport_EveryRedirectHopIsChecked(t *testing.T) {
	final := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("final page"))
	}))
	defer final.Close()
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://second.test/landing", http.StatusFound)
	}))
	defer first.Close()

	var lookedUp, dialed []string
	tr := localPinnedTransport(map[string]string{"first.test": portOf(t, first), "second.test": portOf(t, final)},
		&lookedUp, &dialed)

	resp, err := (&http.Client{Transport: tr}).Get("http://first.test/start")
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body) //nolint:revive // the response is closed by the deferred call above
	require.NoError(t, err)
	assert.Equal(t, "final page", string(body))

	assert.Equal(t, []string{"first.test", "second.test"}, lookedUp, "each hop is resolved on its own")
	assert.Equal(t, []string{"first.test via [127.0.0.1]", "second.test via [127.0.0.1]"}, dialed,
		"each hop is connected to the address checked for it")
}

// TestPublicOnlyTransport_RedirectToRefusedHostStops covers the redirect
// that matters: a page that is allowed to send the fetcher to one that is
// not. The second hop is refused and the trap behind it is never contacted.
func TestPublicOnlyTransport_RedirectToRefusedHostStops(t *testing.T) {
	var hits atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("internal service"))
	}))
	defer trap.Close()
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://internal.test/", http.StatusFound)
	}))
	defer away.Close()

	var lookedUp, dialed []string
	tr := localPinnedTransport(map[string]string{"public.test": portOf(t, away)}, &lookedUp, &dialed)

	resp, err := (&http.Client{Transport: tr}).Get("http://public.test/start")
	require.Error(t, err, "the redirect must not be followed to a refused host")
	assert.Nil(t, resp)
	assert.Contains(t, err.Error(), "refused")
	assert.Contains(t, err.Error(), "internal.test")
	assert.Equal(t, []string{"public.test", "internal.test"}, lookedUp)
	assert.Equal(t, []string{"public.test via [127.0.0.1]"}, dialed, "nothing is dialed for the refused hop")
	assert.Zero(t, hits.Load(), "the trap must not be contacted")
}

func TestFetchPageText(t *testing.T) {
	newClient := func(t *testing.T, handler http.HandlerFunc) *http.Client {
		t.Helper()
		server := httptest.NewServer(handler)
		t.Cleanup(server.Close)
		return server.Client()
	}
	ctx := context.Background()

	t.Run("an HTML page comes back as its text, decoded from its charset", func(t *testing.T) {
		// "Café" and "€" as windows-1252 bytes, the way an older site serves them.
		page := []byte("<html><head><title>Caf\xe9</title></head><body><nav>Menu</nav><p>Prix: 12\x80</p></body></html>")
		client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=windows-1252")
			_, _ = w.Write(page)
		})
		text, err := fetchPageText(ctx, client, "http://example.com/menu")
		require.NoError(t, err)
		assert.Equal(t, "Café\n\nPrix: 12€", text)
	})

	t.Run("redirects are followed", func(t *testing.T) {
		client := newClient(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/start" {
				http.Redirect(w, r, "/final", http.StatusMovedPermanently)
				return
			}
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<p>landed</p>"))
		})
		text, err := fetchPageText(ctx, client, "http://example.com/start")
		require.NoError(t, err)
		assert.Equal(t, "landed", text)
	})

	t.Run("plain text is returned as it is", func(t *testing.T) {
		client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write([]byte("a <b> is not a tag here\nDisallow: /private\n"))
		})
		text, err := fetchPageText(ctx, client, "http://example.com/robots.txt")
		require.NoError(t, err)
		assert.Equal(t, "a <b> is not a tag here\nDisallow: /private", text)
	})

	t.Run("a missing content type is judged by the content", func(t *testing.T) {
		client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<html><body><p>still a page</p></body></html>"))
		})
		text, err := fetchPageText(ctx, client, "http://example.com/no-header")
		require.NoError(t, err)
		assert.Equal(t, "still a page", text)
	})

	t.Run("something that is not a web page is refused by type", func(t *testing.T) {
		client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/pdf")
			_, _ = w.Write([]byte("%PDF-1.7"))
		})
		_, err := fetchPageText(ctx, client, "http://example.com/menu.pdf")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not a web page")
		assert.Contains(t, err.Error(), "application/pdf")
	})

	t.Run("an error status is reported with its code", func(t *testing.T) {
		client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "gone", http.StatusNotFound)
		})
		_, err := fetchPageText(ctx, client, "http://example.com/missing")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "HTTP 404")
	})

	t.Run("a page without text is an error, not an empty answer", func(t *testing.T) {
		client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte("<html><body><script>renderApp()</script></body></html>"))
		})
		_, err := fetchPageText(ctx, client, "http://example.com/app")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no readable text")
	})

	t.Run("the URL is checked before any request is made", func(t *testing.T) {
		var hits atomic.Int32
		client := newClient(t, func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
		})
		_, err := fetchPageText(ctx, client, "http://user:pw@example.com/")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "refused")
		_, err = fetchPageText(ctx, client, "http://example.com:8080/admin")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "port 8080")
		assert.Zero(t, hits.Load())
	})
}

func TestIsPrivateIPAddress_CoversTheUnspecifiedAndMulticastAddresses(t *testing.T) {
	// 0.0.0.0 reaches the local host on Linux and used to pass the check.
	for _, ip := range []string{"0.0.0.0", "::", "::ffff:0.0.0.0", "ff02::1", "224.0.0.1"} {
		assert.True(t, isPrivateIPAddress(net.ParseIP(ip)), "%s must be refused", ip)
	}
	for _, ip := range []string{"8.8.8.8", "2606:4700:4700::1111", "::ffff:8.8.8.8"} {
		assert.False(t, isPrivateIPAddress(net.ParseIP(ip)), "%s is public", ip)
	}
}

func TestResolvePublicIPs_ReportsItsRefusals(t *testing.T) {
	cases := []struct{ host, refusal string }{
		{"localhost", "localhost is not allowed"},
		{"metadata.google.internal", "internal hostname"},
		{"kubernetes.default.svc.cluster.local", "internal hostname"},
		{"printer.local", "local domain"},
		{"127.0.0.1", "private IP 127.0.0.1"},
		{"[not a host", "resolve hostname"},
	}
	for _, tc := range cases {
		t.Run(tc.host, func(t *testing.T) {
			addrs, err := resolvePublicIPs(context.Background(), tc.host)
			require.Error(t, err)
			assert.Nil(t, addrs)
			assert.Contains(t, err.Error(), tc.refusal)
		})
	}
}

func TestResolvePublicIPs_ReturnsUnmappedAddresses(t *testing.T) {
	// A name that needs no network: the resolver answers from the request.
	addrs, err := resolvePublicIPs(context.Background(), "8.8.8.8")
	require.NoError(t, err)
	require.Equal(t, []netip.Addr{netip.MustParseAddr("8.8.8.8")}, addrs,
		"an IPv4 answer comes back as a plain IPv4 address, so it dials cleanly")
}
