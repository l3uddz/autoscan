package inotify

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/rs/zerolog"
)

// TestRetryDoublesDelayUntilSuccess verifies retry doubles backoff delays starting at watchRetryMin until try succeeds.
func TestRetryDoublesDelayUntilSuccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		failures := 3
		if !retry(t.Context(), zerolog.Nop(), "Failed", "/mnt/tv", func() error {
			if failures == 0 {
				return nil
			}
			failures--
			return errors.New("missing")
		}) {
			t.Fatal("retry returned false, want true")
		}

		if elapsed, want := time.Since(start), 35*time.Second; elapsed != want {
			t.Errorf("retry took %v, want %v for delays of 5s, 10s, and 20s", elapsed, want)
		}
	})
}

// TestRetryCapsDelay verifies exponential watch retry delays cap at watchRetryMax.
func TestRetryCapsDelay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var attempts []time.Time
		if !retry(t.Context(), zerolog.Nop(), "Failed", "/mnt/tv", func() error {
			attempts = append(attempts, time.Now())
			if len(attempts) < 9 {
				return errors.New("missing")
			}
			return nil
		}) {
			t.Fatal("retry returned false, want true")
		}

		if gap := attempts[8].Sub(attempts[7]); gap != watchRetryMax {
			t.Errorf("Last retry delay = %v, want %v", gap, watchRetryMax)
		}
	})
}

// TestRetryStopsWhenContextCancels verifies retry returns false immediately when ctx is canceled during backoff.
func TestRetryStopsWhenContextCancels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan bool, 1)
		go func() {
			done <- retry(ctx, zerolog.Nop(), "Failed", "/mnt/tv", func() error {
				return errors.New("missing")
			})
		}()

		synctest.Wait()
		start := time.Now()
		cancel()
		if ok := <-done; ok {
			t.Error("retry returned true after cancellation, want false")
		}
		if elapsed := time.Since(start); elapsed != 0 {
			t.Errorf("retry waited %v after cancellation, want immediate exit", elapsed)
		}
	})
}

// TestRootLostDuringSetupIsWatchedAgain verifies checkRootLoss requests another walk when a root is removed during initial setup.
func TestRootLostDuringSetupIsWatchedAgain(t *testing.T) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watcher.Close() })
	nested := &path{Path: "/mnt/tv/show"}
	nested.watching.Store(true)
	trigger := &Trigger{log: zerolog.Nop(), watcher: watcher, paths: []*path{{Path: "/mnt/tv"}, nested}}
	p := trigger.paths[0]

	// The walk starts, then the root is removed before the walk marks the
	// path as watched.
	losses := p.losses.Load()
	var restarted []*path
	trigger.rewatchLostRoot(fsnotify.Event{Name: "/mnt/tv", Op: fsnotify.Remove}, func(p *path) {
		restarted = append(restarted, p)
	})
	if len(restarted) != 1 || restarted[0] != nested {
		t.Fatal("only the previously watched nested root should restart immediately")
	}

	p.watching.Store(true)
	watched, again := checkRootLoss(p, losses)
	if watched || !again || p.watching.Load() {
		t.Errorf("checkRootLoss = %v, %v with watching %v, want false, true with watching false", watched, again, p.watching.Load())
	}
}

// TestRootLostAfterSetupStartsOneRetry verifies checkRootLoss avoids starting a duplicate retry when the event loop
// already cleared the watching flag.
func TestRootLostAfterSetupStartsOneRetry(t *testing.T) {
	trigger := &Trigger{log: zerolog.Nop(), paths: []*path{{Path: "/mnt/tv"}}}
	p := trigger.paths[0]

	// The walk marks the path, then the event loop handles the loss before
	// the walk checks the count. The event loop clears the mark and starts
	// the retry, so the walk must not start a second one.
	losses := p.losses.Load()
	p.watching.Store(true)
	p.losses.Add(1)
	if !p.watching.CompareAndSwap(true, false) {
		t.Fatal("the event loop could not clear the mark")
	}

	watched, again := checkRootLoss(p, losses)
	if watched || again {
		t.Errorf("checkRootLoss = %v, %v, want false, false: the event loop already started the retry", watched, again)
	}
}
