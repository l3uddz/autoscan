package httpapi

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan"
)

// TestRapidHTTPFailureClassification verifies generated HTTP status codes in 200..599 map to the expected ResponseError
// and ErrTargetUnavailable classification.
func TestRapidHTTPFailureClassification(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code, _ := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/"))
		w.WriteHeader(code)
	}))
	defer srv.Close()
	c := mustNew(t, Config{BaseURL: srv.URL})
	rapid.Check(t, func(t *rapid.T) {
		code := rapid.IntRange(200, 599).Draw(t, "status")
		err := c.Send(t.Context(), http.MethodGet, nil, strconv.Itoa(code))
		if code < 300 {
			if err != nil {
				t.Fatal(err)
			}
			return
		}
		var response *ResponseError
		if !errors.As(err, &response) || response.StatusCode != code {
			t.Fatalf("HTTP %d: %v", code, err)
		}
		want := code == 404 || code == 408 || code == 429 || (code/100 == 5 && code != 501)
		if errors.Is(err, autoscan.ErrTargetUnavailable) != want {
			t.Fatalf("HTTP %d: %v, want unavailable %v", code, err, want)
		}
	})
}

// TestRapidRedactCredentials verifies RedactText masks plain, encoded, contained, and overlapping token/password pairs.
func TestRapidRedactCredentials(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		suffix := rapid.StringMatching(`[a-z0-9+.%& /é]{1,8}`).Draw(t, "token suffix")
		token := "key" + suffix
		password := rapid.SampledFrom([]string{"pw/" + token, token + "/pw", "private", suffix + "/pw"}).Draw(t, "password")
		overlap := password == suffix+"/pw"
		if rapid.Bool().Draw(t, "swap") {
			token, password = password, token
		}
		u := url.URL{Scheme: "https", Host: "example.test", User: url.UserPassword("user", password)}
		c, err := New(Config{BaseURL: u.String()})
		if err != nil {
			t.Fatal(err)
		}
		detail := token + " | " + password + " | " + url.QueryEscape(token) + " | " + url.PathEscape(password)
		if got := c.RedactText(detail, token); got != "xxxxx | xxxxx | xxxxx | xxxxx" {
			t.Fatalf("redacted response %q", got)
		}
		if overlap {
			joined := "key" + suffix + "/pw"
			if got := c.RedactText(joined+" | "+url.QueryEscape(joined), token); got != "xxxxx | xxxxx" {
				t.Fatalf("redacted overlap %q", got)
			}
		}
	})
}
