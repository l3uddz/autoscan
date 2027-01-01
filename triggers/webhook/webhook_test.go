package webhook

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/hlog"

	"github.com/l3uddz/autoscan"
)

// TestHandler verifies webhook status codes, folder rewriting, deduplication, relative-path rejection, and timestamp consistency.
func TestHandler(t *testing.T) {
	rewrites := []autoscan.Rewrite{
		{From: "^/data/drop$", To: ""},
		{From: "^/data/", To: "/mnt/"},
	}

	type Test struct {
		Name        string
		Event       Event
		ParseErr    error
		CallbackErr error
		WantStatus  int
		WantFolders []string
	}

	var testCases = []Test{
		{
			Name:       "Returns 400 when the parser fails",
			ParseErr:   ErrMissingFields,
			WantStatus: http.StatusBadRequest,
		},
		{
			Name:       "Returns 200 on a Test event without a scan",
			Event:      Event{Type: "test", Folders: []string{"/data/tv"}},
			WantStatus: http.StatusOK,
		},
		{
			Name:       "Returns 200 on an event without folders",
			Event:      Event{Type: "Grab"},
			WantStatus: http.StatusOK,
		},
		{
			Name:        "Rewrites folders and removes duplicates in order",
			Event:       Event{Type: "Rename", Folders: []string{"/data/tv/b", "", "/data/drop", "/data/tv/a", "/mnt/tv/b"}},
			WantStatus:  http.StatusOK,
			WantFolders: []string{"/mnt/tv/b", "/mnt/tv/a"},
		},
		{
			Name:       "Returns 400 when a folder is relative after the rewrite",
			Event:      Event{Type: "Download", Folders: []string{"/data/tv/a", "tv/b"}},
			WantStatus: http.StatusBadRequest,
		},
		{
			Name:       "Returns 400 for a drive-relative Windows folder",
			Event:      Event{Type: "Download", Folders: []string{`C:TV\Show`}},
			WantStatus: http.StatusBadRequest,
		},
		{
			Name:       "Returns 400 for a Windows drive without a folder",
			Event:      Event{Type: "Download", Folders: []string{"C:"}},
			WantStatus: http.StatusBadRequest,
		},
		{
			Name:        "Accepts Windows folders",
			Event:       Event{Type: "Download", Folders: []string{`C:\TV\Show`, `\\server\tv\Show`}},
			WantStatus:  http.StatusOK,
			WantFolders: []string{`C:\TV\Show`, `\\server\tv\Show`},
		},
		{
			Name:       "Returns 200 without a scan when the rewrite empties the folder",
			Event:      Event{Type: "Download", Folders: []string{"/data/drop"}},
			WantStatus: http.StatusOK,
		},
		{
			Name:        "Returns 500 when the processor fails",
			Event:       Event{Type: "Download", Folders: []string{"/data/tv/a"}},
			CallbackErr: errors.New("datastore unavailable"),
			WantStatus:  http.StatusInternalServerError,
			WantFolders: []string{"/mnt/tv/a"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			parse := func(*http.Request) (Event, error) { return tc.Event, tc.ParseErr }
			var got []string
			var times []time.Time
			callback := func(_ context.Context, scans ...autoscan.Scan) error {
				for _, scan := range scans {
					if scan.Priority != 3 {
						t.Errorf("Got scan %+v, want priority 3", scan)
					}
					got = append(got, scan.Folder)
					times = append(times, scan.Time)
				}
				return tc.CallbackErr
			}

			handler, err := New(Config{Priority: 3, Rewrite: rewrites}, parse, callback)
			if err != nil {
				t.Fatal(err)
			}

			rec := httptest.NewRecorder()
			before := time.Now()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))
			after := time.Now()

			// Each scan of the request has the same time, from the request.
			for _, scanTime := range times {
				if !scanTime.Equal(times[0]) || scanTime.Before(before) || scanTime.After(after) {
					t.Errorf("Scan times = %v, want one time between %v and %v", times, before, after)
					break
				}
			}

			if rec.Code != tc.WantStatus {
				t.Errorf("Status = %d, want %d", rec.Code, tc.WantStatus)
			}
			if !reflect.DeepEqual(got, tc.WantFolders) {
				t.Errorf("Scanned folders = %v, want %v", got, tc.WantFolders)
			}
		})
	}
}

