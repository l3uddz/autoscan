package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/l3uddz/autoscan"
)

// TestWithoutURLOmitsURL verifies withoutURL unwraps *url.Error so request URLs and tokens are excluded from errors.
func TestWithoutURLOmitsURL(t *testing.T) {
	requestErr := &url.Error{
		Op:  "Get",
		URL: "http://example.invalid/?token=example-token",
		Err: os.ErrDeadlineExceeded,
	}
	err := withoutURL(requestErr)
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("error %q does not describe the timeout", err)
	}
	if strings.Contains(err.Error(), "example-token") {
		t.Fatal("error contains the token from the request URL")
	}
}

// TestRedactURL verifies RedactURL masks userinfo passwords, strips configured secret query parameters, and handles
// invalid URLs.
func TestRedactURL(t *testing.T) {
	type Test struct {
		Name         string
		Raw          string
		SecretParams []string
		Want         string
	}

	var testCases = []Test{
		{
			Name: "Password",
			Raw:  "http://user:secret@example.invalid:8080/path",
			Want: "http://user:xxxxx@example.invalid:8080/path",
		},
		{
			Name: "No userinfo",
			Raw:  "http://example.invalid/path?b=2&a=1",
			Want: "http://example.invalid/path?b=2&a=1",
		},
		{
			Name: "Username only",
			Raw:  "http://user@example.invalid",
			Want: "http://user@example.invalid",
		},
		{
			Name: "Invalid URL",
			Raw:  "http://user:secret@example.invalid:port",
			Want: "invalid url",
		},
		{
			Name:         "Secret parameter",
			Raw:          "http://user:secret@example.invalid/path?ApiKey=token&path=%2Fmnt",
			SecretParams: []string{"ApiKey"},
			Want:         "http://user:xxxxx@example.invalid/path?path=%2Fmnt",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			if got := RedactURL(tc.Raw, tc.SecretParams...); got != tc.Want {
				t.Errorf("RedactURL(%q) = %q, want %q", tc.Raw, got, tc.Want)
			}
		})
	}
}

// TestBodyErrorClassifies verifies network errors and unexpected EOF wrap ErrTargetUnavailable while JSON syntax errors
// do not.
func TestBodyErrorClassifies(t *testing.T) {
	type Test struct {
		Name        string
		Err         error
		Unavailable bool
	}

	var testCases = []Test{
		{
			Name:        "Timeout is unavailable",
			Err:         os.ErrDeadlineExceeded,
			Unavailable: true,
		},
		{
			Name:        "Connection reset is unavailable",
			Err:         &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET},
			Unavailable: true,
		},
		{
			Name:        "Unexpected EOF is unavailable",
			Err:         io.ErrUnexpectedEOF,
			Unavailable: true,
		},
		{
			Name: "Invalid JSON is not unavailable",
			Err:  json.Unmarshal([]byte("{"), new(struct{})),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			err := bodyError("decoding response", tc.Err)
			if !errors.Is(err, tc.Err) || errors.Is(err, autoscan.ErrTargetUnavailable) != tc.Unavailable {
				t.Errorf("Got error %v, want it to wrap %v with unavailable=%v", err, tc.Err, tc.Unavailable)
			}
		})
	}
}

// TestResponseErrorClassifies verifies HTTP status codes map to nil, ErrTargetUnavailable, auth messages, or plain
// errors while draining and closing non-2xx bodies.
func TestResponseErrorClassifies(t *testing.T) {
	type Test struct {
		Status      int
		Unavailable bool
	}

	var testCases = []Test{
		{http.StatusOK, false},
		{http.StatusNoContent, false},
		{http.StatusMultipleChoices, false},
		{http.StatusUnauthorized, false},
		{http.StatusForbidden, false},
		{http.StatusNotFound, true},
		{http.StatusRequestTimeout, true},
		{http.StatusTooManyRequests, true},
		{http.StatusInternalServerError, true},
		{http.StatusBadGateway, true},
		{http.StatusServiceUnavailable, true},
		{http.StatusGatewayTimeout, true},
		{http.StatusNotImplemented, false},
		{522, true},
	}

	for _, tc := range testCases {
		t.Run(http.StatusText(tc.Status), func(t *testing.T) {
			reader := strings.NewReader("error detail")
			body := &closeRecorder{Reader: reader}
			res := &http.Response{StatusCode: tc.Status, Status: http.StatusText(tc.Status), Body: body}

			err := responseError(res, "invalid token")
			if tc.Status < 300 {
				if err != nil || body.closed {
					t.Errorf("Got error %v and closed=%v, want nil and an open body", err, body.closed)
				}
				return
			}

			if err == nil || errors.Is(err, autoscan.ErrTargetUnavailable) != tc.Unavailable {
				t.Errorf("Got error %v, want an error with unavailable=%v", err, tc.Unavailable)
			}
			if !body.closed {
				t.Error("Body is open, want it closed")
			}
			if reader.Len() != 0 {
				t.Errorf("Response body still has %d unread bytes, want it drained", reader.Len())
			}
			if tc.Status == http.StatusUnauthorized && !strings.Contains(err.Error(), "invalid token") {
				t.Errorf("Got error %v, want it to contain the auth message", err)
			}
		})
	}
}

