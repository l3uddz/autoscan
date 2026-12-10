package inotify

import (
	"path/filepath"
	"sync"

	"github.com/fsnotify/fsnotify"
)

type watchEntry struct {
	id    fileID
	hasID bool
}

// watchIndex tracks watched directories, their filesystem IDs, and per-prefix
// watch counts so rename/remove cleanup and stale-inode eviction stay
// synchronized with fsnotify.
type watchIndex struct {
	mu              sync.Mutex
	watched         map[string]watchEntry
	watchedByID     map[fileID]string
	watchedSubtrees map[string]int
}

// watch adds a watch for clean on watcher while holding mu so concurrent
// rename cleanup never misses a newly registered watch. If clean was moved
// from another watched tree before cleanup removed the old watch, watch
// evicts the stale source watch first so fsnotify binds the watch descriptor
// to clean instead of keeping the old path for the same inode.
func (idx *watchIndex) watch(watcher *fsnotify.Watcher, clean string) error {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	id, hasID := statFileID(clean)
	if hasID {
		idx.evictStaleLocked(watcher, clean, id)
	}
	if err := watcher.Add(clean); err != nil {
		return err
	}
	idx.addLocked(clean, id, hasID)
	return nil
}

func (idx *watchIndex) evictStaleLocked(watcher *fsnotify.Watcher, clean string, id fileID) {
	if existing, ok := idx.watched[clean]; ok && existing.hasID && existing.id != id {
		idx.deleteLocked(clean)
		_ = watcher.Remove(clean)
	}

	oldPath, ok := idx.watchedByID[id]
	if !ok || oldPath == clean {
		return
	}
	if curID, curOK := statFileID(oldPath); curOK && curID == id {
		return
	}
	idx.deleteLocked(oldPath)
	_ = watcher.Remove(oldPath)
}

func (idx *watchIndex) addLocked(clean string, id fileID, hasID bool) {
	if idx.watched == nil {
		idx.watched = make(map[string]watchEntry)
		idx.watchedByID = make(map[fileID]string)
		idx.watchedSubtrees = make(map[string]int)
	}
	prev, exists := idx.watched[clean]
	if exists && prev.hasID && idx.watchedByID[prev.id] == clean {
		delete(idx.watchedByID, prev.id)
	}
	idx.watched[clean] = watchEntry{id: id, hasID: hasID}
	if hasID {
		if _, owned := idx.watchedByID[id]; !owned {
			idx.watchedByID[id] = clean
		}
	}
	if !exists {
		idx.adjustSubtreeCounts(clean, 1)
	}
}

func (idx *watchIndex) deleteLocked(clean string) {
	entry, exists := idx.watched[clean]
	if !exists {
		return
	}
	delete(idx.watched, clean)
	if entry.hasID && idx.watchedByID[entry.id] == clean {
		delete(idx.watchedByID, entry.id)
	}
	idx.adjustSubtreeCounts(clean, -1)
}

func (idx *watchIndex) adjustSubtreeCounts(dir string, delta int) {
	for cur := dir; ; {
		if next := idx.watchedSubtrees[cur] + delta; next <= 0 {
			delete(idx.watchedSubtrees, cur)
		} else {
			idx.watchedSubtrees[cur] = next
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return
		}
		cur = parent
	}
}

// removeBelow removes all watched directories at or below lost from the
// index and watcher. An ordinary file path with no watches at or below it
// returns in O(1) without scanning the watch index or locking fsnotify.
func (idx *watchIndex) removeBelow(watcher *fsnotify.Watcher, lost string) {
	idx.mu.Lock()
	defer idx.mu.Unlock()

	if idx.watchedSubtrees[lost] == 0 {
		return
	}
	for name := range idx.watched {
		if isWithin(name, lost) {
			idx.deleteLocked(name)
			_ = watcher.Remove(name)
		}
	}
}
