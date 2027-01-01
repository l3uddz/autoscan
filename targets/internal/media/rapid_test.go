package media

import (
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan/triggers/webhook"
)

// TestRapidWebhookFoldersMatchLibraryBoundaries verifies webhook-derived folders match root and child libraries across
// Unix, Windows, and UNC roots without matching sibling prefixes.
func TestRapidWebhookFoldersMatchLibraryBoundaries(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		root := rapid.SampledFrom([]string{"/", "D:/", `D:\`, `\\server/`, `\\server\`, `\\?\UNC/nas/`}).Draw(t, "root")
		sep := root[len(root)-1:]
		dirs := rapid.SliceOfN(rapid.SampledFrom([]string{"TV", "電影", "Season 2", "Shows"}), 1, 6).Draw(t, "directories")
		base := root + strings.Join(dirs, sep)
		libs := []Library{NewLibrary(1, "Root", base), NewLibrary(2, "Similar", base+"2"), NewLibrary(3, "Child", base+sep+"Extras")}
		folder := webhook.FileFolder(base, "Extras/film.mkv")
		if got := Names(matching(libs, folder)); !slices.Equal(got, []string{"Root", "Child"}) {
			t.Fatalf("matches for %q: %q", folder, got)
		}
		if got := Names(matching(libs, base)); !slices.Equal(got, []string{"Root"}) {
			t.Fatalf("matches for root %q: %q", base, got)
		}
		if got := matching(libs, base+"3"+sep+"Extras"); len(got) != 0 {
			t.Fatalf("matched sibling: %v", got)
		}
	})
}
