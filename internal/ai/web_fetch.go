package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html/charset"
)

// fetch_url has no provider to lean on when the search integration is
// SearXNG: the instance searches, it does not read pages. This file is the
// page fetcher for that case. The URL comes from the model, so the fetcher
// reaches public internet hosts and nothing else.

const (
	// webFetchTimeout bounds one page fetch, redirect hops included.
	webFetchTimeout = 15 * time.Second
	// maxPageBytes is how much of a page is read. Even a page this size
	// yields far more text than the model keeps; what follows is usually
	// embedded data.
	maxPageBytes = 2 << 20
	// maxFetchRedirects is how many hops a fetch follows before giving up.
	maxFetchRedirects = 5
	// lookupTimeout bounds the resolution of one request's host.
	lookupTimeout = 5 * time.Second
	// webFetchUserAgent names the fetcher in the form sites and their
	// client filters expect of a declared bot.
	webFetchUserAgent = "Mozilla/5.0 (compatible; Fluxbase-Chatbot/1.0)"
)

// publicWebClient reaches public internet hosts and nothing else. Built
// once: its connection pool is what keeps repeated fetches cheap.
var publicWebClient = newPublicOnlyClient()

// fetchPublicPage GETs a page the model chose and returns its visible text.
func fetchPublicPage(ctx context.Context, pageURL string) (string, error) {
	return fetchPageText(ctx, publicWebClient, pageURL)
}

// checkPageURL refuses what fetch_url must never ask for. The transport
// repeats the check on every request it carries, redirects included.
func checkPageURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("refused: only http and https pages can be fetched, not %q", u.Scheme)
	}
	if u.User != nil {
		return errors.New("refused: URLs with embedded credentials are not allowed")
	}
	if u.Hostname() == "" {
		return errors.New("refused: URL must have a hostname")
	}
	switch u.Port() {
	case "", "80", "443":
		return nil
	default:
		return fmt.Errorf("refused: only the default web ports may be fetched, not port %s", u.Port())
	}
}

// fetchPageText performs the request with the given client and returns the
// page's text. The client is a parameter so that reading a page can be
// exercised against a local server; production passes publicWebClient.
func fetchPageText(ctx context.Context, client *http.Client, pageURL string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(pageURL))
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	if err := checkPageURL(u); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9")
	req.Header.Set("User-Agent", webFetchUserAgent)

	resp, err := client.Do(req)
	if err != nil {
		// The transport's refusals arrive wrapped in the client's own
		// error; the reason is the part worth reading.
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return "", fmt.Errorf("fetching %s timed out", u.Host)
		}
		return "", fmt.Errorf("fetching %s: %w", u.Host, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("fetching %s: HTTP %d", u.Host, resp.StatusCode)
	}

	contentType := resp.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(contentType)
	body := io.Reader(io.LimitReader(resp.Body, maxPageBytes))

	var text string
	switch mediaType {
	case "text/plain":
		raw, err := io.ReadAll(body)
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", u.Host, err)
		}
		text = string(raw)
	case "", "text/html", "application/xhtml+xml":
		// A missing content type is judged the way a browser does.
		raw, err := readPageHTML(body, contentType)
		if err != nil {
			return "", fmt.Errorf("reading %s: %w", u.Host, err)
		}
		if mediaType == "" && !isHTML(raw) {
			text = string(raw)
		} else {
			text = htmlToText(raw)
		}
	default:
		return "", fmt.Errorf("%s is not a web page (content type %s)", u.Host, mediaType)
	}

	if text = strings.TrimSpace(text); text == "" {
		return "", fmt.Errorf("%s has no readable text", u.Host)
	}
	return text, nil
}

