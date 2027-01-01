package radarr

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

// batchRename is the embedded Radarr Rename webhook JSON template used by Rapid tests.
//
//go:embed testdata/batch-rename.json.tmpl
var batchRename string

// TestRapidRenameScansEachOldAndNewFolderOnce verifies Radarr Rename events emit the movie folder and each distinct
// previous folder exactly once.
func TestRapidRenameScansEachOldAndNewFolderOnce(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		old := rapid.SliceOfN(rapid.SampledFrom([]string{"/Old", "/New", "/New/Extras", "/西部"}), 0, 10).Draw(t, "previous folders")
		files := make([]map[string]string, len(old))
		want := []string{"/New"}
		for i, dir := range old {
			files[i] = map[string]string{"previousPath": fmt.Sprintf("%s/%d.mkv", dir, i)}
			if !slices.Contains(want, dir) {
				want = append(want, dir)
			}
		}
		raw, err := json.Marshal(files)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		h, err := New(Config{}, func(_ context.Context, scans ...autoscan.Scan) error {
			for _, s := range scans {
				got = append(got, s.Folder)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		body := fmt.Sprintf(batchRename, "/New", raw)
		h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
		if w.Code != http.StatusOK || !slices.Equal(got, want) {
			t.Fatalf("HTTP %d, got %q, want %q", w.Code, got, want)
		}
	})
}
