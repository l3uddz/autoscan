package lidarr

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan"
)

// album is the embedded Lidarr Download webhook JSON template used by Rapid tests.
//
//go:embed testdata/album.json.tmpl
var album string

// TestRapidDownloadGroupsTracksAfterRewrite verifies Lidarr deduplicates rewritten album disc folders in first-seen order.
func TestRapidDownloadGroupsTracksAfterRewrite(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		discs := rapid.SliceOfN(rapid.IntRange(1, 4), 1, 15).Draw(t, "discs")
		tracks := make([]map[string]string, len(discs))
		var want []string
		for i, disc := range discs {
			root := rapid.SampledFrom([]string{"/media", "/music"}).Draw(t, "source")
			dir := fmt.Sprintf("/Album/CD %d", disc)
			tracks[i] = map[string]string{"path": fmt.Sprintf("%s%s/%d.flac", root, dir, i)}
			if !slices.Contains(want, dir) {
				want = append(want, dir)
			}
		}
		raw, err := json.Marshal(tracks)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		h, err := New(Config{Rewrite: []autoscan.Rewrite{{From: "^/(media|music)/", To: "/"}}}, func(_ context.Context, scans ...autoscan.Scan) error {
			for _, s := range scans {
				got = append(got, s.Folder)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(fmt.Sprintf(album, raw))))
		if w.Code != http.StatusOK || !slices.Equal(got, want) {
			t.Fatalf("HTTP %d: folders %q, want %q", w.Code, got, want)
		}
	})
}
