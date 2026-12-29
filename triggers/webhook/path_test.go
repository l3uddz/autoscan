package webhook

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// Splitting a file path between the base folder and the relative file at
// any directory boundary must give the same parent.
func TestFileFolderKeepsWindowsParent(t *testing.T) {
	roots := rapid.SampledFrom([]string{
		`C:\`, "C:/", `\\nas\TV\`, `\\nas/TV/`,
		`\\?\C:\`, `\\?\C:/`, `\\.\D:\`, `\\?\UNC\nas\TV\`, `\\?\UNC/nas/TV/`,
	})
	names := rapid.SampledFrom([]string{"Show", "Season 1", "Film & TV", "Été", "映画"})

	rapid.Check(t, func(t *rapid.T) {
		root := roots.Draw(t, "root")
		sep := root[len(root)-1:]
		dirs := rapid.SliceOfN(names, 1, 6).Draw(t, "directories")
		split := rapid.IntRange(0, len(dirs)).Draw(t, "split")
		fileSep := rapid.SampledFrom([]string{"/", `\`}).Draw(t, "file separator")

		base := root + strings.Join(dirs[:split], sep)
		relative := strings.Join(append(dirs[split:], "episode.mkv"), fileSep)
		want := root + strings.Join(dirs, sep)
		if got := FileFolder(base, relative); got != want {
			t.Fatalf("FileFolder(%q, %q) = %q, want %q", base, relative, got, want)
		}
	})
}
