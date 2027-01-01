package webhook

import (
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// Splitting a file path between the base folder and the relative file at
// any directory boundary must give the same parent.
func TestRapidFileFolderKeepsWindowsParent(t *testing.T) {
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

// TestRapidCleanCannotEscapeVolume verifies excessive ".." segments clamp ParentFolder at the Unix, drive, UNC, or
// device volume root.
func TestRapidCleanCannotEscapeVolume(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		volume := rapid.SampledFrom([]string{"/", "C:/", `D:\`, `\\srv\share`, `\\?\UNC\srv\share`, `\\?\D:\`}).Draw(t, "volume")
		sep := "/"
		if strings.Contains(volume, `\`) {
			sep = `\`
		}
		dirs := rapid.SliceOfN(rapid.SampledFrom([]string{"season", "A", "映画", ".", "..", ""}), 0, 16).Draw(t, "folders")
		// More ascents than directories must leave the file at the volume root.
		file := volume + sep + strings.Join(dirs, sep) + strings.Repeat(sep+"..", len(dirs)+1) + sep + "episode.mkv"
		if got := ParentFolder(file); got != volume {
			t.Fatalf("parent of %q = %q, want %q", file, got, volume)
		}
	})
}
