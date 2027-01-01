package inotify

import (
	"context"
	"errors"
	"testing"

	"github.com/l3uddz/autoscan"
)

// TestGetPathObject verifies longest-prefix matching, boundary checks, and tie-breaking for watched paths.
func TestGetPathObject(t *testing.T) {
	type Test struct {
		Name     string
		Paths    []string
		Event    string
		WantPath string
		WantErr  bool
	}

	var testCases = []Test{
		{
			Name:     "Matches a file below the watched path",
			Paths:    []string{"/mnt/tv"},
			Event:    "/mnt/tv/Show/episode.mkv",
			WantPath: "/mnt/tv",
		},
		{
			Name:     "Matches the watched path itself",
			Paths:    []string{"/mnt/tv"},
			Event:    "/mnt/tv",
			WantPath: "/mnt/tv",
		},
		{
			Name:    "Does not match a sibling that shares the prefix",
			Paths:   []string{"/mnt/tv"},
			Event:   "/mnt/tv2/Show/episode.mkv",
			WantErr: true,
		},
		{
			Name:     "Matches the sibling path, not the shorter prefix",
			Paths:    []string{"/mnt/tv", "/mnt/tv2"},
			Event:    "/mnt/tv2/Show/episode.mkv",
			WantPath: "/mnt/tv2",
		},
		{
			Name:     "Prefers the longest nested path when it is listed last",
			Paths:    []string{"/mnt", "/mnt/tv"},
			Event:    "/mnt/tv/Show/episode.mkv",
			WantPath: "/mnt/tv",
		},
		{
			Name:     "Prefers the longest nested path when it is listed first",
			Paths:    []string{"/mnt/tv", "/mnt"},
			Event:    "/mnt/tv/Show/episode.mkv",
			WantPath: "/mnt/tv",
		},
		{
			Name:     "The first rule wins when two paths name the same directory",
			Paths:    []string{"/mnt/tv/", "/mnt/tv"},
			Event:    "/mnt/tv/Show",
			WantPath: "/mnt/tv/",
		},
		{
			Name:     "Matches a watched path with a trailing slash",
			Paths:    []string{"/mnt/tv/"},
			Event:    "/mnt/tv/Show/episode.mkv",
			WantPath: "/mnt/tv/",
		},
		{
			Name:     "Matches below the root path",
			Paths:    []string{"/"},
			Event:    "/mnt/tv/Show/episode.mkv",
			WantPath: "/",
		},
		{
			Name:     "Matches a file in the current directory",
			Paths:    []string{"."},
			Event:    "./movie.mkv",
			WantPath: ".",
		},
		{
			Name:    "Does not match the parent of the current directory",
			Paths:   []string{"."},
			Event:   "../movie.mkv",
			WantErr: true,
		},
		{
			Name:    "Does not match an absolute path for a relative root",
			Paths:   []string{"."},
			Event:   "/mnt/tv/Show/episode.mkv",
			WantErr: true,
		},
		{
			Name:     "Matches a name that starts with two dots",
			Paths:    []string{"/mnt/tv"},
			Event:    "/mnt/tv/..Show/episode.mkv",
			WantPath: "/mnt/tv",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			d := Trigger{}
			for _, p := range tc.Paths {
				d.paths = append(d.paths, &path{Path: p})
			}

			got, err := d.getPathObject(tc.Event)
			if tc.WantErr {
				if err == nil {
					t.Fatalf("Got path %q, want an error", got.Path)
				}
				return
			}

			if err != nil {
				t.Fatalf("Got error %v, want path %q", err, tc.WantPath)
			}

			if got.Path != tc.WantPath {
				t.Errorf("Got path %q, want %q", got.Path, tc.WantPath)
			}
		})
	}
}

// TestNewRejectsEmptyPath verifies New returns errEmptyPath when any configured path entry is empty.
func TestNewRejectsEmptyPath(t *testing.T) {
	c := Config{Paths: []PathConfig{{Path: "/mnt/tv"}, {}}}
	if _, err := New(c, func(context.Context, ...autoscan.Scan) error { return nil }); !errors.Is(err, errEmptyPath) {
		t.Errorf("New returned %v, want %v", err, errEmptyPath)
	}
}

// TestNewDoesNotMutatePathRuleSlices verifies combining path and trigger rules does not overwrite caller slice capacity.
func TestNewDoesNotMutatePathRuleSlices(t *testing.T) {
	pathRewrites := make([]autoscan.Rewrite, 1, 2)
	pathRewrites[0] = autoscan.Rewrite{From: "^/a/", To: "/b/"}
	sentinel := pathRewrites[:2]
	sentinel[1] = autoscan.Rewrite{From: "keep", To: "keep"}

	c := Config{
		Rewrite: []autoscan.Rewrite{{From: "^/c/", To: "/d/"}},
		Paths:   []PathConfig{{Path: "/mnt/tv", Rewrite: pathRewrites}},
	}
	if _, err := New(c, func(context.Context, ...autoscan.Scan) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if sentinel[1].From != "keep" {
		t.Errorf("New mutated spare capacity of path Rewrite slice: got %+v", sentinel[1])
	}
}