// TestResponseErrorKeepsBodyOutOfMessage verifies ResponseError exposes StatusCode and Body while omitting Body from Error.
func TestResponseErrorKeepsBodyOutOfMessage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte("error detail"))
	}))
	defer srv.Close()

	err := newTestClient(t, srv.URL).Send(t.Context(), http.MethodGet, nil)
	var respErr *ResponseError
	if !errors.As(err, &respErr) {
		t.Fatalf("Send returned %v, want a ResponseError", err)
	}
	if respErr.StatusCode != http.StatusBadRequest || string(respErr.Body) != "error detail" {
		t.Errorf("Got status %d and body %q, want 400 and the response body", respErr.StatusCode, respErr.Body)
	}
	if err.Error() != "400 Bad Request" {
		t.Errorf("Error() = %q, want only the status", err)
	}
}

// TestRedactOverlappingCredentials verifies RedactText masks overlapping plain and percent-encoded secrets across their
// full combined span.
func TestRedactOverlappingCredentials(t *testing.T) {
	c := mustNew(t, Config{BaseURL: "http://user:abcabcab@silo"})
	for _, tc := range []struct{ text, want string }{
		{"abcabcabc", "xxxxx"},
		{"?q=%61bcab%63%61%62%63&n=1", "?q=xxxxx&n=1"},
		{"abcabc", "xxxxxxxxxx"}, // Adjacent tokens do not overlap.
	} {
		if got := c.RedactText(tc.text, "abc"); got != tc.want {
			t.Errorf("RedactText(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
}

// TestRedactText verifies RedactText masks tokens, passwords, encoded forms, and non-UTF-8 bytes without altering other text.
func TestRedactText(t *testing.T) {
	const token, password = "to+k.en", "p@ss/wö rd%"
	proxied := mustNew(t, Config{BaseURL: "http://" + url.UserPassword("user", password).String() + "@silo"})

	for name, tc := range map[string]struct{ text, want string }{
		"Plain":             {"token to+k.en, password p@ss/wö rd%", "token xxxxx, password xxxxx"},
		"Query":             {"?token=to%2Bk.en&p=p%40ss%2Fw%C3%B6+rd%25", "?token=xxxxx&p=xxxxx"},
		"User info":         {"http://user:p%40ss%2Fw%C3%B6%20rd%25@silo", "http://user:xxxxx@silo"},
		"Lower-case digits": {"?token=to%2bk.en&p=p%40ss%2fw%c3%b6%20rd%25", "?token=xxxxx&p=xxxxx"},
		"Encoded letters":   {"?token=%74o%2Bk%2een", "?token=xxxxx"},
		"Other text":        {"Path does not exist: /mnt/to+kxen", "Path does not exist: /mnt/to+kxen"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := proxied.RedactText(tc.text, token); got != tc.want {
				t.Errorf("RedactText = %q, want %q", got, tc.want)
			}
		})
	}

	// A URL can contain a password that is not UTF-8.
	latin1 := mustNew(t, Config{BaseURL: "http://user:secret%E9@silo"})
	for _, text := range []string{"user:secret%E9@silo", "user:secret%e9@silo", "user:secret\xE9@silo", "user:secret\uFFFD@silo"} {
		if got, want := latin1.RedactText(text, token), "user:xxxxx@silo"; got != want {
			t.Errorf("RedactText(%q) = %q, want %q", text, got, want)
		}
	}

	direct := mustNew(t, Config{BaseURL: "http://silo"})
	if got := direct.RedactText("Path does not exist", ""); got != "Path does not exist" {
		t.Errorf("RedactText without credentials = %q, want the same text", got)
	}
}

// closeRecorder wraps an io.Reader and records whether Close was called.
type closeRecorder struct {
	io.Reader
	closed bool
}

// Close marks the recorder as closed and returns nil.
func (c *closeRecorder) Close() error {
	c.closed = true
	return nil
}

// mustNew returns a Client for c and fails the test if New fails.
func mustNew(t *testing.T, c Config) *Client {
	t.Helper()
	client, err := New(c)
	if err != nil {
		t.Fatalf("New returned %v", err)
	}
	return client
}

// newTestClient returns a Client for url with a short timeout.
func newTestClient(t *testing.T, url string) *Client {
	t.Helper()
	c := mustNew(t, Config{BaseURL: url, Log: zerolog.Nop()})
	c.client.Timeout = 50 * time.Millisecond
	return c
}

// TestNewUsesTargetTimeout verifies New configures the HTTP client with the 30-second target timeout.
func TestNewUsesTargetTimeout(t *testing.T) {
	if got := mustNew(t, Config{BaseURL: "http://example.invalid"}).client.Timeout; got != 30*time.Second {
		t.Fatalf("HTTP client timeout = %v, want 30s", got)
	}
}

// TestRequestTimeoutIsUnavailable verifies a request header timeout wraps autoscan.ErrTargetUnavailable.
func TestRequestTimeoutIsUnavailable(t *testing.T) {
	// The server never answers until the test ends.
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		<-done
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(done) })

	if err := newTestClient(t, srv.URL).Send(t.Context(), http.MethodGet, nil); !errors.Is(err, autoscan.ErrTargetUnavailable) {
		t.Errorf("Got error %v, want %v", err, autoscan.ErrTargetUnavailable)
	}
}

