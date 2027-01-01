//go:build linux

package inotify

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/rs/zerolog"

	"github.com/l3uddz/autoscan"
)

// newWatchingDaemon returns a trigger that watches root with no rewrite and
// no filter.
func newWatchingDaemon(t *testing.T, root string) *Trigger {
	t.Helper()

	rewriter, err := autoscan.NewRewriter(nil)
	if err != nil {
		t.Fatal(err)
	}

	filterer, err := autoscan.NewFilterer(nil, nil)
	if err != nil {
		t.Fatal(err)
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watcher.Close() })

	d := &Trigger{
		paths:   []*path{{Path: root, Rewriter: rewriter, Allowed: filterer}},
		watcher: watcher,
		log:     zerolog.Nop(),
	}

	if _, err := d.watchTree(t.Context(), root); err != nil {
		t.Fatal(err)
	}

	return d
}

// receiveScans handles the events of d until no event arrives for a short
// time. It returns the paths that the events would queue.
func receiveScans(t *testing.T, d *Trigger) []string {
	t.Helper()

	var scans []string
	for {
		select {
		case event := <-d.watcher.Events:
			d.rewatchLostRoot(event, func(p *path) { go d.watchPath(t.Context(), p) })
			if name, ok := d.scanPath(t.Context(), event); ok {
				scans = append(scans, name)
			}
		case err := <-d.watcher.Errors:
			t.Fatal(err)
		case <-time.After(500 * time.Millisecond):
			return scans
		}
	}
}

// mkdirAll creates path and its parent directories or fails t.
func mkdirAll(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
}

// writeFile creates an empty file at path or fails t.
func writeFile(t *testing.T, path string) {
	t.Helper()

	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// rename moves the path from onto to, failing t on error.
func rename(t *testing.T, from, to string) {
	t.Helper()

	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// assertWatched reports an error on t if any path in paths is missing from d.watcher's watch list.
func assertWatched(t *testing.T, d *Trigger, paths ...string) {
	t.Helper()

	watched := d.watcher.WatchList()
	for _, p := range paths {
		if !slices.Contains(watched, p) {
			t.Errorf("Directory %q is not watched, watched: %q", p, watched)
		}
	}
}

// TestScanPathMovedDirectoryWithFiles verifies moving a populated directory whose name contains a dot scans and watches
// the moved directory itself rather than its parent.
func TestScanPathMovedDirectoryWithFiles(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	d := newWatchingDaemon(t, root)

	// The name has a dot, so the file extension heuristic would pick the parent.
	src := filepath.Join(outside, "Show.S01")
	mkdirAll(t, filepath.Join(src, "Season 1"))
	writeFile(t, filepath.Join(src, "Season 1", "episode.mkv"))

	dst := filepath.Join(root, "Show.S01")
	rename(t, src, dst)

	scans := receiveScans(t, d)
	if want := []string{dst}; !slices.Equal(scans, want) {
		t.Errorf("Got scans %q, want %q", scans, want)
	}

	assertWatched(t, d, dst, filepath.Join(dst, "Season 1"))
}

// TestScanPathEmptyNewDirectory verifies moving an empty directory tree installs watches without emitting a scan until a
// file is created inside it.
func TestScanPathEmptyNewDirectory(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	d := newWatchingDaemon(t, root)

	src := filepath.Join(outside, "Show")
	mkdirAll(t, filepath.Join(src, "Season 1"))

	dst := filepath.Join(root, "Show")
	rename(t, src, dst)

	if scans := receiveScans(t, d); len(scans) != 0 {
		t.Errorf("Got scans %q, want none", scans)
	}

	season := filepath.Join(dst, "Season 1")
	assertWatched(t, d, dst, season)

	// A file added later gets a scan of its directory from its own event.
	writeFile(t, filepath.Join(season, "episode.mkv"))

	scans := receiveScans(t, d)
	if want := []string{season}; !slices.Equal(scans, want) {
		t.Errorf("Got scans %q, want %q", scans, want)
	}
}

// newTestTrigger builds a Trigger with a live fsnotify.Watcher configured for roots.
func newTestTrigger(t *testing.T, roots ...string) *Trigger {
	t.Helper()

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watcher.Close() })

	trigger := &Trigger{watcher: watcher, log: zerolog.Nop()}
	for _, root := range roots {
		trigger.paths = append(trigger.paths, &path{Path: root})
	}
	return trigger
}

