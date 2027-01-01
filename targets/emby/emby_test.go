package emby

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// TestNewDoesNotLogURLPassword verifies failed Emby startup requests redact passwords from trace logs.
func TestNewDoesNotLogURLPassword(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	var buf bytes.Buffer
	orig := log.Logger
	log.Logger = zerolog.New(&buf)
	defer func() { log.Logger = orig }()

	proxyURL := strings.Replace(srv.URL, "http://", "http://user:secret@", 1)
	if _, err := New(t.Context(), Config{URL: proxyURL, Token: "token", Verbosity: "trace"}); err == nil {
		t.Fatal("New() returned nil error for a 404 response")
	}

	out := buf.String()
	if !strings.Contains(out, "Request failed") || !strings.Contains(out, "user:xxxxx@") {
		t.Fatalf("expected a redacted failed-request log line, got %q", out)
	}
	if strings.Contains(out, "secret") {
		t.Errorf("log output contains the URL password: %s", out)
	}
}

// TestAvailableRejectsInvalidToken verifies Available sends X-Emby-Token to /emby/System/Info and reports 401 errors.
func TestAvailableRejectsInvalidToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/emby/System/Info" || r.Header.Get("X-Emby-Token") != "expired" {
			t.Errorf("Unexpected availability request to %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	client, err := newAPIClient(srv.URL, "expired", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	if err := client.Available(t.Context()); err == nil || !strings.Contains(err.Error(), "invalid emby token") {
		t.Errorf("Available returned %v, want an authentication error", err)
	}
}