// readPageHTML reads the body as UTF-8, honouring the charset the response
// or the document declares. A charset Go does not know is read as UTF-8
// rather than failing the fetch, and a malformed byte sequence keeps the
// text converted before it: a decoder reports the error after writing what
// it could.
func readPageHTML(body io.Reader, contentType string) ([]byte, error) {
	decoded, err := charset.NewReader(body, contentType)
	if err != nil {
		decoded = body
	}
	raw, err := io.ReadAll(decoded)
	if err != nil && len(raw) == 0 {
		return nil, err
	}
	return raw, nil
}

// isHTML reports whether the start of a document looks like HTML.
func isHTML(raw []byte) bool {
	kind, _, _ := mime.ParseMediaType(http.DetectContentType(raw))
	return kind == "text/html"
}

// newPublicOnlyClient returns a client whose transport refuses anything but
// public internet addresses, on every request it carries.
func newPublicOnlyClient() *http.Client {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		base = &http.Transport{}
	} else {
		base = base.Clone()
	}
	base.DialContext = dialPinned
	return &http.Client{
		Timeout:   webFetchTimeout,
		Transport: &publicOnlyTransport{base: base, lookup: resolvePublicIPs},
		CheckRedirect: func(_ *http.Request, via []*http.Request) error {
			if len(via) >= maxFetchRedirects {
				return fmt.Errorf("stopped after %d redirects", maxFetchRedirects)
			}
			return nil
		},
	}
}

// publicOnlyTransport wraps a transport and resolves, checks and pins the
// target of every request that passes through it. It sits under the client,
// so a redirect is a new request and gets the same treatment as the first.
type publicOnlyTransport struct {
	base   *http.Transport
	lookup func(ctx context.Context, host string) ([]netip.Addr, error)
}

// RoundTrip implements http.RoundTripper.
func (t *publicOnlyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := checkPageURL(req.URL); err != nil {
		return nil, err
	}
	// The lookup is bounded on its own: a stalled resolver must not eat the
	// fetcher's whole budget before the refusal comes back.
	lookupCtx, cancel := context.WithTimeout(req.Context(), lookupTimeout)
	defer cancel()
	ips, err := t.lookup(lookupCtx, req.URL.Hostname())
	if err != nil {
		return nil, fmt.Errorf("refused: %w", err)
	}
	plan := dialPlan{ips: ips}
	// Behind an egress proxy the proxy resolves the name and the connection
	// goes to the proxy, so there is no address to pin. The lookup above is
	// then the whole check for this request.
	if t.base.Proxy != nil {
		if proxyURL, _ := t.base.Proxy(req); proxyURL != nil {
			plan = dialPlan{viaProxy: true}
		}
	}
	return t.base.RoundTrip(req.WithContext(context.WithValue(req.Context(), dialPlanKey{}, plan)))
}

// dialPlanKey carries a request's checked target to the dialer.
type dialPlanKey struct{}

// dialPlan says where the connection for one request may go.
type dialPlan struct {
	ips      []netip.Addr // the target host's addresses, each confirmed public
	viaProxy bool         // the connection goes to an egress proxy instead
}

// dialTCP opens one TCP connection. A variable so tests can observe the
// address the fetcher connects to without a network.
var dialTCP = func(ctx context.Context, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	return dialer.DialContext(ctx, "tcp", addr)
}

// dialPinned connects to an address that was checked for this request
// rather than resolving the hostname a second time. A name that answers the
// check with a public address and the dial with a private one (DNS
// rebinding) therefore never gets a connection.
func dialPinned(ctx context.Context, _, addr string) (net.Conn, error) {
	plan, _ := ctx.Value(dialPlanKey{}).(dialPlan)
	if plan.viaProxy {
		return dialTCP(ctx, addr)
	}
	_, port, err := net.SplitHostPort(addr)
	if err != nil || len(plan.ips) == 0 {
		return nil, fmt.Errorf("refused: %q was not resolved and checked before dialing", addr)
	}
	var lastErr error
	for _, ip := range plan.ips {
		conn, err := dialTCP(ctx, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	return nil, lastErr
}