// TestHandlerDetachesRequestCancellation verifies the processor callback receives a non-canceled context even if the HTTP
// request context is already canceled.
func TestHandlerDetachesRequestCancellation(t *testing.T) {
	parse := func(*http.Request) (Event, error) {
		return Event{Type: "Download", Folders: []string{"/mnt/tv/Show"}}, nil
	}

	called := false
	var callbackErr error
	callback := func(ctx context.Context, _ ...autoscan.Scan) error {
		called = true
		callbackErr = ctx.Err()
		return nil
	}

	handler, err := New(Config{}, parse, callback)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if !called {
		t.Fatal("callback was not invoked for a canceled request")
	}
	if callbackErr != nil {
		t.Errorf("callback context error = %v, want nil (detached from request cancellation)", callbackErr)
	}
	if rec.Code != http.StatusOK {
		t.Errorf("Status = %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestHandlerVerbosity verifies per-trigger verbosity overrides or falls back to the request logger level.
func TestHandlerVerbosity(t *testing.T) {
	type Test struct {
		Name      string
		Verbosity string
		WantLogs  []string
		WantNoLog []string
	}

	var testCases = []Test{
		{
			Name:      "Uses the request logger level when verbosity is empty",
			WantLogs:  []string{"Received test event"},
			WantNoLog: []string{"Parsed request"},
		},
		{
			Name:      "Uses the request logger level when verbosity is invalid",
			Verbosity: "loud",
			WantLogs:  []string{"Received test event"},
			WantNoLog: []string{"Parsed request"},
		},
		{
			Name:      "Logs below the request logger level, also in the parser",
			Verbosity: "trace",
			WantLogs:  []string{"Parsed request", "Received test event"},
		},
		{
			Name:      "Hides logs below the configured level",
			Verbosity: "error",
			WantNoLog: []string{"Parsed request", "Received test event"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			parse := func(r *http.Request) (Event, error) {
				hlog.FromRequest(r).Trace().Msg("Parsed request")
				return Event{Type: "Test"}, nil
			}

			handler, err := New(Config{Verbosity: tc.Verbosity}, parse, nil)
			if err != nil {
				t.Fatal(err)
			}

			// The router gives each request a logger at the global level.
			var logs bytes.Buffer
			requestLog := zerolog.New(&logs).Level(zerolog.InfoLevel)
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r = r.WithContext(requestLog.WithContext(r.Context()))

			handler.ServeHTTP(httptest.NewRecorder(), r)

			for _, msg := range tc.WantLogs {
				if !strings.Contains(logs.String(), msg) {
					t.Errorf("Logs = %q, want %q", logs.String(), msg)
				}
			}
			for _, msg := range tc.WantNoLog {
				if strings.Contains(logs.String(), msg) {
					t.Errorf("Logs = %q, do not want %q", logs.String(), msg)
				}
			}
		})
	}
}

// TestDecodeJSONReturnsDecodeError verifies DecodeJSON fails on malformed JSON payloads.
func TestDecodeJSONReturnsDecodeError(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("{"))
	var v struct{}
	if err := DecodeJSON(r, &v); err == nil {
		t.Error("DecodeJSON returned nil for invalid JSON")
	}
}

// jsonString returns a JSON string value that is exactly n bytes long.
func jsonString(n int) string {
	return `"` + strings.Repeat("a", n-2) + `"`
}

// TestDecodeJSONBodyLimit verifies DecodeJSON accepts payloads up to maxBodyBytes and returns *http.MaxBytesError above it.
func TestDecodeJSONBodyLimit(t *testing.T) {
	t.Run("Decodes a body at the limit", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(jsonString(maxBodyBytes)))
		var v string
		if err := DecodeJSON(r, &v); err != nil {
			t.Fatalf("DecodeJSON returned %v, want nil", err)
		}
		if len(v) != maxBodyBytes-2 {
			t.Errorf("Decoded %d bytes, want %d", len(v), maxBodyBytes-2)
		}
	})

	t.Run("Decodes a small value with a tail at the limit", func(t *testing.T) {
		body := "{}" + strings.Repeat(" ", maxBodyBytes-2)
		r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
		var v struct{}
		if err := DecodeJSON(r, &v); err != nil {
			t.Fatalf("DecodeJSON returned %v, want nil", err)
		}
	})

	oversized := []struct {
		Name string
		Body string
	}{
		{Name: "Fails on a value above the limit", Body: jsonString(maxBodyBytes + 1)},
		{Name: "Fails on a small value with a tail above the limit", Body: "{}" + strings.Repeat(" ", maxBodyBytes-1)},
	}

	for _, tc := range oversized {
		t.Run(tc.Name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.Body))
			var v any
			err := DecodeJSON(r, &v)

			var maxBytesErr *http.MaxBytesError
			if !errors.As(err, &maxBytesErr) {
				t.Fatalf("DecodeJSON returned %v, want an *http.MaxBytesError", err)
			}
			if maxBytesErr.Limit != maxBodyBytes {
				t.Errorf("Limit = %d, want %d", maxBytesErr.Limit, maxBodyBytes)
			}
		})
	}
}

