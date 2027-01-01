// Package inotify is the trigger that watches local directories with
// inotify and makes a scan for each folder that changes.
package inotify

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/rs/zerolog"

	"github.com/l3uddz/autoscan"
)

// Config configures an inotify trigger's priority, logging, default rules, and watched paths.
type Config struct {
	Priority  int                `yaml:"priority"`
	Verbosity string             `yaml:"verbosity"`
	Rewrite   []autoscan.Rewrite `yaml:"rewrite"`
	Include   []string           `yaml:"include"`
	Exclude   []string           `yaml:"exclude"`
	Paths     []PathConfig       `yaml:"paths"`
}

// PathConfig is one watched path. Its rules apply before the rules of the
// trigger.
type PathConfig struct {
	Path    string             `yaml:"path"`
	Rewrite []autoscan.Rewrite `yaml:"rewrite"`
	Include []string           `yaml:"include"`
	Exclude []string           `yaml:"exclude"`
}

// errEmptyPath means that a path entry has no path.
var errEmptyPath = errors.New("inotify path is empty")

// Minimum and maximum backoff delays for re-establishing failed directory watches.
const (
	// watchRetryMin and watchRetryMax limit the delay before autoscan tries
	// again to watch a path that failed. The delay doubles after each failure.
	watchRetryMin = 5 * time.Second
	watchRetryMax = 5 * time.Minute
)

// A Trigger watches the paths of one inotify configuration and sends the
// scans to the processor.
type Trigger struct {
	paths    []*path
	watcher  *fsnotify.Watcher
	queue    *queue
	log      zerolog.Logger
	callback autoscan.ProcessorFunc
	priority int
	watches  watchIndex

	walkDir func(string, fs.WalkDirFunc) error
}

// path holds a configured watch root with its compiled rewriter, filter, and watch-loss tracking state.
type path struct {
	Path     string
	Rewriter autoscan.Rewriter
	Allowed  autoscan.Filterer

	// watching reports whether the trigger watches the tree at Path.
	watching atomic.Bool

	// losses counts the removals and renames of the root at Path.
	losses atomic.Int64
}

// Status reports how many paths of a trigger it watches.
type Status struct {
	Paths    int `json:"paths"`
	Watching int `json:"watching"`
}

// New returns a trigger that watches the paths of c and sends the scans to
// callback with a context so datastore writes respect cancellation and the
// shutdown flush budget. The caller starts it with Run.
func New(c Config, callback autoscan.ProcessorFunc) (*Trigger, error) {
	l := autoscan.GetLogger(c.Verbosity).With().
		Str("trigger", "inotify").
		Logger()

	var paths []*path
	for _, p := range c.Paths {
		if p.Path == "" {
			return nil, errEmptyPath
		}
		rewriter, err := autoscan.NewRewriter(slices.Concat(p.Rewrite, c.Rewrite))
		if err != nil {
			return nil, err
		}

		filterer, err := autoscan.NewFilterer(slices.Concat(p.Include, c.Include), slices.Concat(p.Exclude, c.Exclude))
		if err != nil {
			return nil, err
		}

		paths = append(paths, &path{
			Path:     p.Path,
			Rewriter: rewriter,
			Allowed:  filterer,
		})
	}

	return &Trigger{
		paths:    paths,
		log:      l,
		callback: callback,
		priority: c.Priority,
	}, nil
}

// Status returns the number of paths and the number of watched paths.
func (t *Trigger) Status() Status {
	status := Status{Paths: len(t.paths)}
	for _, p := range t.paths {
		if p.watching.Load() {
			status.Watching++
		}
	}
	return status
}

// Run watches the paths and handles their events until ctx ends.
// Each path starts on its own. If a path fails, Run tries it again later,
// so one failed path does not stop the others. When ctx ends, Run closes
// the watcher and flushes pending scans to the processor.
func (t *Trigger) Run(ctx context.Context) {
	if !retry(ctx, t.log, "Failed creating filesystem watcher", "", func() (err error) {
		t.watcher, err = fsnotify.NewWatcher()
		return err
	}) {
		return
	}
	t.queue = newQueue(ctx, t.callback, t.log, t.priority)

	// Drain watcher errors independently of event handling: fsnotify can
	// send on the unbuffered Errors channel while holding its internal mutex,
	// which worker calls like Add and Remove also acquire.
	var errWG sync.WaitGroup
	errWG.Go(t.drainErrors)

	var watchWG sync.WaitGroup
	startWatch := func(p *path) {
		watchWG.Go(func() {
			t.watchPath(ctx, p)
		})
	}
	for _, p := range t.paths {
		startWatch(p)
	}

	t.worker(ctx, startWatch)
	t.queue.stop()
	if err := t.watcher.Close(); err != nil {
		t.log.Warn().Err(err).Msg("Failed closing filesystem watcher")
	}
	errWG.Wait()
	watchWG.Wait()
}

