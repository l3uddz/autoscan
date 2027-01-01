package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/l3uddz/autoscan"
	"github.com/l3uddz/autoscan/processor"
	"github.com/l3uddz/autoscan/targets/plex"
	"github.com/l3uddz/autoscan/triggers/inotify"
	"github.com/l3uddz/autoscan/triggers/lidarr"
	"github.com/l3uddz/autoscan/triggers/radarr"
	"github.com/l3uddz/autoscan/triggers/readarr"
	"github.com/l3uddz/autoscan/triggers/sonarr"
)

// newTestRouter builds an authenticated router wired with one manual and five -arr webhook triggers.
func newTestRouter(t *testing.T) http.Handler {
	t.Helper()
	proc, _ := newRouterTestProcessor(t, processor.Config{})

	var c config
	c.Auth.Username = "user"
	c.Auth.Password = "pass"
	c.Triggers.Lidarr = []lidarr.Config{{Name: "lidarr"}}
	c.Triggers.Radarr = []radarr.Config{{Name: "radarr"}, {Name: "radarr4k"}}
	c.Triggers.Readarr = []readarr.Config{{Name: "readarr"}}
	c.Triggers.Sonarr = []sonarr.Config{{Name: "sonarr"}}

	return mustRouter(t, c, proc)
}

// mustRouter builds a router from c and proc or fails t on error.
func mustRouter(t *testing.T, c config, proc *processor.Processor) http.Handler {
	t.Helper()
	router, err := getRouter(c, proc, nil)
	if err != nil {
		t.Fatal(err)
	}
	return router
}

// TestRouterReturnsTriggerError verifies getRouter joins initialization errors across multiple invalid triggers.
func TestRouterReturnsTriggerError(t *testing.T) {
	proc, _ := newRouterTestProcessor(t, processor.Config{})

	var c config
	c.Triggers.Sonarr = []sonarr.Config{
		{Name: "sonarr", Rewrite: []autoscan.Rewrite{{From: "("}}},
		{Name: "sonarr4k", Rewrite: []autoscan.Rewrite{{From: "["}}},
	}

	_, err := getRouter(c, proc, nil)
	if err == nil || !strings.Contains(err.Error(), "trigger sonarr:") || !strings.Contains(err.Error(), "trigger sonarr4k:") {
		t.Fatalf("getRouter error = %v, want errors naming both sonarr and sonarr4k", err)
	}
}

// newRouterTestProcessor creates an in-memory SQLite database and processor for router tests.
func newRouterTestProcessor(t *testing.T, cfg processor.Config) (*processor.Processor, *sql.DB) {
	t.Helper()

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1)

	cfg.DB = db
	proc, err := processor.New(cfg)
	if err != nil {
		t.Fatal(err)
	}

	return proc, db
}

// TestRouter verifies route registration, Basic authentication enforcement, and HTTP method restrictions.
func TestRouter(t *testing.T) {
	router := newTestRouter(t)

	type Test struct {
		Name   string
		Method string
		Path   string
		Auth   bool
		Want   int
	}

	var testCases = []Test{
		{"Health needs no authentication", http.MethodGet, "/health", false, http.StatusOK},
		{"Processor status needs authentication", http.MethodGet, "/status", false, http.StatusUnauthorized},
		{"Processor status accepts authentication", http.MethodGet, "/status", true, http.StatusServiceUnavailable},
		{"Lidarr test event", http.MethodPost, "/triggers/lidarr", true, http.StatusOK},
		{"Radarr test event", http.MethodPost, "/triggers/radarr", true, http.StatusOK},
		{"Second Radarr trigger", http.MethodPost, "/triggers/radarr4k", true, http.StatusOK},
		{"Readarr test event", http.MethodPost, "/triggers/readarr", true, http.StatusOK},
		{"Sonarr test event", http.MethodPost, "/triggers/sonarr", true, http.StatusOK},
		{"Manual trigger page", http.MethodGet, "/triggers/manual", true, http.StatusOK},
		{"Triggers need authentication", http.MethodPost, "/triggers/sonarr", false, http.StatusUnauthorized},
		{"Unknown trigger", http.MethodPost, "/triggers/unknown", true, http.StatusNotFound},
		{"Webhook triggers accept only POST", http.MethodGet, "/triggers/sonarr", true, http.StatusMethodNotAllowed},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			req := httptest.NewRequest(tc.Method, tc.Path, strings.NewReader(`{"eventType":"Test"}`))
			if tc.Auth {
				req.SetBasicAuth("user", "pass")
			}

			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != tc.Want {
				t.Errorf("%s %s returned %d, want %d", tc.Method, tc.Path, rec.Code, tc.Want)
			}
		})
	}
}

// TestStatusReportsDatabaseFailureWhileHealthResponds verifies /status reports database_unavailable with HTTP 503
// after the DB closes while /health still returns 200.
func TestStatusReportsDatabaseFailureWhileHealthResponds(t *testing.T) {
	proc, db := newRouterTestProcessor(t, processor.Config{})
	router := mustRouter(t, config{}, proc)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	status := requestProcessorStatus(t, router, http.StatusServiceUnavailable)
	if status.CanDeliver || !slices.Contains(status.Blockers, "database_unavailable") || status.OldestAge != nil || len(status.Targets) != 0 {
		t.Errorf("GET /status returned %+v, want a database blocker", status)
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("GET /health returned %d, want 200", rec.Code)
	}
}