// TestHandlerRejectsOversizedBody verifies oversized webhook bodies return HTTP 400 without invoking callback.
func TestHandlerRejectsOversizedBody(t *testing.T) {
	parse := func(r *http.Request) (Event, error) {
		var v string
		return Event{Type: "Download", Folders: []string{"/data/tv"}}, DecodeJSON(r, &v)
	}
	callback := func(context.Context, ...autoscan.Scan) error {
		t.Error("Handler sent scans to the processor for an oversized body")
		return nil
	}

	handler, err := New(Config{}, parse, callback)
	if err != nil {
		t.Fatal(err)
	}

	body := strings.NewReader(jsonString(maxBodyBytes + 1))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", body))

	if rec.Code != http.StatusBadRequest {
		t.Errorf("Status = %d, want %d", rec.Code, http.StatusBadRequest)
	}
}

// TestFileEvent verifies FileEvent extracts parent folders for Download events, rejects empty downloads, and ignores Grab.
func TestFileEvent(t *testing.T) {
	files := []File{{Path: "/music/Artist/Album/CD 01/01.flac"}, {Path: "/music/Artist/Album/CD 02/01.flac"}}

	event, err := FileEvent("Download", files)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/music/Artist/Album/CD 01", "/music/Artist/Album/CD 02"}; !reflect.DeepEqual(event.Folders, want) {
		t.Errorf("Folders = %v, want %v", event.Folders, want)
	}

	if _, err := FileEvent("Download", nil); !errors.Is(err, ErrMissingFields) {
		t.Errorf("Download without files returned %v, want %v", err, ErrMissingFields)
	}

	if event, err := FileEvent("Grab", files); err != nil || len(event.Folders) != 0 {
		t.Errorf("Grab returned %+v, %v, want no folders and no error", event, err)
	}
}

