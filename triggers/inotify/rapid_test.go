package inotify

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/rs/zerolog"
	"pgregory.net/rapid"

	"github.com/l3uddz/autoscan"
)

// TestRapidEventUsesDeepestRoot verifies scanPath selects the deepest matching root regardless of PathConfig order and
// enforces exclude patterns.
func TestRapidEventUsesDeepestRoot(t *testing.T) {
	root := PathConfig{Path: "/incoming"}
	nested := PathConfig{Path: "/incoming/TV", Rewrite: []autoscan.Rewrite{{From: "^/incoming/TV/", To: "/series/"}}}
	rapid.Check(t, func(t *rapid.T) {
		tr, err := New(Config{
			Verbosity: "error",
			Paths:     rapid.Permutation([]PathConfig{root, nested}).Draw(t, "watch order"),
			Rewrite:   []autoscan.Rewrite{{From: "^/incoming/", To: "/all/"}},
			Include:   []string{"^/series/", "^/all/"},
			Exclude:   []string{`\.part$`},
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		name := rapid.StringMatching(`[a-zA-Z0-9]{1,10}`).Draw(t, "show")
		op := rapid.SampledFrom([]fsnotify.Op{fsnotify.Remove, fsnotify.Rename}).Draw(t, "event")
		for _, tc := range []struct{ folder, want string }{{"TV", "/series/"}, {"TV2", "/all/TV2/"}} {
			file := "/incoming/" + tc.folder + "/" + name + "/episode.mkv"
			got, ok := tr.scanPath(t.Context(), fsnotify.Event{Name: file, Op: op})
			if !ok || got != tc.want+name {
				t.Fatalf("%q queued %q, %v", file, got, ok)
			}
			if _, ok := tr.scanPath(t.Context(), fsnotify.Event{Name: file + ".part", Op: op}); ok {
				t.Fatal("queued excluded partial file")
			}
		}
	})
}

// TestRapidDebounceAndRetry verifies generated event gaps and callback failure counts follow exact debounce and capped
// exponential retry schedules.
func TestRapidDebounceAndRetry(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		gaps := rapid.SliceOfN(rapid.IntRange(0, 9), 0, 8).Draw(rt, "gaps in seconds")
		failures := rapid.IntRange(0, 8).Draw(rt, "failures")
		var attempts, want []time.Time
		synctest.Test(t, func(t *testing.T) {
			q := newQueue(t.Context(), func(_ context.Context, scans ...autoscan.Scan) error {
				for _, scan := range scans {
					attempts = append(attempts, scan.Time)
				}
				if len(attempts) <= failures {
					return errors.New("busy")
				}
				return nil
			}, zerolog.Nop(), 1)
			defer q.stop()
			q.inputs <- "/show"
			for _, gap := range gaps {
				time.Sleep(time.Duration(gap) * time.Second)
				synctest.Wait()
				q.inputs <- "/show"
			}
			want = []time.Time{time.Now().Add(10 * time.Second)}
			delays := []int{1, 2, 4, 8, 16, 32, 60, 60}
			for _, delay := range delays[:failures] {
				want = append(want, want[len(want)-1].Add(time.Duration(delay)*time.Second))
			}
			time.Sleep(time.Until(want[len(want)-1]) + time.Minute)
			synctest.Wait()
		})
		if !slices.Equal(attempts, want) {
			rt.Fatalf("attempts %v, want %v", attempts, want)
		}
	})
}