// TestBodyTimeoutIsUnavailable verifies a timeout while reading a JSON response body wraps autoscan.ErrTargetUnavailable.
func TestBodyTimeoutIsUnavailable(t *testing.T) {
	// The server sends the headers, then never sends the body.
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-done
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(done) })

	var v struct{}
	if err := newTestClient(t, srv.URL).GetJSON(t.Context(), &v); !errors.Is(err, autoscan.ErrTargetUnavailable) {
		t.Errorf("Got error %v, want %v", err, autoscan.ErrTargetUnavailable)
	}
}

// TestSendBuildsRequest verifies Send joins paths onto BaseURL, encodes query params, runs Prepare, and sets headers.
func TestSendBuildsRequest(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r
	}))
	defer srv.Close()

	c := mustNew(t, Config{
		BaseURL: srv.URL + "/base/",
		Log:     zerolog.Nop(),
		Prepare: func(req *http.Request) { req.Header.Set("X-Token", "token") },
	})
	if err := c.Send(t.Context(), http.MethodPost, url.Values{"path": {"/mnt/tv"}}, "library", "sections", "1", "refresh"); err != nil {
		t.Fatalf("Send returned %v", err)
	}

	if got.Method != http.MethodPost || got.URL.Path != "/base/library/sections/1/refresh" {
		t.Errorf("Request = %s %s, want POST /base/library/sections/1/refresh", got.Method, got.URL.Path)
	}
	if q := got.URL.Query().Get("path"); q != "/mnt/tv" {
		t.Errorf("path query = %q, want /mnt/tv", q)
	}
	if h := got.Header.Get("X-Token"); h != "token" {
		t.Errorf("X-Token header = %q, want token", h)
	}
	if h := got.Header.Get("Content-Type"); h != "" || got.ContentLength != 0 {
		t.Errorf("Bodyless request has Content-Type %q and length %d", h, got.ContentLength)
	}
	if h := got.Header.Get("Accept"); h != "application/json" {
		t.Errorf("Accept header = %q, want application/json", h)
	}
}