// TestWatchTreeSkipsUnreadableSubdirectory verifies watchTree skips unreadable subdirectories while watching accessible siblings.
func TestWatchTreeSkipsUnreadableSubdirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read a directory without permissions")
	}

	root := t.TempDir()
	locked, open := filepath.Join(root, "locked"), filepath.Join(root, "open")
	mkdirAll(t, filepath.Join(locked, "inner"))
	mkdirAll(t, open)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	trigger := newTestTrigger(t, root)
	if _, err := trigger.watchTree(t.Context(), root); err != nil {
		t.Fatalf("watchTree returned %v, want the unreadable directory skipped", err)
	}

	watched := trigger.watcher.WatchList()
	assertWatched(t, trigger, root, open)
	if slices.Contains(watched, filepath.Join(locked, "inner")) {
		t.Errorf("Watched a directory below the unreadable directory: %q", watched)
	}
}

// TestWatchTreeFailsForMissingRoot verifies watchTree returns fs.ErrNotExist when the watched root does not exist.
func TestWatchTreeFailsForMissingRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "missing")
	trigger := newTestTrigger(t, root)

	if _, err := trigger.watchTree(t.Context(), root); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("watchTree returned %v, want a not-exist error", err)
	}
}

// TestStatusCountsWatchedPaths verifies Status reports total configured paths alongside the currently watched count.
func TestStatusCountsWatchedPaths(t *testing.T) {
	watched := t.TempDir()
	trigger := newTestTrigger(t, watched, filepath.Join(t.TempDir(), "missing"))

	trigger.watchPath(t.Context(), trigger.paths[0])

	if got, want := trigger.Status(), (Status{Paths: 2, Watching: 1}); got != want {
		t.Errorf("Status = %+v, want %+v", got, want)
	}
}

// TestWatchTreeFailsForFileRoot verifies watchTree returns an error when the configured root is a regular file.
func TestWatchTreeFailsForFileRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "file")
	writeFile(t, root)
	trigger := newTestTrigger(t, root)

	if _, err := trigger.watchTree(t.Context(), root); err == nil {
		t.Error("watchTree returned no error for a root that is a file")
	}
}

// TestRemovedRootIsWatchedAgain verifies removing and recreating a watched root clears Watching and re-establishes the watch.
func TestRemovedRootIsWatchedAgain(t *testing.T) {
	root := filepath.Join(t.TempDir(), "media")
	mkdirAll(t, root)
	trigger := newTestTrigger(t, root)
	trigger.watchPath(t.Context(), trigger.paths[0])

	if err := os.Remove(root); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 2*time.Second, "the removed root to be not watched", func() bool {
		select {
		case event := <-trigger.watcher.Events:
			trigger.rewatchLostRoot(event, func(p *path) { go trigger.watchPath(t.Context(), p) })
		case <-time.After(10 * time.Millisecond):
		}
		return trigger.Status().Watching == 0
	})

	mkdirAll(t, root)
	waitFor(t, 2*watchRetryMin, "the recreated root to be watched", func() bool {
		return trigger.Status().Watching == 1
	})
	assertWatched(t, trigger, root)
}