// TestCleanFolder verifies CleanFolder normalizes Unix, Windows drive, UNC, and device paths while keeping separators.
func TestCleanFolder(t *testing.T) {
	for dir, want := range map[string]string{
		"/Movies/Show/":                    "/Movies/Show",
		"/":                                "/",
		"tv/Show/":                         "tv/Show",
		`a:\TV\..`:                         `a:\`,
		`1:\TV\..`:                         `1:\TV\..`,
		`\\\server\media\..`:               `\\\server\media\..`,
		`\\server\\media\..`:               `\\server\\media\..`,
		`\\?\\Media\..`:                    `\\?\\Media\..`,
		`\\?/UNC/server/share/../tv`:       `\\?/UNC/server/share/tv`,
		"C:/":                              "C:/",
		"C:/TV/Show/":                      "C:/TV/Show",
		`C:\`:                              `C:\`,
		`C:\TV\Show\`:                      `C:\TV\Show`,
		`C:\TV\..\Movies`:                  `C:\Movies`,
		"C:":                               "C:",
		`C:TV\Show`:                        `C:TV\Show`,
		`\\server\media\Show\`:             `\\server\media\Show`,
		`\\server\media\`:                  `\\server\media`,
		`\\server\media`:                   `\\server\media`,
		`\\server\media\..\tv\Show\`:       `\\server\media\tv\Show`,
		`\\server\media\Show\..\Other\`:    `\\server\media\Other`,
		`\\server\media\Show\..`:           `\\server\media`,
		`\\server/media/Show/`:             `\\server/media/Show`,
		`\\server/media/../tv/Show/`:       `\\server/media/tv/Show`,
		`\\nas/media\Show\`:                `\\nas/media\Show`,
		`\\nas/media\Show\..\Other\`:       `\\nas/media\Other`,
		`\\nas/media/Show\`:                `\\nas/media/Show`,
		`\\?\C:\`:                          `\\?\C:\`,
		`\\?\C:\TV\Show\`:                  `\\?\C:\TV\Show`,
		`\\?\C:\TV\..\Movies\`:             `\\?\C:\Movies`,
		`\\?\C:\TV\..`:                     `\\?\C:\`,
		`\\.\C:\`:                          `\\.\C:\`,
		`\\?\UNC\server\share\`:            `\\?\UNC\server\share`,
		`\\?\UNC\server\share\Show\`:       `\\?\UNC\server\share\Show`,
		`\\?\UNC\server\share\..\tv\Show\`: `\\?\UNC\server\share\tv\Show`,
	} {
		if got := CleanFolder(dir); got != want {
			t.Errorf("CleanFolder(%q) = %q, want %q", dir, got, want)
		}
	}
}

// TestParentFolder verifies ParentFolder extracts cleaned parent directories across Unix, drive, UNC, and device roots.
func TestParentFolder(t *testing.T) {
	for file, want := range map[string]string{
		"/TV/Show/Season 1/episode.mkv":         "/TV/Show/Season 1",
		`/TV/Show/Season 1/a\b.mkv`:             "/TV/Show/Season 1",
		"/episode.mkv":                          "/",
		"/music/Artist/./Album/01.flac":         "/music/Artist/Album",
		"/TV//Show/episode.mkv":                 "/TV/Show",
		`C:\TV\Show\Season 1\episode.mkv`:       `C:\TV\Show\Season 1`,
		`C:\TV\Show\..\Other\episode.mkv`:       `C:\TV\Other`,
		`C:\TV\..\episode.mkv`:                  `C:\`,
		"C:/TV/Show/episode.mkv":                "C:/TV/Show",
		"C:/TV/../episode.mkv":                  "C:/",
		`C:\episode.mkv`:                        `C:\`,
		"C:/episode.mkv":                        "C:/",
		`\\?\C:\episode.mkv`:                    `\\?\C:\`,
		`\\?\C:/episode.mkv`:                    `\\?\C:/`,
		`\\.\C:\episode.mkv`:                    `\\.\C:\`,
		`\\?\C:\TV\episode.mkv`:                 `\\?\C:\TV`,
		`\\?\C:\TV\..\episode.mkv`:              `\\?\C:\`,
		`\\?\Volume{abc}\episode.mkv`:           `\\?\Volume{abc}\`,
		`\\?\UNC\server\media\Show\episode.mkv`: `\\?\UNC\server\media\Show`,
		`\\?\UNC\server\media\..\episode.mkv`:   `\\?\UNC\server\media`,
		`\\?\episode.mkv`:                       "",
		`\\server\media\Show\episode.mkv`:       `\\server\media\Show`,
		`\\server\media\..\episode.mkv`:         `\\server\media`,
		`\\server\media\Show\..\episode.mkv`:    `\\server\media`,
		`\\episode.mkv`:                         "",
		`\\`:                                    "",
		"episode.mkv":                           "",
		"C:episode.mkv":                         "",
		"":                                      "",
	} {
		if got := ParentFolder(file); got != want {
			t.Errorf("ParentFolder(%q) = %q, want %q", file, got, want)
		}
	}
}

// TestFileFolder verifies FileFolder joins relative file paths onto Unix and Windows bases while preserving separators.
func TestFileFolder(t *testing.T) {
	for _, tc := range []struct {
		base, relative, want string
	}{
		{"/TV/Show", "Season 1/episode.mkv", "/TV/Show/Season 1"},
		{"/TV/Show/", "episode.mkv", "/TV/Show"},
		{"/TV/Show", "", "/TV/Show"},
		{"/TV/Show/", "/", "/TV/Show"},
		{"/TV/Show", `Season 1/a\b.mkv`, "/TV/Show/Season 1"},
		{`C:\TV\Show`, `Season 1\episode.mkv`, `C:\TV\Show\Season 1`},
		{`C:\TV\Show`, `\Season 1\episode.mkv`, `C:\TV\Show\Season 1`},
		{`C:\TV\Show\`, "episode.mkv", `C:\TV\Show`},
		{`C:\TV\Show\`, "", `C:\TV\Show`},
		{`C:\`, `Show\episode.mkv`, `C:\Show`},
		{"C:", "episode.mkv", "C:"},
		{"C:", "./episode.mkv", "C:."},
		{"C:", `Season 1\episode.mkv`, "C:Season 1"},
		{"C:TV", "Show/episode.mkv", "C:TV/Show"},
		{`\\nas/TV`, "Season 1/episode.mkv", `\\nas/TV/Season 1`},
		{`\\?\C:/`, "episode.mkv", `\\?\C:/`},
		{`\\?\UNC/nas/TV/`, `Show\episode.mkv`, `\\?\UNC/nas/TV/Show`},
		{`\\?\C:\`, "episode.mkv", `\\?\C:\`},
		{`\\?\C:\`, `Show\episode.mkv`, `\\?\C:\Show`},
		{`\\.\C:\`, "episode.mkv", `\\.\C:\`},
		{"C:/TV/Show", "Season 1/episode.mkv", "C:/TV/Show/Season 1"},
		{`\\server\media\Show`, `Season 1\episode.mkv`, `\\server\media\Show\Season 1`},
		{`\\?\UNC\server\media\Show`, `Season 1\episode.mkv`, `\\?\UNC\server\media\Show\Season 1`},
	} {
		if got := FileFolder(tc.base, tc.relative); got != tc.want {
			t.Errorf("FileFolder(%q, %q) = %q, want %q", tc.base, tc.relative, got, tc.want)
		}
	}
}

// TestFileEventFindsWindowsFolders verifies FileEvent extracts Windows parent directories from backslash-separated file paths.
func TestFileEventFindsWindowsFolders(t *testing.T) {
	event, err := FileEvent("Download", []File{{Path: `C:\Music\Artist\Album\01.flac`}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{`C:\Music\Artist\Album`}; !slices.Equal(event.Folders, want) {
		t.Errorf("Folders = %q, want %q", event.Folders, want)
	}
}
