package plex

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/rs/zerolog"
	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan/targets/internal/media"
)

// TestRapidRefreshesEverySectionOnce verifies apiClient.Scan refreshes each unique section ID exactly once while
// preserving special characters in the path query parameter.
func TestRapidRefreshesEverySectionOnce(t *testing.T) {
	var mu sync.Mutex
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.URL.Path+" "+r.URL.Query().Get("path"))
	}))
	defer srv.Close()
	api, err := newAPIClient(srv.URL, "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		ids := rapid.SliceOfN(rapid.IntRange(1, 6), 1, 10).Draw(t, "section IDs")
		folder := "/TV/" + rapid.StringMatching(`[a-z +#&?%ü]{1,12}`).Draw(t, "folder")
		var libs []media.Library
		for _, id := range ids {
			libs = append(libs, media.NewLibrary(id, "TV", "/TV"))
		}
		mu.Lock()
		got = nil
		mu.Unlock()
		if err := api.Scan(t.Context(), folder, libs); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		var want []string
		slices.Sort(ids)
		for _, id := range slices.Compact(ids) {
			want = append(want, fmt.Sprintf("/library/sections/%d/refresh %s", id, folder))
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("requests %q, want %q", got, want)
		}
	})
}
