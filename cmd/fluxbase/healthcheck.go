package main

import (
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	defaultListenAddress = "127.0.0.1:8080"
	livenessPath         = "/livez"
)

// runHealthcheck probes the running server's liveness endpoint and returns a
// process exit code: 0 healthy, 1 unhealthy, 2 usage error.
//
// It is a subcommand (not a flag) so that it needs no configuration, database
// or secrets: it exists to be a container HEALTHCHECK in images that ship
// neither a shell nor wget (the distroless lite image).
func runHealthcheck(args []string) int {
	fs := flag.NewFlagSet("healthcheck", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	url := fs.String("url", "", "Liveness URL to probe (default: derived from FLUXBASE_SERVER_ADDRESS)")
	timeout := fs.Duration("timeout", 3*time.Second, "Give up after this long")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	target := *url
	if target == "" {
		target = livenessURL(os.Getenv("FLUXBASE_SERVER_ADDRESS"))
	}

	status, err := probeLiveness(target, *timeout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "healthcheck: %s unhealthy: %v\n", target, err)
		return 1
	}
	if status < 200 || status >= 300 {
		fmt.Fprintf(os.Stderr, "healthcheck: %s unhealthy: HTTP %d\n", target, status)
		return 1
	}
	fmt.Printf("healthcheck: %s healthy (HTTP %d)\n", target, status)
	return 0
}

// livenessURL derives the liveness URL from the address the server listens on.
// The probe always connects over loopback, so wildcard binds ("", "0.0.0.0",
// "::") are replaced by the loopback address; anything unparsable falls back to
// the default listen address.
func livenessURL(listenAddress string) string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listenAddress))
	if err != nil || port == "" {
		return "http://" + defaultListenAddress + livenessPath
	}
	ip := net.ParseIP(host)
	switch {
	case host == "" || (ip != nil && ip.To4() != nil && ip.IsUnspecified()):
		host = "127.0.0.1"
	case ip != nil && ip.IsUnspecified(): // IPv6 wildcard
		host = "::1"
	}
	return "http://" + net.JoinHostPort(host, port) + livenessPath
}

// probeLiveness GETs url once and reports the response status.
func probeLiveness(url string, timeout time.Duration) (int, error) {
	client := &http.Client{
		Timeout: timeout,
		// A redirect is not a healthy answer; report it instead of following.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(url) //nolint:gosec // G107: the URL is operator-supplied configuration
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	// Drain a little so the connection can be reused/closed cleanly.
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, nil
}