// waitFor polls done every 10ms until it returns true or timeout elapses, failing t with what on expiry.
func waitFor(t *testing.T, timeout time.Duration, what string, done func() bool) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("Timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRenamedRootReleasesSubdirectoryWatches verifies renaming a root removes both the root and descendant watches.
func TestRenamedRootReleasesSubdirectoryWatches(t *testing.T) {
	parent := t.TempDir()
	root, nested := filepath.Join(parent, "media"), filepath.Join(parent, "media", "tv")
	mkdirAll(t, filepath.Join(nested, "Show"))
	trigger := newTestTrigger(t, root, nested)
	trigger.watchPath(t.Context(), trigger.paths[0])
	trigger.watchPath(t.Context(), trigger.paths[1])

	rename(t, root, filepath.Join(parent, "media.old"))
	waitFor(t, 2*time.Second, "the renamed root to be not watched", func() bool {
		select {
		case event := <-trigger.watcher.Events:
			trigger.rewatchLostRoot(event, func(p *path) { go trigger.watchPath(t.Context(), p) })
		case <-time.After(10 * time.Millisecond):
		}
		return trigger.Status().Watching == 0
	})

	for _, name := range trigger.watcher.WatchList() {
		if isWithin(name, root) {
			t.Errorf("Watch %q below the renamed root remains", name)
		}
	}
}

// TestRenamedAncestorLosesNestedRoot verifies moving an intermediate ancestor drops the nested root watch while keeping
// the outer root watched.
func TestRenamedAncestorLosesNestedRoot(t *testing.T) {
	parent := t.TempDir()
	media := filepath.Join(parent, "media")
	show := filepath.Join(media, "tv", "Show")
	mkdirAll(t, show)
	trigger := newTestTrigger(t, media, show)
	trigger.watchPath(t.Context(), trigger.paths[0])
	trigger.watchPath(t.Context(), trigger.paths[1])

	// Moving media/tv out of media loses the root media/tv/Show, but not media.
	rename(t, filepath.Join(media, "tv"), filepath.Join(parent, "tv"))
	waitFor(t, 2*time.Second, "the nested root to be not watched", func() bool {
		select {
		case event := <-trigger.watcher.Events:
			trigger.rewatchLostRoot(event, func(p *path) { go trigger.watchPath(t.Context(), p) })
		case <-time.After(10 * time.Millisecond):
		}
		return !trigger.paths[1].watching.Load()
	})

	if !trigger.paths[0].watching.Load() {
		t.Error("The root above the moved directory is marked as not watched")
	}
	for _, name := range trigger.watcher.WatchList() {
		if isWithin(name, filepath.Join(media, "tv")) {
			t.Errorf("Watch %q below the moved directory remains", name)
		}
	}
}

// TestRenamedSubdirectoryKeepsWatchingNewPath verifies renaming a subdirectory inside a watched root updates watches so
// new files under the new name trigger scans.
func TestRenamedSubdirectoryKeepsWatchingNewPath(t *testing.T) {
	root := t.TempDir()
	show := filepath.Join(root, "Show")
	mkdirAll(t, filepath.Join(show, "Season 1"))
	d := newWatchingDaemon(t, root)

	renamed := filepath.Join(root, "Show (2024)")
	rename(t, show, renamed)
	_ = receiveScans(t, d)

	season := filepath.Join(renamed, "Season 1")
	writeFile(t, filepath.Join(season, "episode.mkv"))

	scans := receiveScans(t, d)
	if !slices.Contains(scans, season) {
		t.Errorf("Got scans %q, want %q after renaming parent directory", scans, season)
	}
}

// TestSubdirectoryMovedOutsideRootReleasesWatches verifies moving a subdirectory out of a watched root removes its
// watches from fsnotify.
func TestSubdirectoryMovedOutsideRootReleasesWatches(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	show := filepath.Join(root, "Show")
	mkdirAll(t, filepath.Join(show, "Season 1"))
	d := newWatchingDaemon(t, root)

	rename(t, show, filepath.Join(outside, "Show"))
	_ = receiveScans(t, d)

	for _, name := range d.watcher.WatchList() {
		if isWithin(name, show) {
			t.Errorf("Watch %q below the moved directory remains", name)
		}
	}
}

// TestScanPathCreatedFileWithoutExtensionScansParent verifies creating an extensionless regular file emits its parent folder.
func TestScanPathCreatedFileWithoutExtensionScansParent(t *testing.T) {
	root := t.TempDir()
	show := filepath.Join(root, "Show")
	mkdirAll(t, show)
	d := newWatchingDaemon(t, root)

	writeFile(t, filepath.Join(show, "README"))

	scans := receiveScans(t, d)
	if want := []string{show}; !slices.Equal(scans, want) {
		t.Errorf("Got scans %q, want %q", scans, want)
	}
}

// TestTriggerRunStopsOnCancel verifies Trigger.Run exits cleanly on context cancellation even while a missing path retries.
func TestTriggerRunStopsOnCancel(t *testing.T) {
	watched := t.TempDir()
	missing := filepath.Join(t.TempDir(), "missing")
	trigger, err := New(Config{
		Paths: []PathConfig{{Path: watched}, {Path: missing}},
	}, func(context.Context, ...autoscan.Scan) error { return nil })
	if err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	trigger.log = zerolog.New(zerolog.SyncWriter(&logs))
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		trigger.Run(ctx)
	}()

	waitFor(t, 2*time.Second, "watched path to start", func() bool {
		return trigger.Status().Watching == 1
	})

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Trigger.Run did not exit after context cancellation")
	}
	if strings.Contains(logs.String(), "Failed closing filesystem watcher") {
		t.Errorf("Normal shutdown reported a watcher failure: %s", logs.String())
	}
}