// TestStatusReportsPendingRetryAndSharedAnchor verifies /status tracks retry backoff, anchor blockers, and recovery
// without leaking credentials or local paths.
func TestStatusReportsPendingRetryAndSharedAnchor(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		anchor := filepath.Join(t.TempDir(), "mount.anchor")
		if err := os.WriteFile(anchor, nil, 0600); err != nil {
			t.Fatal(err)
		}
		const retryURL = "http://private-user:private-password@retry.example/private-path?token=private-token"
		failUntil := time.Now().Add(15 * time.Second)
		targets, err := newTargets("plex", []statusTestConfig{"http://healthy.example", retryURL}, func(_ context.Context, address statusTestConfig) (autoscan.Target, error) {
			if address == retryURL && time.Now().Before(failUntil) {
				return nil, fmt.Errorf("GET %s: %w", address, autoscan.ErrTargetUnavailable)
			}
			return statusTestTarget{}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		proc, _ := newRouterTestProcessor(t, processor.Config{Anchors: []string{anchor}, Targets: targets})
		if err := proc.Add(
			t.Context(),
			autoscan.Scan{Folder: "/private/oldest", Time: time.Now().Add(-time.Minute)},
			autoscan.Scan{Folder: "/private/newer", Time: time.Now().Add(-time.Second).In(time.FixedZone("EST", -5*60*60))},
		); err != nil {
			t.Fatal(err)
		}

		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go proc.Run(ctx)
		synctest.Wait()
		router := mustRouter(t, config{}, proc)

		status := requestProcessorStatus(t, router, http.StatusOK)
		if !status.CanDeliver || len(status.Blockers) != 0 || status.OldestAge == nil || *status.OldestAge != 60 {
			t.Fatalf("unexpected status while one target retries: %+v", status)
		}
		if len(status.Targets) != 2 || status.Targets[0].ID != "plex-1" || status.Targets[0].Pending != 0 {
			t.Fatalf("unexpected targets: %+v", status.Targets)
		}
		retry := status.Targets[1]
		if retry.ID != "plex-2" || retry.Pending != 2 || retry.LastError != "target unavailable" || retry.NextRetry == nil || !retry.NextRetry.Equal(failUntil) {
			t.Fatalf("unexpected retry state: %+v", retry)
		}

		if err := os.Remove(anchor); err != nil {
			t.Fatal(err)
		}
		blocked := requestProcessorStatus(t, router, http.StatusServiceUnavailable)
		if blocked.CanDeliver || !slices.Equal(blocked.Blockers, []string{"anchor_unavailable"}) || len(blocked.Targets) != 2 || blocked.Targets[1].Pending != 2 {
			t.Fatalf("unexpected status with missing anchor: %+v", blocked)
		}

		if err := os.WriteFile(anchor, nil, 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Second)
		synctest.Wait()
		healthy := requestProcessorStatus(t, router, http.StatusOK)
		if !healthy.CanDeliver || healthy.OldestAge != nil || len(healthy.Targets) != 2 || healthy.Targets[1].Pending != 0 || healthy.Targets[1].LastError != "" || healthy.Targets[1].NextRetry != nil {
			t.Fatalf("unexpected status after recovery: %+v", healthy)
		}
	})
}

// TestStatusReportsInotifyPathsWithoutNames verifies /status includes inotify counts without exposing configured paths.
func TestStatusReportsInotifyPathsWithoutNames(t *testing.T) {
	proc, _ := newRouterTestProcessor(t, processor.Config{})
	var cfg inotify.Config
	if err := yaml.Unmarshal([]byte("paths:\n  - path: /private/tv\n  - path: /private/movies\n"), &cfg); err != nil {
		t.Fatal(err)
	}
	watcher, err := inotify.New(cfg, proc.Add)
	if err != nil {
		t.Fatal(err)
	}
	router, err := getRouter(config{}, proc, []*inotify.Trigger{watcher})
	if err != nil {
		t.Fatal(err)
	}

	// No target means no delivery. An inotify path does not change that.
	status := requestProcessorStatus(t, router, http.StatusServiceUnavailable)
	if len(status.Inotify) != 1 || status.Inotify[0].ID != "inotify-1" || status.Inotify[0].Paths != 2 || status.Inotify[0].Watching != 0 {
		t.Errorf("GET /status inotify = %+v, want inotify-1 with 2 paths and none watched", status.Inotify)
	}
}

// statusTestConfig is a target configuration that is its URL.
type statusTestConfig string

// BaseURL returns the raw URL string represented by c.
func (c statusTestConfig) BaseURL() string { return string(c) }

// Validate reports the stub target config as valid for status tests.
func (statusTestConfig) Validate() error { return nil }