// TestFailedRequestLogRemovesSecrets verifies trace logs for failed requests mask passwords and drop secret query params.
func TestFailedRequestLogRemovesSecrets(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	var buf strings.Builder
	c := mustNew(t, Config{
		BaseURL: strings.Replace(srv.URL, "http://", "http://user:secret@", 1),
		Log:     zerolog.New(&buf).Level(zerolog.TraceLevel),
		Prepare: func(req *http.Request) {
			q := req.URL.Query()
			q.Set("ApiKey", "token")
			req.URL.RawQuery = q.Encode()
		},
		SecretParams: []string{"ApiKey"},
	})
	if err := c.Send(t.Context(), http.MethodGet, nil); !errors.Is(err, autoscan.ErrTargetUnavailable) {
		t.Fatalf("Got error %v, want %v", err, autoscan.ErrTargetUnavailable)
	}

	out := buf.String()
	if !strings.Contains(out, "Request failed") || !strings.Contains(out, "user:xxxxx@") {
		t.Fatalf("expected a redacted failed-request log line, got %q", out)
	}
	if strings.Contains(out, "secret") || strings.Contains(out, "token") {
		t.Errorf("log output contains a credential: %s", out)
	}
}

// TestRequestPathKeepsBaseURLPath verifies Send preserves base URL path prefixes, slashes, userinfo, and port-only URLs.
func TestRequestPathKeepsBaseURLPath(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got = r.URL.EscapedPath()
	}))
	defer srv.Close()

	type Test struct {
		Name string
		Base string
		Elem []string
		Want string
	}

	userinfo := strings.Replace(srv.URL, "http://", "http://user:secret@", 1)
	// Go dials the local system for an empty host, so a port-only URL works.
	// The proxy environment does not exempt an empty host, so the test
	// client uses a transport without a proxy.
	portOnly := "http://" + srv.URL[strings.LastIndex(srv.URL, ":"):]
	var testCases = []Test{
		{"Root", srv.URL, []string{"/"}, "/"},
		{"Root with slash", srv.URL + "/", []string{"/"}, "/"},
		{"Root with prefix", srv.URL + "/plex", []string{"/"}, "/plex/"},
		{"Root with prefix and slash", srv.URL + "/plex/", []string{"/"}, "/plex/"},
		{"Endpoint", srv.URL, []string{"library", "sections"}, "/library/sections"},
		{"Endpoint with slash", srv.URL + "/", []string{"library", "sections"}, "/library/sections"},
		{"Endpoint with prefix", srv.URL + "/plex", []string{"library", "sections", "1", "refresh"}, "/plex/library/sections/1/refresh"},
		{"Endpoint with prefix and slash", srv.URL + "/plex/", []string{"emby", "System", "Info"}, "/plex/emby/System/Info"},
		{"Endpoint with userinfo", userinfo, []string{"triggers", "manual"}, "/triggers/manual"},
		{"Endpoint with port only", portOnly, []string{"library", "sections"}, "/library/sections"},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			got = ""
			c := mustNew(t, Config{BaseURL: tc.Base, Log: zerolog.Nop()})
			c.client.Transport = &http.Transport{}
			if err := c.Send(t.Context(), http.MethodGet, nil, tc.Elem...); err != nil {
				t.Fatalf("Send returned %v", err)
			}
			if got != tc.Want {
				t.Errorf("request path = %q, want %q", got, tc.Want)
			}
		})
	}
}

// TestNewRejectsBaseURL verifies New rejects unsupported schemes, missing hosts, queries, fragments, and malformed URLs
// without leaking credentials in the error.
func TestNewRejectsBaseURL(t *testing.T) {
	var testCases = map[string]string{
		"Query":        "http://user:secret@plex.invalid:32400?X-Plex-Token=token",
		"Empty query":  "http://user:secret@plex.invalid:32400/?",
		"Fragment":     "http://user:secret@plex.invalid:32400#secret",
		"No scheme":    "plex.invalid:32400",
		"Other scheme": "ftp://user:secret@plex.invalid",
		"No host":      "http://",
		"Opaque":       "http:plex.invalid:32400",
		"Invalid":      "http://user:secret@plex.invalid:port",
		"Empty":        "",
	}

	for name, raw := range testCases {
		t.Run(name, func(t *testing.T) {
			_, err := New(Config{BaseURL: raw})
			if err == nil {
				t.Fatal("New returned nil error")
			}
			if strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "token") {
				t.Errorf("error %q contains a credential", err)
			}
		})
	}
}

