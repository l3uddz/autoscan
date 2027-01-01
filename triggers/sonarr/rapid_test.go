package sonarr

import (
	"context"
	_ "embed"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan"
)

// fileEvent is the embedded Sonarr Download/EpisodeFileDelete JSON template used by Rapid tests.
//
//go:embed testdata/file-event.json.tmpl
var fileEvent string

// TestRapidDriveRelativeDownload verifies bare drive-letter paths return HTTP 400 unless a rewrite makes them absolute.
func TestRapidDriveRelativeDownload(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		drive := rapid.StringMatching(`[a-zA-Z]:`).Draw(t, "drive")
		kind := rapid.SampledFrom([]string{"Download", "episodeFileDelete"}).Draw(t, "event")
		dir := rapid.SampledFrom([]string{"", ".", "Season 1", "字幕"}).Draw(t, "directory")
		file := "episode.mkv"
		if dir != "" {
			file = dir + rapid.SampledFrom([]string{"/", `\`}).Draw(t, "separator") + file
		}
		body := fmt.Sprintf(fileEvent, kind, drive, file)
		for _, rewrite := range []bool{false, true} {
			var cfg Config
			if rewrite {
				cfg.Rewrite = []autoscan.Rewrite{{From: "^" + drive, To: "/tv/"}}
			}
			var scans []autoscan.Scan
			h, err := New(cfg, func(_ context.Context, batch ...autoscan.Scan) error { scans = append(scans, batch...); return nil })
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
			if rewrite {
				if w.Code != http.StatusOK || len(scans) != 1 || scans[0].Folder != "/tv/"+dir {
					t.Fatalf("with rewrite: HTTP %d, scans %v", w.Code, scans)
				}
			} else if w.Code != http.StatusBadRequest || len(scans) != 0 {
				t.Fatalf("without rewrite: HTTP %d, scans %v", w.Code, scans)
			}
		}
	})
}