// statusTestTarget is a no-op autoscan.Target that always succeeds.
type statusTestTarget struct{}

// Available reports the stub target as available.
func (statusTestTarget) Available(context.Context) error { return nil }

// Scan accepts any scan without error.
func (statusTestTarget) Scan(context.Context, autoscan.Scan) error { return nil }

// statusResponse mirrors the JSON payload returned by GET /status for test assertions.
type statusResponse struct {
	CanDeliver bool     `json:"can_deliver"`
	Blockers   []string `json:"blockers"`
	OldestAge  *int64   `json:"oldest_pending_scan_age_seconds"`
	Targets    []struct {
		ID        string     `json:"id"`
		Pending   int        `json:"pending"`
		LastError string     `json:"last_error"`
		NextRetry *time.Time `json:"next_retry"`
	} `json:"targets"`
	Inotify []struct {
		ID       string `json:"id"`
		Paths    int    `json:"paths"`
		Watching int    `json:"watching"`
	} `json:"inotify"`
}

// requestProcessorStatus sends GET /status, asserts wantCode and secret redaction, and decodes the response JSON.
func requestProcessorStatus(t *testing.T, router http.Handler, wantCode int) statusResponse {
	t.Helper()
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/status", nil))
	if rec.Code != wantCode || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("GET /status returned %d with headers %v, want %d and JSON", rec.Code, rec.Header(), wantCode)
	}
	for _, secret := range []string{"private-user", "private-password", "private-path", "private-token", "/private/", "mount.anchor"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("GET /status exposed %q", secret)
		}
	}
	var status statusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	return status
}

// TestNewTargetsRejectsInvalidConfiguration verifies newTargets returns an error naming the invalid target index.
func TestNewTargetsRejectsInvalidConfiguration(t *testing.T) {
	_, err := newTargets("plex", []plex.Config{{URL: "http://plex:32400"}, {URL: "plex:32400"}}, plex.New)
	if err == nil || !strings.Contains(err.Error(), "plex-2") {
		t.Errorf("newTargets returned %v, want an error for plex-2", err)
	}
}

// TestBuildTargetsIncludesSilo verifies Silo target parsing, verbosity warnings, status labels, and URL validation.
func TestBuildTargetsIncludesSilo(t *testing.T) {
	const configYAML = `targets:
  silo:
    - url: http://silo:8080
      token: sa_one
    - url: %s
      token: sa_two
      verbosity: loud
      rewrite:
        - from: /mnt/unionfs/Media/
          to: /data/
`
	c, warnings, err := parseConfig(strings.NewReader(fmt.Sprintf(configYAML, "http://silo-2:8080")))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 1 || !strings.HasPrefix(warnings[0], "silo-2: verbosity") {
		t.Errorf("warnings = %q, want one for the verbosity of silo-2", warnings)
	}

	targets, err := buildTargets(c)
	if err != nil {
		t.Fatal(err)
	}
	labels := make([]string, 0, len(targets))
	for _, target := range targets {
		labels = append(labels, target.StatusLabel)
	}
	if want := []string{"silo-1", "silo-2"}; !slices.Equal(labels, want) {
		t.Errorf("target labels = %q, want %q", labels, want)
	}

	c, _, err = parseConfig(strings.NewReader(fmt.Sprintf(configYAML, "silo-2:8080")))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildTargets(c); err == nil || !strings.Contains(err.Error(), "silo-2") {
		t.Errorf("buildTargets returned %v, want an error for silo-2", err)
	}
}

// TestIncompleteCredentialsDoNotProtectStatus verifies half-configured auth leaves /status accessible without error.
func TestIncompleteCredentialsDoNotProtectStatus(t *testing.T) {
	logs := captureLogs(t)
	proc, _ := newRouterTestProcessor(t, processor.Config{})
	router := mustRouter(t, config{Auth: authConfig{Username: "user"}}, proc)
	requestProcessorStatus(t, router, http.StatusServiceUnavailable)
	if strings.Contains(logs.String(), "Failed writing processor status") {
		t.Errorf("successful status write logged an error: %s", logs.String())
	}
}

// TestTargetIDsDistinguishRepeatedURLsWithoutCredentials verifies duplicate target URLs receive distinct IDs that omit
// URL credentials.
func TestTargetIDsDistinguishRepeatedURLsWithoutCredentials(t *testing.T) {
	server := plex.Config{URL: "http://user:secret@plex:32400"}
	targets, err := newTargets("plex", []plex.Config{server, server}, plex.New)
	if err != nil || len(targets) != 2 {
		t.Fatalf("newTargets returned %d targets and %v, want two targets", len(targets), err)
	}
	for i, target := range targets {
		if strings.Contains(target.ID, "user") || strings.Contains(target.ID, "secret") {
			t.Error("target ID contains credentials")
		}
		if !strings.HasPrefix(target.ID, "plex:plex:32400:") || !strings.HasSuffix(target.ID, fmt.Sprintf(":%d", i+1)) {
			t.Errorf("target ID %q lacks the host or occurrence number", target.ID)
		}
	}
}