// TestRequestDoesNotChangeBaseURL verifies mutating request query params in Prepare does not mutate Client.base.
func TestRequestDoesNotChangeBaseURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()

	c := mustNew(t, Config{
		BaseURL: srv.URL + "/plex",
		Log:     zerolog.Nop(),
		Prepare: func(req *http.Request) {
			q := req.URL.Query()
			q.Set("ApiKey", "token")
			req.URL.RawQuery = q.Encode()
		},
	})
	if err := c.Send(t.Context(), http.MethodGet, url.Values{"path": {"/mnt"}}, "library"); err != nil {
		t.Fatalf("Send returned %v", err)
	}

	if got, want := c.base.String(), srv.URL+"/plex"; got != want {
		t.Errorf("base URL = %q after a request, want %q", got, want)
	}
}

// TestRedirectToOtherMethodIsUnavailable verifies a redirect that changes POST to GET fails with ErrTargetUnavailable
// without following the GET.
func TestRedirectToOtherMethodIsUnavailable(t *testing.T) {
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusMovedPermanently)
		}
	}))
	defer srv.Close()

	err := mustNew(t, Config{BaseURL: srv.URL, Log: zerolog.Nop()}).Send(t.Context(), http.MethodPost, nil, "old")
	if !errors.Is(err, autoscan.ErrTargetUnavailable) {
		t.Errorf("Got error %v, want %v", err, autoscan.ErrTargetUnavailable)
	}
	if len(methods) != 1 {
		t.Errorf("server got %v, want only the POST", methods)
	}
}

// TestCheckRedirect verifies redirect rules for same-host, case-insensitive host, HTTP-to-HTTPS upgrade, downgrade,
// port changes, and method changes.
func TestCheckRedirect(t *testing.T) {
	var testCases = []struct {
		Name    string
		From    string
		To      string
		Method  string
		WantErr bool
	}{
		{"Same host and port", "http://plex.invalid:32400/old", "http://plex.invalid:32400/new", http.MethodGet, false},
		{"Upgrade to https", "http://plex.invalid/old", "https://plex.invalid/new", http.MethodGet, false},
		{"Upgrade to https with default ports", "http://plex.invalid:80/old", "https://plex.invalid:443/new", http.MethodGet, false},
		{"Host in other case", "http://Plex.invalid:32400/old", "http://plex.invalid:32400/new", http.MethodGet, false},
		{"Default port left out", "http://plex.invalid:80/old", "http://plex.invalid/new", http.MethodGet, false},
		{"Other host", "http://plex.invalid/", "http://other.invalid/", http.MethodGet, true},
		{"Non-default HTTPS port", "https://plex.invalid/", "https://plex.invalid:8443/", http.MethodGet, true},
		{"Other port", "http://plex.invalid:32400/", "http://plex.invalid:8080/", http.MethodGet, true},
		{"Downgrade to http", "https://plex.invalid/", "http://plex.invalid/", http.MethodGet, true},
		{"Other method", "http://plex.invalid/old", "http://plex.invalid/new", http.MethodPost, true},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			first := httptest.NewRequest(http.MethodGet, tc.From, nil)
			next := httptest.NewRequest(tc.Method, tc.To, nil)
			if err := checkRedirect(next, []*http.Request{first}); (err != nil) != tc.WantErr {
				t.Errorf("checkRedirect = %v, want error %v", err, tc.WantErr)
			}
		})
	}
}

// TestCheckRedirectRefusesLaterDowngrade verifies a multi-hop redirect chain cannot downgrade from HTTPS back to HTTP.
func TestCheckRedirectRefusesLaterDowngrade(t *testing.T) {
	via := []*http.Request{
		httptest.NewRequest(http.MethodGet, "http://plex.invalid/old", nil),
		httptest.NewRequest(http.MethodGet, "https://plex.invalid/new", nil),
	}
	next := httptest.NewRequest(http.MethodGet, "http://plex.invalid/final", nil)
	if err := checkRedirect(next, via); err == nil {
		t.Error("checkRedirect followed a redirect from https back to http")
	}
}

