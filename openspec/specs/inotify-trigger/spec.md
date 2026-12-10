# inotify-trigger Specification

## Purpose
Defines local filesystem monitoring, recursive directory watch management, stale-watch eviction, debounced scan queuing, and shutdown flushing in `triggers/inotify`.

## Requirements

### Requirement: Per-Path Configuration, Rewriting, and Filtering
An inotify trigger SHALL reject empty configured paths at initialization, apply path-specific rewrite rules ahead of trigger-wide rewrite rules (first match wins), combine path and trigger include/exclude filters so any matching exclude rejects the rewritten path and any matching include allows it when includes are non-empty, and select the longest matching watched root of the same path form (absolute or relative) when multiple configured paths overlap.

#### Scenario: Empty path rejected at startup
- **WHEN** an inotify trigger configuration contains a `paths` entry with an empty `path`
- **THEN** trigger initialization returns an error before any background worker starts

#### Scenario: Rewrite precedence and combined filter evaluation
- **WHEN** an event arrives under a watched path that defines its own `rewrite`, `include`, or `exclude` rules
- **THEN** the first matching rewrite rule wins with path rewrites checked before trigger rewrites, any matching path or trigger exclude rejects the rewritten path, and any matching path or trigger include qualifies when the combined include list is non-empty

### Requirement: Resilient Recursive Watching and Stale Watch Eviction
Each root SHALL be watched independently with exponential backoff (5s to 5m) on root walk failures (including `ENOSPC`), log `ENOSPC` on newly created subdirectory walks without retrying, skip unreadable subdirectories with a warning, evict stale watches on removal or (where file IDs exist) same-inode moves, and re-watch removed or renamed roots.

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
- **THEN** that path produces one initial submission to the processor after 10 seconds of quiet (retrying with backoff if the processor returns an error)

#### Scenario: Pending scans flushed on best-effort basis during shutdown
- **WHEN** the trigger context is canceled while debounced scans are still in memory
- **THEN** the queue attempts to flush all pending scans to the processor, retrying transient errors up to the 2-second flush deadline and logging an error if the batch cannot be saved