// TestDrainErrorsDoesNotBlockOnErrorSend verifies drainErrors consumes watcher.Errors without blocking and exits on Close.
func TestDrainErrorsDoesNotBlockOnErrorSend(t *testing.T) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	trigger := &Trigger{watcher: watcher, log: zerolog.Nop()}

	done := make(chan struct{})
	go func() {
		defer close(done)
		trigger.drainErrors()
	}()

	// Sending to the unbuffered Errors channel must not block while
	// drainErrors is running, and closing the watcher must stop it.
	select {
	case watcher.Errors <- errors.New("watch already removed"):
	case <-time.After(2 * time.Second):
		t.Fatal("sending to watcher.Errors blocked")
	}

	if err := watcher.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("drainErrors did not exit after watcher.Close")
	}
}

// TestRemoveWatchedBelowSkipsUntrackedFilesAndCleansDescendants verifies removeWatchedBelow ignores untracked files and
// removes descendants under both watched and unwatched ancestors.
func TestRemoveWatchedBelowSkipsUntrackedFilesAndCleansDescendants(t *testing.T) {
	root := t.TempDir()
	show := filepath.Join(root, "Show")
	season := filepath.Join(show, "Season 1")
	gapParent := filepath.Join(root, "Gap")
	gapChild := filepath.Join(gapParent, "Nested")
	mkdirAll(t, season)
	mkdirAll(t, gapChild)

	trigger := newTestTrigger(t, root)
	for _, dir := range []string{root, show, season, gapChild} {
		if err := trigger.watchDir(dir); err != nil {
			t.Fatal(err)
		}
	}

	// Removing an untracked file path leaves all directory watches intact.
	trigger.removeWatchedBelow(filepath.Join(season, "episode.mkv"))
	assertWatched(t, trigger, root, show, season, gapChild)

	// Removing a watched directory removes it and its descendants, leaving root.
	trigger.removeWatchedBelow(show)
	if _, exists := trigger.watches.watchedSubtrees[show]; exists || trigger.watches.watchedSubtrees[root] != 2 {
		t.Errorf("Watch counts after subtree removal = %v", trigger.watches.watchedSubtrees)
	}
	assertWatched(t, trigger, root, gapChild)
	for _, name := range trigger.watcher.WatchList() {
		if isWithin(name, show) {
			t.Errorf("watch %q below removed dir remains", name)
		}
	}

	// Removing an unwatched ancestor still cleans up watched descendants below it.
	trigger.removeWatchedBelow(gapParent)
	assertWatched(t, trigger, root)
	for _, name := range trigger.watcher.WatchList() {
		if isWithin(name, gapParent) {
			t.Errorf("descendant watch %q below unwatched ancestor remains", name)
		}
	}
}

