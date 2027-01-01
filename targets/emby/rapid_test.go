package emby

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"
	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan/targets/internal/media"
)

// TestRapidSelectableFoldersKeepLibraryNames verifies Libraries flattens generated Emby subfolder trees while preserving
// library names and trailing slashes.
func TestRapidSelectableFoldersKeepLibraryNames(t *testing.T) {
	var libraries atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/proxy/emby/Library/SelectableMediaFolders" || r.Header.Get("X-Emby-Token") != "test" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(libraries.Load())
	}))
	defer srv.Close()
	api, err := newAPIClient(srv.URL+"/proxy", "test", zerolog.Nop())
	if err != nil {
		t.Fatal(err)
	}
	rapid.Check(t, func(t *rapid.T) {
		sizes := rapid.SliceOfN(rapid.IntRange(0, 4), 1, 5).Draw(t, "folders per library")
		var response []map[string]any
		var want []media.Library
		for i, size := range sizes {
			name := fmt.Sprintf("Video %d", i)
			var folders []map[string]string
			for j := range size {
				path := fmt.Sprintf("/video/%d/Été %d", i, j)
				folders = append(folders, map[string]string{"Path": path})
				want = append(want, media.Library{Name: name, Path: path + "/"})
			}
			response = append(response, map[string]any{"Name": name, "SubFolders": folders})
		}
		libraries.Store(response)
		got, err := api.Libraries(t.Context())
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("libraries %v, %v, want %v", got, err, want)
		}
	})
}