// TestRedirectToOtherPortIsUnavailable verifies redirects to a different port fail as unavailable without leaking headers.
func TestRedirectToOtherPortIsUnavailable(t *testing.T) {
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		leaked = r.Header.Get("X-Token")
	}))
	defer other.Close()
	// Both servers listen on 127.0.0.1, on different ports.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, http.StatusFound)
	}))
	defer srv.Close()

	c := mustNew(t, Config{
		BaseURL: srv.URL,
		Log:     zerolog.Nop(),
		Prepare: func(req *http.Request) { req.Header.Set("X-Token", "token") },
	})
	if err := c.Send(t.Context(), http.MethodGet, nil); !errors.Is(err, autoscan.ErrTargetUnavailable) {
		t.Errorf("Got error %v, want %v", err, autoscan.ErrTargetUnavailable)
	}
	if leaked != "" {
		t.Error("the token reached the other host")
	}
}

// TestRedirectOnSameHostIsFollowed verifies a same-host same-method redirect succeeds and preserves auth headers.
func TestRedirectOnSameHostIsFollowed(t *testing.T) {
	var gotToken string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/old" {
			http.Redirect(w, r, "/new", http.StatusMovedPermanently)
			return
		}
		gotToken = r.Header.Get("X-Token")
	}))
	defer srv.Close()

	c := mustNew(t, Config{
		BaseURL: srv.URL,
		Log:     zerolog.Nop(),
		Prepare: func(req *http.Request) { req.Header.Set("X-Token", "token") },
	})
	if err := c.Send(t.Context(), http.MethodGet, nil, "old"); err != nil {
		t.Fatalf("Send returned %v", err)
	}
	if gotToken != "token" {
		t.Errorf("X-Token after the redirect = %q, want token", gotToken)
	}
}

// TestSendReusesKeepAliveConnection verifies draining response bodies lets consecutive Send calls reuse one TCP connection.
func TestSendReusesKeepAliveConnection(t *testing.T) {
	var mu sync.Mutex
	var addrs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		addrs = append(addrs, r.RemoteAddr)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ServerName":"Emby","Version":"4.8.0"}`))
	}))
	defer srv.Close()

	c := mustNew(t, Config{BaseURL: srv.URL, Log: zerolog.Nop()})
	c.client.Transport = &http.Transport{}
	for range 2 {
		if err := c.Send(t.Context(), http.MethodGet, nil, "System", "Info"); err != nil {
			t.Fatalf("Send returned %v", err)
		}
	}
	mu.Lock()
	got := append([]string(nil), addrs...)
	mu.Unlock()
	if len(got) != 2 || got[0] != got[1] {
		t.Errorf("Remote addresses = %v, want one reused keep-alive connection", got)
	}
}

