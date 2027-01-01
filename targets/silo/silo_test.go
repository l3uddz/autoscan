package silo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/l3uddz/autoscan"
)

// testToken is the API token accepted by fakeSilo in tests.
const testToken = "sa_0123456789abcdef"

// fakeLibrary represents one Silo library returned by fakeSilo's /api/v2/libraries endpoint.
type fakeLibrary struct {
	ID      int      `json:"id,string"`
	Name    string   `json:"name"`
	Paths   []string `json:"paths"`
	Enabled bool     `json:"enabled"`
}

// fakeSilo answers like the resolver of Silo in
// internal/scantrigger/scantrigger.go. It accepts a scan only for a library
// root or for a folder in folders.
type fakeSilo struct {
	libraries []fakeLibrary
	folders   []string

	// denied are the folders that the server cannot read.
	denied []string

	// state is the scan capability state. The default is "available".
	state string

	mu    sync.Mutex
	scans []string
}

// start launches an httptest.Server serving f and registers its cleanup on t.
func (f *fakeSilo) start(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	return srv.URL
}

// handler returns an HTTP handler implementing Silo v2 authentication, capabilities, libraries, and scan routes.
func (f *fakeSilo) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v2/libraries", f.listLibraries)
	mux.HandleFunc("GET /api/v2/scan/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		state := f.state
		if state == "" {
			state = "available"
		}
		fmt.Fprintf(w, `{"revision":"1","state":%q}`, state)
	})
	mux.HandleFunc("POST /api/v2/scan", f.scan)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Silo reads the query parameter only without a bearer token.
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok {
			token = r.URL.Query().Get("token")
		}
		if token != testToken {
			writeProblem(w, http.StatusUnauthorized, "invalid_token", "Invalid API key")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// listLibraries writes the JSON items array of f.libraries.
func (f *fakeSilo) listLibraries(w http.ResponseWriter, _ *http.Request) {
	body, err := json.Marshal(f.libraries)
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	fmt.Fprintf(w, `{"items":%s}`, body)
}

// scan validates the scan request against f's libraries, permissions, and existing folders and records accepted scans.
func (f *fakeSilo) scan(w http.ResponseWriter, r *http.Request) {
	var body struct {
		LibraryID string `json:"library_id"`
		Path      string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeProblem(w, http.StatusBadRequest, "malformed_request", err.Error())
		return
	}

	i := slices.IndexFunc(f.libraries, func(lib fakeLibrary) bool { return strconv.Itoa(lib.ID) == body.LibraryID })
	if i < 0 {
		writeProblem(w, http.StatusNotFound, "not_found", "Library not found")
		return
	}
	lib := f.libraries[i]
	mode := "subtree"
	switch {
	case !lib.Enabled:
		writeProblem(w, http.StatusConflict, "conflict", "Library is disabled")
		return
	case slices.Contains(lib.Paths, body.Path):
		mode = "library"
	case !slices.ContainsFunc(lib.Paths, func(root string) bool { return strings.HasPrefix(body.Path, root+"/") }):
		writeProblem(w, http.StatusBadRequest, "malformed_request", "Path does not belong to the specified library")
		return
	case slices.Contains(f.denied, body.Path):
		writeProblem(w, http.StatusBadRequest, "malformed_request", "Permission denied for path")
		return
	case !slices.Contains(f.folders, body.Path):
		writeProblem(w, http.StatusBadRequest, "malformed_request", "Path does not exist")
		return
	}

	f.mu.Lock()
	f.scans = append(f.scans, fmt.Sprintf("%s %s %s", body.LibraryID, mode, body.Path))
	f.mu.Unlock()
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprintf(w, `{"status":"accepted","mode":%q,"library_id":%q}`, mode, body.LibraryID)
}

// writeProblem writes an RFC 9457 application/problem+json error response.
func writeProblem(w http.ResponseWriter, status int, code string, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"type":"https://siloserver.org/docs/api/v2/problems/%s","status":%d,"detail":%q}`, code, status, detail)
}

// captureLog redirects the global zerolog logger into a buffer for the duration of t.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	original := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = original })
	return &buf
}

// TestScan verifies Silo scanning across rewrites, multiple/nested libraries, disabled libraries, deletions, and denied paths.
func TestScan(t *testing.T) {
	tv := fakeLibrary{ID: 1, Name: "TV", Paths: []string{"/mnt/tv"}, Enabled: true}
	tv4k := fakeLibrary{ID: 2, Name: "TV 4K", Paths: []string{"/mnt/tv"}, Enabled: true}
	media := fakeLibrary{ID: 3, Name: "Media", Paths: []string{"/mnt"}, Enabled: true}
	nested := fakeLibrary{ID: 4, Name: "Nested", Paths: []string{"/mnt/tv", "/mnt/tv/anime"}, Enabled: true}
	disabled := fakeLibrary{ID: 5, Name: "Old TV", Paths: []string{"/mnt/tv"}}

	for name, tc := range map[string]struct {
		libraries []fakeLibrary
		folders   []string
		denied    []string
		rewrite   []autoscan.Rewrite
		folder    string
		want      []string
		wantErr   string
	}{
		"Existing folder": {
			libraries: []fakeLibrary{tv}, folders: []string{"/mnt/tv/Show"},
			folder: "/mnt/tv/Show", want: []string{"1 subtree /mnt/tv/Show"},
		},
		"Rewritten folder": {
			libraries: []fakeLibrary{tv}, folders: []string{"/mnt/tv/Show"},
			rewrite: []autoscan.Rewrite{{From: "^/data/", To: "/mnt/"}},
			folder:  "/data/tv/Show", want: []string{"1 subtree /mnt/tv/Show"},
		},
		"Folder in several libraries": {
			libraries: []fakeLibrary{tv, tv4k}, folders: []string{"/mnt/tv/Show"},
			folder: "/mnt/tv/Show", want: []string{"1 subtree /mnt/tv/Show", "2 subtree /mnt/tv/Show"},
		},
		"Folder in two nested roots of one library": {
			libraries: []fakeLibrary{nested}, folders: []string{"/mnt/tv/anime/Show"},
			folder: "/mnt/tv/anime/Show", want: []string{"4 subtree /mnt/tv/anime/Show"},
		},
		"Library root": {
			libraries: []fakeLibrary{tv},
			folder:    "/mnt/tv", want: []string{"1 library /mnt/tv"},
		},
		"Disabled library next to an enabled one": {
			libraries: []fakeLibrary{disabled, tv}, folders: []string{"/mnt/tv/Show"},
			folder: "/mnt/tv/Show", want: []string{"1 subtree /mnt/tv/Show"},
		},
		"Deleted season": {
			libraries: []fakeLibrary{tv}, folders: []string{"/mnt/tv/Show"},
			folder: "/mnt/tv/Show/Season 1", want: []string{"1 subtree /mnt/tv/Show"},
		},
		"Deleted folder below the library root": {
			libraries: []fakeLibrary{tv},
			folder:    "/mnt/tv/Show",
		},
		"Deleted folder below a nested root": {
			libraries: []fakeLibrary{nested}, folders: []string{"/mnt/tv/anime"},
			folder: "/mnt/tv/anime/Show",
		},
		"Deleted folder below the library root after a double slash": {
			libraries: []fakeLibrary{tv},
			rewrite:   []autoscan.Rewrite{{From: "^/tv", To: "/mnt/tv/"}},
			folder:    "/tv/Show",
		},
		"Deleted folder with a deleted parent": {
			libraries: []fakeLibrary{tv},
			folder:    "/mnt/tv/Show/Season 1",
		},
		"Deleted folder that is below the root of only one library": {
			libraries: []fakeLibrary{tv, media}, folders: []string{"/mnt/tv"},
			folder: "/mnt/tv/Show", want: []string{"3 subtree /mnt/tv"},
		},
		"Folder without read permission": {
			libraries: []fakeLibrary{tv}, folders: []string{"/mnt/tv/Show"}, denied: []string{"/mnt/tv/Show/Season 1"},
			folder: "/mnt/tv/Show/Season 1", wantErr: "Permission denied for path",
		},
		"Deleted folder in a parent without read permission": {
			libraries: []fakeLibrary{tv}, denied: []string{"/mnt/tv/Show"},
			folder: "/mnt/tv/Show/Season 1", wantErr: "Permission denied for path",
		},
	} {
		t.Run(name, func(t *testing.T) {
			silo := &fakeSilo{libraries: tc.libraries, folders: tc.folders, denied: tc.denied}
			target, err := New(t.Context(), Config{URL: silo.start(t), Token: testToken, Rewrite: tc.rewrite})
			if err != nil {
				t.Fatalf("New returned %v", err)
			}

			err = target.Scan(t.Context(), autoscan.Scan{Folder: tc.folder})
			if tc.wantErr == "" {
				// The processor skips a scan that started nothing.
				if skipped := errors.Is(err, autoscan.ErrFolderMissing); skipped != (len(tc.want) == 0) || err != nil && !skipped {
					t.Errorf("Scan returned %v, want ErrFolderMissing only if no scan starts", err)
				}
			}
			if tc.wantErr != "" {
				// The processor sets a scan aside only if the target is available.
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || errors.Is(err, autoscan.ErrTargetUnavailable) {
					t.Errorf("Scan returned %v, want a rejection with %q", err, tc.wantErr)
				}
			}
			if !slices.Equal(silo.scans, tc.want) {
				t.Errorf("server started scans %q, want %q", silo.scans, tc.want)
			}
		})
	}
}

// TestScanReportsFolderInNoEnabledLibrary verifies folders belonging only to disabled or unconfigured libraries return ErrNoLibrary.
func TestScanReportsFolderInNoEnabledLibrary(t *testing.T) {
	silo := &fakeSilo{
		libraries: []fakeLibrary{
			{ID: 1, Name: "TV", Paths: []string{"/mnt/tv"}, Enabled: true},
			{ID: 2, Name: "Movies", Paths: []string{"/mnt/movies"}},
		},
		folders: []string{"/mnt/movies/Film", "/mnt/music/Album"},
	}
	target, err := New(t.Context(), Config{URL: silo.start(t), Token: testToken})
	if err != nil {
		t.Fatalf("New returned %v", err)
	}

	for _, folder := range silo.folders {
		if err := target.Scan(t.Context(), autoscan.Scan{Folder: folder}); !errors.Is(err, autoscan.ErrNoLibrary) {
			t.Errorf("Scan of %s returned %v, want %v", folder, err, autoscan.ErrNoLibrary)
		}
	}
	if len(silo.scans) != 0 {
		t.Errorf("server started scans %q, want none", silo.scans)
	}
}

// TestAvailable verifies Available succeeds when Silo reports state "available" and returns ErrTargetUnavailable otherwise.
func TestAvailable(t *testing.T) {
	for state, want := range map[string]error{
		"available":      nil,
		"not_configured": autoscan.ErrTargetUnavailable,
	} {
		t.Run(state, func(t *testing.T) {
			silo := &fakeSilo{state: state}
			target, err := New(t.Context(), Config{URL: silo.start(t), Token: testToken})
			if err != nil {
				t.Fatalf("New returned %v", err)
			}
			if err := target.Available(t.Context()); !errors.Is(err, want) {
				t.Errorf("Available returned %v, want %v", err, want)
			}
		})
	}
}

// TestNewReportsInvalidToken verifies New surfaces an invalid-token error when Silo rejects the configured token.
func TestNewReportsInvalidToken(t *testing.T) {
	_, err := New(t.Context(), Config{URL: new(fakeSilo).start(t), Token: "sa_other"})
	if err == nil || !strings.Contains(err.Error(), "invalid silo token") {
		t.Errorf("New returned %v, want an error for the token", err)
	}
}

// TestBasicAuthProxy checks that the Basic auth of a proxy and the token
// both reach the server, and that neither credential reaches the log.
func TestBasicAuthProxy(t *testing.T) {
	// Mask the entire password even when it contains the Silo token.
	const proxyPassword = "secret-" + testToken
	out := captureLog(t)
	silo := &fakeSilo{
		libraries: []fakeLibrary{{ID: 1, Name: "TV", Paths: []string{"/mnt/tv"}, Enabled: true}},
		folders:   []string{"/mnt/tv/Show"},
	}
	handler := silo.handler()
	var blocked atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); user != "user" || password != proxyPassword {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/scan") && blocked.Load() {
			writeProblem(w, http.StatusForbidden, "blocked", "blocked "+r.URL.RequestURI()+" for user:"+proxyPassword)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer proxy.Close()

	proxyURL := strings.Replace(proxy.URL, "http://", "http://user:"+proxyPassword+"@", 1)
	target, err := New(t.Context(), Config{URL: proxyURL, Token: testToken, Verbosity: "trace"})
	if err != nil {
		t.Fatalf("New returned %v", err)
	}
	if err := target.Scan(t.Context(), autoscan.Scan{Folder: "/mnt/tv/Show"}); err != nil {
		t.Errorf("Scan returned %v", err)
	}

	// The proxy repeats the request and its credentials in the reason.
	blocked.Store(true)
	err = target.Scan(t.Context(), autoscan.Scan{Folder: "/mnt/tv/Show"})
	if err == nil || !strings.Contains(err.Error(), "blocked /api/v2/scan?token=xxxxx") {
		t.Fatalf("Scan returned %v, want the redacted reason of the proxy", err)
	}
	if !strings.Contains(out.String(), "Request failed") || !strings.Contains(out.String(), "user:xxxxx@") {
		t.Fatalf("log = %s, want a redacted line for the failed request", out)
	}
	if text := out.String() + err.Error(); strings.Contains(text, "secret") || strings.Contains(text, testToken) {
		t.Errorf("log and error contain a credential: %s", text)
	}
}
