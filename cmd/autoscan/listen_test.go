package main

import (
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestListenAddr verifies listenAddr formats IPv4, IPv6, bracketed, empty, and explicit-port host entries.
func TestListenAddr(t *testing.T) {
	var testCases = map[string]string{
		"":                 ":3030",
		"127.0.0.1":        "127.0.0.1:3030",
		"192.168.0.1:5959": "192.168.0.1:5959",
		"localhost":        "localhost:3030",
		"::1":              "[::1]:3030",
		"[::1]":            "[::1]:3030",
		"[::1]:5959":       "[::1]:5959",
		"::":               "[::]:3030",
	}

	for host, want := range testCases {
		if got := listenAddr(host, 3030); got != want {
			t.Errorf("listenAddr(%q, 3030) = %q, want %q", host, got, want)
		}
	}
}

// TestStartServersReturnsListenError verifies startServers returns an error and nil servers when binding a host fails.
func TestStartServersReturnsListenError(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()

	free := "127.0.0.1:0"
	servers, err := startServers(t.Context(), []string{free, taken.Addr().String()}, 0, http.NotFoundHandler(), func(error) {})
	if err == nil {
		for _, srv := range servers {
			srv.Close()
		}
		t.Fatal("startServers returned nil error for a port in use")
	}
	if servers != nil {
		t.Errorf("startServers returned servers %v with the error", servers)
	}
}

// TestStartServersServesEachHost verifies startServers configures timeouts and serves requests on every listener.
func TestStartServersServesEachHost(t *testing.T) {
	servers, err := startServers(t.Context(), []string{"127.0.0.1:0", "127.0.0.1:0"}, 0, http.HandlerFunc(healthHandler), func(error) {})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, srv := range servers {
			srv.Close()
		}
	}()

	if len(servers) != 2 {
		t.Fatalf("got %d servers, want 2", len(servers))
	}
	for _, srv := range servers {
		if srv.ReadHeaderTimeout != 10*time.Second || srv.IdleTimeout != 2*time.Minute {
			t.Errorf("server header and idle timeouts = %v, %v, want 10s and 2m", srv.ReadHeaderTimeout, srv.IdleTimeout)
		}
		res, err := http.Get("http://" + srv.Addr + "/health")
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", srv.Addr, res.StatusCode)
		}
	}
}

// TestServeReportsFailure verifies serve invokes its failure callback with the listen address when Serve returns an
// unexpected error.
func TestServeReportsFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()

	var failure error
	serve(&http.Server{Addr: ln.Addr().String()}, ln, func(err error) { failure = err })
	if failure == nil || !strings.Contains(failure.Error(), ln.Addr().String()) {
		t.Errorf("serve reported %v, want the error of the server on %s", failure, ln.Addr())
	}
}
