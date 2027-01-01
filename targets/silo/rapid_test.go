package silo

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"

	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan"
)

// TestRapidDeletionNeverScansALibraryRoot verifies deleted folders fall back to parent scans only below a library root
// and return ErrNoLibrary or ErrFolderMissing when nothing can be scanned.
func TestRapidDeletionNeverScansALibraryRoot(t *testing.T) {
	var active atomic.Pointer[fakeSilo]
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active.Load().handler().ServeHTTP(w, r)
	}))
	defer srv.Close()
	rapid.Check(t, func(t *rapid.T) {
		kinds := rapid.SliceOfN(rapid.SampledFrom([]string{"disabled", "broad", "nested"}), 1, 6).Draw(t, "library types")
		parent := "/TV/" + rapid.StringMatching(`[a-zA-Z0-9]{1,10}`).Draw(t, "show")
		server := fakeSilo{folders: []string{parent}}
		var want []string
		wantErr := autoscan.ErrNoLibrary
		for i, kind := range kinds {
			lib := fakeLibrary{ID: i + 1, Name: "TV", Paths: []string{"/TV"}, Enabled: kind != "disabled"}
			switch kind {
			case "broad":
				want = append(want, fmt.Sprintf("%d subtree %s", lib.ID, parent))
				wantErr = nil
			case "nested":
				lib.Paths = rapid.Permutation([]string{"/TV", parent}).Draw(t, "root order")
				if len(want) == 0 {
					wantErr = autoscan.ErrFolderMissing
				}
			}
			server.libraries = append(server.libraries, lib)
		}
		active.Store(&server)
		target, err := New(t.Context(), Config{URL: srv.URL, Token: testToken, Verbosity: "error"})
		if err != nil {
			t.Fatal(err)
		}
		err = target.Scan(t.Context(), autoscan.Scan{Folder: parent + "/Deleted"})
		server.mu.Lock()
		defer server.mu.Unlock()
		if !errors.Is(err, wantErr) || !slices.Equal(server.scans, want) {
			t.Fatalf("scans %q, %v, want %q, %v", server.scans, err, want, wantErr)
		}
	})
}
