package readarr

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan/triggers/webhook"
)

// bookEvent is the embedded Readarr webhook JSON template used by Rapid tests.
//
//go:embed testdata/book-event.json.tmpl
var bookEvent string

// TestRapidBookFilesOnlyProduceDownloadFolders verifies Readarr returns parent folders only for case-insensitive
// Download events, returns ErrMissingFields for empty downloads, and ignores Grab events.
func TestRapidBookFilesOnlyProduceDownloadFolders(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		roots := rapid.SliceOfN(rapid.SampledFrom([]string{"/books/", "D:/Books/", `\\nas\Books\`, `C:\Books\`}), 0, 8).Draw(t, "roots")
		files := make([]map[string]string, len(roots))
		var want []string
		for i, root := range roots {
			dir := fmt.Sprintf("%sBook %d", root, i)
			files[i] = map[string]string{"path": dir + root[len(root)-1:] + "vol.epub"}
			want = append(want, dir)
		}
		raw, err := json.Marshal(files)
		if err != nil {
			t.Fatal(err)
		}
		for _, kind := range []string{"dOwNlOaD", "Grab"} {
			body := fmt.Sprintf(bookEvent, kind, raw)
			event, err := parse(httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
			switch {
			case kind == "Grab":
				if err != nil || len(event.Folders) != 0 {
					t.Fatalf("Grab produced %v, %v", event, err)
				}
			case len(files) == 0:
				if !errors.Is(err, webhook.ErrMissingFields) {
					t.Fatalf("empty download error %v", err)
				}
			case err != nil || !slices.Equal(event.Folders, want):
				t.Fatalf("folders %q, %v, want %q", event.Folders, err, want)
			}
		}
	})
}