// TestTriggerRunFlushesPendingScansWhenCreateWalkStalls verifies shutdown flushes already-queued scans even while a
// directory walk in handleCreate is blocked.
func TestTriggerRunFlushesPendingScansWhenCreateWalkStalls(t *testing.T) {
	root := t.TempDir()
	show := filepath.Join(root, "Show")
	stalled := filepath.Join(root, "Stalled")
	mkdirAll(t, show)

	flushed := make(chan autoscan.Scan, 4)
	trigger, err := New(Config{
		Priority: 2,
		Paths:    []PathConfig{{Path: root}},
	}, func(_ context.Context, scans ...autoscan.Scan) error {
		for _, s := range scans {
			flushed <- s
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	walkStarted := make(chan struct{})
	releaseWalk := make(chan struct{})
	trigger.walkDir = func(dir string, fn fs.WalkDirFunc) error {
		if dir == stalled {
			close(walkStarted)
			<-releaseWalk
		}
		return filepath.WalkDir(dir, fn)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		trigger.Run(ctx)
	}()

	waitFor(t, 2*time.Second, "root to be watched", func() bool {
		return trigger.Status().Watching == 1
	})

	// Queue a scan from a healthy folder, then create a directory whose walk
	// stalls. Once walkStarted closes, the worker has already enqueued show
	// on the unbuffered queue channel and is now blocked inside handleCreate.
	writeFile(t, filepath.Join(show, "episode.mkv"))
	mkdirAll(t, stalled)
	select {
	case <-walkStarted:
	case <-time.After(2 * time.Second):
		close(releaseWalk)
		cancel()
		t.Fatal("create-event walk did not start")
	}

	// Cancel while the create-event walk is still blocked; pending scans must
	// flush immediately instead of waiting for the stalled worker.
	cancel()
	select {
	case scan := <-flushed:
		if scan.Folder != show || scan.Priority != 2 {
			t.Errorf("flushed scan = %+v, want folder %q priority 2", scan, show)
		}
	case <-time.After(2 * time.Second):
		close(releaseWalk)
		t.Fatal("pending scan was not flushed while create-event walk was stalled")
	}

	close(releaseWalk)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Trigger.Run did not exit after stalled walk unblocked")
	}
}

// TestConcurrentWatchDirAndRenameLeavesNoStaleWatches verifies racing watchDir against parent renames leaves no stale
// watches in fsnotify or watchIndex.
func TestConcurrentWatchDirAndRenameLeavesNoStaleWatches(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	d := newWatchingDaemon(t, root)

	errDone := make(chan struct{})
	go func() {
		defer close(errDone)
		d.drainErrors()
	}()
	t.Cleanup(func() {
		_ = d.watcher.Close()
		<-errDone
	})

	ctx, cancel := context.WithCancel(t.Context())
	eventsDone := make(chan struct{})
	go func() {
		defer close(eventsDone)
		for {
			select {
			case <-ctx.Done():
				return
			case event, ok := <-d.watcher.Events:
				if !ok {
					return
				}
				d.rewatchLostRoot(event, func(*path) {})
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-eventsDone
	})

	for i := range 20 {
		name := fmt.Sprintf("Show-%d", i)
		parent := filepath.Join(root, name)
		child := filepath.Join(parent, "Season 1")
		mkdirAll(t, child)
		if err := d.watchDir(parent); err != nil {
			t.Fatal(err)
		}

		// Register the child watch concurrently with renaming its parent out of
		// the root while the live event loop runs rewatchLostRoot.
		regDone := make(chan struct{})
		go func() {
			defer close(regDone)
			_ = d.watchDir(child)
		}()
		rename(t, parent, filepath.Join(outside, name))
		<-regDone

		waitFor(t, 2*time.Second, "watches and index below renamed parent to clear", func() bool {
			d.watches.mu.Lock()
			defer d.watches.mu.Unlock()
			for watched := range d.watches.watched {
				if isWithin(watched, parent) {
					return false
				}
			}
			for _, watched := range d.watcher.WatchList() {
				if isWithin(watched, parent) {
					return false
				}
			}
			return true
		})
	}
}

// TestDestinationWatchedBeforeSourceCleanupStaysWatched verifies watching a moved tree before source rename cleanup
// evicts the stale inode watch and keeps the destination watched.
func TestDestinationWatchedBeforeSourceCleanupStaysWatched(t *testing.T) {
	srcRoot, dstRoot := t.TempDir(), t.TempDir()
	srcShow := filepath.Join(srcRoot, "Show")
	srcSeason := filepath.Join(srcShow, "Season 1")
	mkdirAll(t, srcSeason)

	rewriter, err := autoscan.NewRewriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	filterer, err := autoscan.NewFilterer(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = watcher.Close() })

	d := &Trigger{
		paths: []*path{
			{Path: srcRoot, Rewriter: rewriter, Allowed: filterer},
			{Path: dstRoot, Rewriter: rewriter, Allowed: filterer},
		},
		watcher: watcher,
		log:     zerolog.Nop(),
	}
	if _, err := d.watchTree(t.Context(), srcRoot); err != nil {
		t.Fatal(err)
	}
	if _, err := d.watchTree(t.Context(), dstRoot); err != nil {
		t.Fatal(err)
	}

	dstShow := filepath.Join(dstRoot, "Show")
	dstSeason := filepath.Join(dstShow, "Season 1")
	rename(t, srcShow, dstShow)
	// The source name may already have been reused by another directory.
	mkdirAll(t, srcShow)

	// Watch the destination tree BEFORE source rename cleanup runs. Without
	// evicting the stale inode watch first, fsnotify keeps the watch under the
	// old source path and subsequent source cleanup drops the destination watch.
	if _, err := d.watchTree(t.Context(), dstShow); err != nil {
		t.Fatal(err)
	}
	d.rewatchLostRoot(fsnotify.Event{Name: srcShow, Op: fsnotify.Rename}, func(*path) {})

	assertWatched(t, d, dstShow, dstSeason)
	for _, watched := range d.watcher.WatchList() {
		if isWithin(watched, srcShow) {
			t.Errorf("stale source watch %q remains", watched)
		}
	}

	// Drain rename events from the move, then verify new files in the moved
	// destination produce scans under the destination path.
	_ = receiveScans(t, d)
	writeFile(t, filepath.Join(dstSeason, "episode.mkv"))
	scans := receiveScans(t, d)
	if !slices.Contains(scans, dstSeason) {
		t.Errorf("Got scans %q, want %q for file added in moved destination", scans, dstSeason)
	}
}

// TestTriggerRunFlushesPendingScansOnCancel verifies cancelling Trigger.Run flushes debounced scans to the processor.
func TestTriggerRunFlushesPendingScansOnCancel(t *testing.T) {
	root := t.TempDir()
	show := filepath.Join(root, "Show")
	syncDir := filepath.Join(root, "Sync")
	mkdirAll(t, show)

	flushed := make(chan autoscan.Scan, 4)
	trigger, err := New(Config{
		Priority: 2,
		Paths:    []PathConfig{{Path: root}},
	}, func(_ context.Context, scans ...autoscan.Scan) error {
		for _, s := range scans {
			flushed <- s
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Creating syncDir after writing episode.mkv places its Create event after
	// episode.mkv in the inotify FIFO. Once walkDir starts for syncDir, the
	// worker has already completed the unbuffered send of show into the queue.
	enqueued := make(chan struct{})
	trigger.walkDir = func(dir string, fn fs.WalkDirFunc) error {
		if dir == syncDir {
			close(enqueued)
		}
		return filepath.WalkDir(dir, fn)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		trigger.Run(ctx)
	}()

	waitFor(t, 2*time.Second, "root to be watched", func() bool {
		return trigger.Status().Watching == 1
	})

	writeFile(t, filepath.Join(show, "episode.mkv"))
	mkdirAll(t, syncDir)
	select {
	case <-enqueued:
	case <-time.After(2 * time.Second):
		cancel()
		t.Fatal("timed out waiting for file event to enter the debounce queue")
	}

	cancel()
	select {
	case scan := <-flushed:
		if scan.Folder != show || scan.Priority != 2 {
			t.Errorf("flushed scan = %+v, want folder %q priority 2", scan, show)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending scan was not flushed during shutdown")
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Trigger.Run did not exit after cancel")
	}
}

// TestRemovedFileScansItsParent verifies a Remove event for a filename with an extension emits its parent directory.
func TestRemovedFileScansItsParent(t *testing.T) {
	root := t.TempDir()
	d := newWatchingDaemon(t, root)
	folder, ok := d.scanPath(t.Context(), fsnotify.Event{Name: filepath.Join(root, "movie.mkv"), Op: fsnotify.Remove})
	if !ok || folder != root {
		t.Errorf("scanPath = %q, %v, want a scan of %q", folder, ok, root)
	}
}

// TestCreateReportsWalkFailureUnlessStopping verifies handleCreate logs walk errors normally but suppresses them after
// context cancellation.
func TestCreateReportsWalkFailureUnlessStopping(t *testing.T) {
	root := t.TempDir()
	d := newTestTrigger(t, root)
	var logs bytes.Buffer
	d.log = zerolog.New(&logs)
	d.walkDir = func(string, fs.WalkDirFunc) error { return fs.ErrPermission }
	d.handleCreate(t.Context(), root)
	if !strings.Contains(logs.String(), fs.ErrPermission.Error()) {
		t.Errorf("Missing walk error in %q", logs.String())
	}

	logs.Reset()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	d.handleCreate(ctx, root)
	if logs.Len() != 0 {
		t.Errorf("Unexpected walk error during shutdown: %s", logs.String())
	}
}

// TestWatchIndexKeepsTheOriginalOwnerOfAnAlias verifies watching and removing a symlink alias preserves the original
// directory's fileID ownership.
func TestWatchIndexKeepsTheOriginalOwnerOfAnAlias(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	d := newWatchingDaemon(t, root)
	id, ok := statFileID(root)
	if !ok {
		t.Fatal("missing directory ID")
	}
	if err := d.watchDir(alias); err != nil {
		t.Fatal(err)
	}
	if owner := d.watches.watchedByID[id]; owner != root {
		t.Fatalf("alias displaced the original owner %q with %q", root, owner)
	}
	d.removeWatchedBelow(alias)
	if owner := d.watches.watchedByID[id]; owner != root {
		t.Fatalf("removing the alias lost the original watch, owner = %q", owner)
	}
}

// TestWatchIndexEvictsOnlyReplacedDirectories verifies evictStaleLocked keeps a watch when the path's fileID matches and
// evicts it when replaced by another directory.
func TestWatchIndexEvictsOnlyReplacedDirectories(t *testing.T) {
	root := t.TempDir()
	d := newWatchingDaemon(t, root)
	for _, dir := range []string{root, t.TempDir()} {
		id, ok := statFileID(dir)
		if !ok {
			t.Fatal("missing directory ID")
		}
		d.watches.evictStaleLocked(d.watcher, root, id)
		if got := slices.Contains(d.watcher.WatchList(), root); got != (dir == root) {
			t.Errorf("after checking %q, watch on %q present = %v", dir, root, got)
		}
	}
}
