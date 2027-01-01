package manual

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"testing"

	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan"
)

// TestRapidManualBatchIsAtomic verifies any invalid dir rejects the entire batch with HTTP 400 and queues nothing, while
// valid batches deduplicate cleaned, rewritten folders with the configured priority.
func TestRapidManualBatchIsAtomic(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		names := rapid.SliceOfN(rapid.SampledFrom([]string{"A + B", "A&B", "?next=2", "秋", "100%"}), 1, 8).Draw(t, "names")
		priority := rapid.IntRange(-10, 100).Draw(t, "priority")
		var dirs, want []string
		for _, name := range names {
			dirs = append(dirs, "/mnt/tmp/../"+name+"/")
			if !slices.Contains(want, name) {
				want = append(want, name)
			}
		}
		invalid := rapid.SampledFrom([]string{"", "relative", "C:", `C:TV\Show`}).Draw(t, "invalid")
		index := rapid.IntRange(0, len(dirs)).Draw(t, "index")
		var got []string
		cfg := Config{Priority: priority, Rewrite: []autoscan.Rewrite{{From: "^/mnt/", To: "/local/"}}}
		h, err := New(cfg, func(_ context.Context, scans ...autoscan.Scan) error {
			for _, s := range scans {
				if s.Priority != priority {
					t.Fatalf("priority %d, want %d", s.Priority, priority)
				}
				got = append(got, s.Folder)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		post := func(paths []string) int {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/?"+url.Values{"dir": paths}.Encode(), nil))
			return w.Code
		}
		if code := post(slices.Insert(slices.Clone(dirs), index, invalid)); code != 400 || len(got) != 0 {
			t.Fatalf("invalid batch: HTTP %d, queued %q", code, got)
		}
		for i := range want {
			want[i] = "/local/" + want[i]
		}
		if code := post(dirs); code != 200 || !slices.Equal(got, want) {
			t.Fatalf("HTTP %d: scans %q, want %q", code, got, want)
		}
	})
}
