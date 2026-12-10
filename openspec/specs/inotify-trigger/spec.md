# inotify-trigger Specification

## Purpose
Defines local filesystem monitoring, recursive directory watch management, stale-watch eviction, debounced scan queuing, and shutdown flushing in `triggers/inotify`.

## Requirements

### Requirement: Per-Path Configuration, Rewriting, and Filtering
An inotify trigger SHALL reject empty configured paths at initialization, apply path-specific rewrite rules ahead of trigger-wide rewrite rules (first match wins), combine path and trigger include/exclude filters so any matching exclude rejects the rewritten path and any matching include allows it when includes are non-empty, and select the longest matching watched root when multiple configured paths overlap.

#### Scenario: Empty path rejected at startup
- **WHEN** an inotify trigger configuration contains a `paths` entry with an empty `path`
- **THEN** trigger initialization returns an error before any background worker starts

#### Scenario: Rewrite precedence and combined filter evaluation
- **WHEN** an event arrives under a watched path that defines its own `rewrite`, `include`, or `exclude` rules
- **THEN** the first matching rewrite rule wins with path rewrites checked before trigger rewrites, any matching path or trigger exclude rejects the rewritten path, and any matching path or trigger include qualifies when the combined include list is non-empty

### Requirement: Resilient Recursive Watching and Stale Watch Eviction
Each configured root SHALL be watched independently with exponential retry backoff (5s doubling up to 5m) on root failures or `ENOSPC`, skip unreadable/missing subdirectories below the root with a warning, evict stale watches when directories are removed or (on platforms that supply file IDs) when a watched directory keeps the same inode at a new path, and automatically re-watch a configured root if it is removed or renamed.

#### Scenario: Root removed and recreated
- **WHEN** a watched root directory is removed or renamed while running
- **THEN** all watches at or below the lost path are released, `Status().Watching` decrements, and the trigger retries watching the root until it reappears

#### Scenario: New directory scanned only if it contains a file
- **WHEN** a new directory appears under a watched root
- **THEN** the trigger recursively watches it and queues a scan only if the walk observes at least one non-directory entry

#### Scenario: Moved directory evicts stale source inode watch on Unix
- **WHEN** on a platform that supplies file IDs, a watched directory is moved to a new watched path with the same inode before cleanup removes the old watch
- **THEN** the stale source watch for that inode is evicted before adding the new watch so events report the new path

### Requirement: Debounced Queue and Bounded Shutdown Flush
Pending inotify folder path strings SHALL be debounced for 10 seconds per exact queued path string (restarted by subsequent events without shortening retry backoffs), retried with exponential backoff (1s up to 1m) on processor errors, and flushed on context cancellation as a best-effort attempt within a 2-second retry budget.

#### Scenario: Burst of events debounced into one scan
- **WHEN** multiple filesystem events queue the same path string within 10 seconds
- **THEN** that path is submitted to the processor once after 10 seconds of quiet

#### Scenario: Pending scans flushed on best-effort basis during shutdown
- **WHEN** the trigger context is canceled while debounced scans are still in memory
- **THEN** the queue attempts to flush all pending scans to the processor, retrying transient errors up to the 2-second flush deadline and logging an error if the batch cannot be saved
