package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestLivenessURL(t *testing.T) {
	tests := []struct {
		name    string
		address string
		want    string
	}{
		{"empty address uses the default port", "", "http://127.0.0.1:8080/livez"},
		{"port-only bind", ":9000", "http://127.0.0.1:9000/livez"},
		{"IPv4 wildcard bind", "0.0.0.0:8080", "http://127.0.0.1:8080/livez"},
		{"IPv6 wildcard bind", "[::]:8080", "http://[::1]:8080/livez"},
		{"loopback bind is kept", "127.0.0.1:9000", "http://127.0.0.1:9000/livez"},
		{"specific bind is kept", "10.0.0.5:8080", "http://10.0.0.5:8080/livez"},
		{"surrounding space is ignored", " :8080 ", "http://127.0.0.1:8080/livez"},
		{"unparsable address uses the default port", "not an address", "http://127.0.0.1:8080/livez"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, livenessURL(tt.address))
		})
	}
}

func TestRunHealthcheck(t *testing.T) {
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/livez", r.URL.Path)
		w.WriteHeader(http.StatusOK)
	}))
	defer healthy.Close()

	sick := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer sick.Close()

	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/elsewhere", http.StatusFound)
	}))
	defer redirect.Close()

	// A port with nothing listening: reserve then release it.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("cannot reserve a port: %v", err)
	}
	closedURL := "http://" + listener.Addr().String() + "/livez"
	if err := listener.Close(); err != nil {
		t.Fatalf("close listener: %v", err)
	}

	tests := []struct {
		name string
		args []string
		want int
	}{
		{"healthy server", []string{"-url", healthy.URL + "/livez"}, 0},
		{"non-2xx is unhealthy", []string{"-url", sick.URL + "/livez"}, 1},
		{"redirect is not followed and is unhealthy", []string{"-url", redirect.URL + "/livez"}, 1},
		{"nothing listening", []string{"-url", closedURL}, 1},
		{"unknown flag is a usage error", []string{"-nope"}, 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, runHealthcheck(tt.args))
		})
	}
}

func TestRunHealthcheck_DefaultURLFollowsListenAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	t.Setenv("FLUXBASE_SERVER_ADDRESS", "0.0.0.0:"+port)
	assert.Equal(t, 0, runHealthcheck(nil), "probe must follow FLUXBASE_SERVER_ADDRESS")
	assert.Equal(t, 0, runHealthcheck([]string{"-timeout", "5s"}))
}

func TestProbeLiveness_Timeout(t *testing.T) {
	blocking := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(500 * time.Millisecond)
	}))
	defer blocking.Close()

	_, err := probeLiveness(blocking.URL, 100*time.Millisecond)
	assert.Error(t, err, "a server that never answers must fail within the timeout")
}