// TestGetJSONRejectsOversizedResponse verifies GetJSON accepts bodies up to maxResponseBytes and rejects larger payloads
// or trailing tails without marking the target unavailable.
func TestGetJSONRejectsOversizedResponse(t *testing.T) {
	t.Run("Accepts response at limit", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`"` + strings.Repeat("a", maxResponseBytes-2) + `"`))
		}))
		defer srv.Close()

		c := mustNew(t, Config{BaseURL: srv.URL, Log: zerolog.Nop()})
		var out string
		if err := c.GetJSON(t.Context(), &out); err != nil {
			t.Fatalf("GetJSON returned %v for response at limit", err)
		}
		if len(out) != maxResponseBytes-2 {
			t.Errorf("decoded %d bytes, want %d", len(out), maxResponseBytes-2)
		}
	})

	t.Run("Rejects response above limit", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`"`))
			chunk := strings.Repeat("a", 64<<10)
			for written := 0; written <= maxResponseBytes; written += len(chunk) {
				_, _ = w.Write([]byte(chunk))
			}
			_, _ = w.Write([]byte(`"`))
		}))
		defer srv.Close()

		c := mustNew(t, Config{BaseURL: srv.URL, Log: zerolog.Nop()})
		var out string
		err := c.GetJSON(t.Context(), &out)
		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("GetJSON returned %v, want a response size limit error", err)
		}
		if errors.Is(err, autoscan.ErrTargetUnavailable) {
			t.Errorf("GetJSON returned ErrTargetUnavailable for an oversized response: %v", err)
		}
	})

	t.Run("Rejects small JSON value with oversized tail", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{}`))
			chunk := strings.Repeat(" ", 64<<10)
			for written := 2; written <= maxResponseBytes; written += len(chunk) {
				_, _ = w.Write([]byte(chunk))
			}
		}))
		defer srv.Close()

		c := mustNew(t, Config{BaseURL: srv.URL, Log: zerolog.Nop()})
		var out struct{}
		err := c.GetJSON(t.Context(), &out)
		if err == nil || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("GetJSON returned %v, want a response size limit error", err)
		}
		if errors.Is(err, autoscan.ErrTargetUnavailable) {
			t.Errorf("GetJSON returned ErrTargetUnavailable for an oversized tail: %v", err)
		}
	})
}

// roundTripFunc adapts a function to http.RoundTripper for tests.
type roundTripFunc func(*http.Request) (*http.Response, error)

// RoundTrip invokes f with r.
func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

// countingBody wraps an io.Reader to count bytes read and record Close calls.
type countingBody struct {
	r      io.Reader
	read   int64
	closed bool
}

// Read delegates to the underlying reader and adds the read byte count to b.read.
func (b *countingBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	b.read += int64(n)
	return n, err
}

// Close marks countingBody as closed and returns nil.
func (b *countingBody) Close() error {
	b.closed = true
	return nil
}

// TestGetJSONStopsReadingAtResponseLimit verifies GetJSON stops reading at maxResponseBytes+1 and closes the body on overflow.
func TestGetJSONStopsReadingAtResponseLimit(t *testing.T) {
	cases := []struct {
		name string
		body func() io.Reader
	}{
		{
			name: "Oversized JSON string",
			body: func() io.Reader {
				return io.MultiReader(
					strings.NewReader(`"`),
					strings.NewReader(strings.Repeat("a", maxResponseBytes+128<<10)),
					strings.NewReader(`"`),
				)
			},
		},
		{
			name: "Small JSON value with oversized tail",
			body: func() io.Reader {
				return io.MultiReader(
					strings.NewReader(`{}`),
					strings.NewReader(strings.Repeat(" ", maxResponseBytes+128<<10)),
				)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := &countingBody{r: tc.body()}
			c := mustNew(t, Config{BaseURL: "http://example.invalid", Log: zerolog.Nop()})
			c.client.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Body:       body,
					Request:    r,
				}, nil
			})

			var out any
			err := c.GetJSON(t.Context(), &out)
			if err == nil || !strings.Contains(err.Error(), "exceeds") {
				t.Fatalf("GetJSON returned %v, want response size limit error", err)
			}
			if !body.closed {
				t.Error("response body was not closed after overflow")
			}
			if body.read > maxResponseBytes+1 {
				t.Errorf("read %d bytes after overflow, want at most %d", body.read, maxResponseBytes+1)
			}
		})
	}
}

// TestCheckToken verifies CheckToken accepts spaces and rejects tabs, DEL, and double quotes.
func TestCheckToken(t *testing.T) {
	for _, tc := range []struct {
		token string
		valid bool
	}{
		{"a b", true},
		{"a\tb", false},
		{"a\x7fb", false},
		{`a"b`, false},
	} {
		if err := CheckToken(tc.token); (err == nil) != tc.valid {
			t.Errorf("CheckToken(%q) = %v, want valid=%v", tc.token, err, tc.valid)
		}
	}
}

// TestPostJSONReturnsEncodingFailure verifies PostJSON returns JSON marshaling errors without sending an HTTP request.
func TestPostJSONReturnsEncodingFailure(t *testing.T) {
	c := mustNew(t, Config{BaseURL: "http://example.invalid"})
	c.client.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("sent a request after JSON encoding failed")
	})
	var encodingErr *json.UnsupportedTypeError
	if err := c.PostJSON(t.Context(), make(chan int)); !errors.As(err, &encodingErr) {
		t.Errorf("PostJSON = %v, want the JSON encoding error", err)
	}
}

// TestRedirectLimit verifies checkRedirect rejects redirect chains reaching maxRedirects.
func TestRedirectLimit(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "http://plex.invalid/", nil)
	var via []*http.Request
	for range 10 {
		via = append(via, req)
	}
	if err := checkRedirect(req, via); err == nil {
		t.Error("Followed a redirect after the tenth request")
	}
}