// drainErrors reads and logs asynchronous watcher errors until the watcher closes.
func (t *Trigger) drainErrors() {
	for err := range t.watcher.Errors {
		t.log.Error().
			Err(err).
			Msg("Failed receiving filesystem events")
	}
}

// watchPath watches the tree at p and tries again until it succeeds or ctx ends.
func (t *Trigger) watchPath(ctx context.Context, p *path) {
	for {
		var losses int64
		if !retry(ctx, t.log, "Failed watching path", p.Path, func() error {
			losses = p.losses.Load()
			_, err := t.watchTree(ctx, p.Path)
			return err
		}) {
			return
		}

		p.watching.Store(true)
		watched, again := checkRootLoss(p, losses)
		if watched {
			t.log.Info().
				Str("path", p.Path).
				Msg("Watching path")
		}
		if !again {
			return
		}

		t.log.Warn().
			Str("path", p.Path).
			Msg("Watched path was removed while autoscan set up its watch, watching it again when it exists")
	}
}

// checkRootLoss runs after a walk marks p as watched. The walk started when
// p had the given number of root losses. checkRootLoss reports whether p is
// still watched, and whether the walk must run again because the root was
// lost. rewatchLostRoot ignores a loss while p is not watched, so a loss
// before the mark is found here. If the loss came after the mark,
// rewatchLostRoot and checkRootLoss both try to clear the mark, and only
// the one that clears it starts the next walk.
func checkRootLoss(p *path, losses int64) (watched bool, again bool) {
	if p.losses.Load() == losses {
		return true, false
	}
	return false, p.watching.CompareAndSwap(true, false)
}

// retry calls try until it returns nil or ctx ends. It logs each error with
// msg and path and waits a longer delay after each failure. It returns true
// when try succeeded.
func retry(ctx context.Context, log zerolog.Logger, msg string, path string, try func() error) bool {
	delay := watchRetryMin
	for {
		err := try()
		if err == nil {
			return true
		}
		if ctx.Err() != nil {
			return false
		}

		log.Error().
			Err(err).
			Str("path", path).
			Dur("retry_in", delay).
			Msg(msg)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(delay):
		}
		delay = min(watchRetryMax, 2*delay)
	}
}

// watchTree watches every directory in the tree at root. It reports whether
// the walk saw a file, which is any entry that is not a directory.
//
// An error at root fails the walk. Below root, the walk skips an entry that
// it cannot read or watch, with a warning, because a retry does not fix a
// directory without permission or one that a user removed during the walk.
// The inotify watch limit fails the walk, because a retry can succeed after
// the user raises the limit.
func (t *Trigger) watchTree(ctx context.Context, root string) (bool, error) {
	walk := t.walkDir
	if walk == nil {
		walk = filepath.WalkDir
	}
	hasFile := false
	err := walk(root, func(path string, d fs.DirEntry, err error) error {
		isFile, walkErr := t.visitDirEntry(ctx, root, path, d, err)
		if isFile {
			hasFile = true
		}
		return walkErr
	})

	return hasFile, err
}

// visitDirEntry processes one WalkDir entry under root, watching directories and reporting whether a file was seen.
func (t *Trigger) visitDirEntry(ctx context.Context, root, path string, d fs.DirEntry, err error) (bool, error) {
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil && !d.IsDir() {
		if path == root {
			return false, fmt.Errorf("%v: not a directory", path)
		}
		return true, nil
	}
	if err == nil {
		err = t.watchDir(path)
	}
	if err == nil {
		return false, nil
	}
	return false, t.walkError(root, path, err)
}

// watchDir adds a watch for the directory at path.
func (t *Trigger) watchDir(path string) error {
	clean := filepath.Clean(path)
	if err := t.watches.watch(t.watcher, clean); err != nil {
		return fmt.Errorf("watch directory: %w", err)
	}

	t.log.Trace().
		Str("path", clean).
		Msg("Watching directory")
	return nil
}

// removeWatchedBelow removes all watched directories at or below lost from the
// index and the watcher.
func (t *Trigger) removeWatchedBelow(lost string) {
	t.watches.removeBelow(t.watcher, lost)
}

// walkError returns what the walk of watchTree does after err at path. It
// fails the walk at root and at the inotify watch limit. Below root, it logs
// a warning and skips the entry.
func (t *Trigger) walkError(root, path string, err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return fmt.Errorf("%v: %w: the inotify watch limit is too low, raise fs.inotify.max_user_watches", path, err)
	}
	if path == root {
		return fmt.Errorf("%v: %w", path, err)
	}

	t.log.Warn().
		Err(err).
		Str("path", path).
		Msg("Skipped directory")
	// Below the root, only reading or watching a directory can fail.
	return filepath.SkipDir
}

