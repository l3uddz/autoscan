package jellyfin

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"
	"pgregory.net/rapid"
)

// TestRapidTokenSurvivesProxyAuthentication verifies generated tokens and fixed proxy credentials survive URL and
// header encoding intact on System/Info requests.
func TestRapidTokenSurvivesProxyAuthentication(t *testing.T) {
	var received atomic.Pointer[http.Request]
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		received.Store(r.Clone(r.Context()))
	}))
	defer srv.Close()
	rapid.Check(t, func(t *rapid.T) {
		token := "key-" + rapid.StringMatching(`[a-z0-9&+%#=/]{1,20}`).Draw(t, "token")
		proxy := rapid.Bool().Draw(t, "basic auth proxy")
		base, err := url.Parse(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		if proxy {
			base.User = url.UserPassword("user", "a:b@+")
		}
		api, err := newAPIClient(base.JoinPath("base").String(), token, zerolog.Nop())
		if err != nil {
			t.Fatal(err)
		}
		if err := api.Available(t.Context()); err != nil {
			t.Fatal(err)
		}
		r := received.Swap(nil)
		if r == nil || r.URL.Path != "/base/System/Info" {
			t.Fatal("missing availability request")
		}
		if proxy {
			user, pass, ok := r.BasicAuth()
			if !ok || user != "user" || pass != "a:b@+" || r.URL.Query().Get("ApiKey") != token {
				t.Fatal("lost proxy credentials or API key")
			}
		} else if r.Header.Get("Authorization") != `MediaBrowser Token="`+token+`"` || r.URL.RawQuery != "" {
			t.Fatal("expected token only in the authorization header")
		}
	})
}