// getPathObject returns the watched path that contains name. If more than
// one watched path contains name, the longest one wins.
func (t *Trigger) getPathObject(name string) (*path, error) {
	var match *path
	matchLen := -1

	for _, p := range t.paths {
		root := filepath.Clean(p.Path)
		if !isWithin(name, root) || len(root) <= matchLen {
			continue
		}

		match = p
		matchLen = len(root)
	}

	if match == nil {
		return nil, fmt.Errorf("path object not found: %v", name)
	}

	return match, nil
}

// isWithin reports whether name is root or is below root at a directory
// boundary. filepath.Rel also handles the roots "/" and ".". It returns an
// error if only one of the two paths is absolute.
func isWithin(name, root string) bool {
	rel, err := filepath.Rel(root, name)
	if err != nil {
		return false
	}

	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// worker reads fsnotify events and dispatches them until ctx cancels or the Events channel closes.
func (t *Trigger) worker(ctx context.Context, startWatch func(*path)) {
	// process events
	for {
		select {
		case <-ctx.Done():
			return

		case event, ok := <-t.watcher.Events:
			if !ok || !t.handleEvent(ctx, event, startWatch) {
				return
			}
		}
	}
}

// handleEvent handles lost-root recovery for event and forwards any resulting scan path to the debounce queue.
func (t *Trigger) handleEvent(ctx context.Context, event fsnotify.Event, startWatch func(*path)) bool {
	t.rewatchLostRoot(event, startWatch)
	name, ok := t.scanPath(ctx, event)
	if !ok {
		return true
	}
	select {
	case t.queue.inputs <- name:
		return true
	case <-ctx.Done():
		return false
	}
}

// rewatchLostRoot releases watches below a removed or renamed directory, and
// restarts watching any configured root that was lost.
func (t *Trigger) rewatchLostRoot(event fsnotify.Event, startWatch func(*path)) {
	if !event.Has(fsnotify.Remove) && !event.Has(fsnotify.Rename) {
		return
	}

	// After a rename, Linux keeps the subdirectory watches on the moved
	// inodes under their old paths. Remove them for any renamed or removed
	// watched directory so moved trees get fresh watches and do not leak.
	lost := filepath.Clean(event.Name)
	t.removeWatchedBelow(lost)

	for _, p := range t.paths {
		if !isWithin(filepath.Clean(p.Path), lost) {
			continue
		}

		// Count the loss before the mark is cleared, so that a walk that
		// marks the path at the same time sees it. See checkRootLoss.
		p.losses.Add(1)
		if !p.watching.CompareAndSwap(true, false) {
			continue
		}

		t.log.Warn().
			Str("path", p.Path).
			Msg("Watched path was removed, watching it again when it exists")
		startWatch(p)
	}
}

// scanPath handles a filesystem event. It returns the path to scan and
// reports whether the event needs a scan.
func (t *Trigger) scanPath(ctx context.Context, event fsnotify.Event) (string, bool) {
	// new filesystem event
	t.log.Trace().
		Interface("event", event).
		Msg("Filesystem event")

	isDir, isFile := false, false
	switch {
	case event.Has(fsnotify.Create):
		var ok bool
		isDir, isFile, ok = t.handleCreate(ctx, event.Name)
		if !ok {
			return "", false
		}

	case event.Has(fsnotify.Rename), event.Has(fsnotify.Remove):
		// renamed / removed
	default:
		// ignore this event
		return "", false
	}

	// get path object
	p, err := t.getPathObject(event.Name)
	if err != nil {
		t.log.Error().
			Err(err).
			Str("path", event.Name).
			Msg("Failed determining path object")
		return "", false
	}

	// rewrite
	rewritten := p.Rewriter(event.Name)

	// filter
	if !p.Allowed(rewritten) {
		return "", false
	}

	// Use the parent directory for a known file or for a removed/renamed
	// path that looks like a file with an extension.
	if isFile || (!isDir && filepath.Ext(rewritten) != "") {
		rewritten = filepath.Dir(rewritten)
	}

	return rewritten, true
}

// handleCreate stats a newly created path, recursively watches new directories, and reports whether a scan is needed.
func (t *Trigger) handleCreate(ctx context.Context, name string) (isDir bool, isFile bool, ok bool) {
	fi, err := os.Stat(name)
	if err != nil {
		t.log.Error().
			Err(err).
			Str("path", name).
			Msg("Failed retrieving filesystem info")
		return false, false, false
	}

	if !fi.IsDir() {
		return false, true, true
	}

	// watch new directories and scan them only if they contain a file
	hasFile, err := t.watchTree(ctx, name)
	if err != nil && ctx.Err() == nil {
		t.log.Error().
			Err(err).
			Str("path", name).
			Msg("Failed watching new directory")
	}

	if !hasFile {
		return false, false, false
	}

	return true, false, true
}
