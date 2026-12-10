# inotify-trigger Specification

## Purpose
Defines local filesystem monitoring, recursive directory watch management, stale-watch eviction, debounced scan queuing, and shutdown flushing in `triggers/inotify`.

## Requirements

### Requirement: Per-Path Configuration, Rewriting, and Filtering
An inotify trigger SHALL reject empty configured paths at initialization and apply each path's rewrite, include, and exclude rules ahead of trigger-wide rules, using the longest matching watched root when multiple configured paths overlap.

#### Scenario: Empty path rejected at startup
- **WHEN** an inotify trigger configuration contains a `paths` entry with an empty `path`
- **THEN** trigger initialization returns an error before any background worker starts

#### Scenario: Path-specific rules take precedence over trigger rules
- **WHEN** an event arrives under a watched path that defines its own `rewrite`, `include`, or `exclude` rules
- **THEN** path rules are concatenated ahead of trigger-wide rules and evaluated in order

### Requirement: Resilient Recursive Watching and Stale Watch Eviction
Each configured root SHALL be watched independently with exponential retry backoff (5s doubling up to 5m) on root failures or `ENOSPC`, skip unreadable/missing subdirectories below the root with a warning, evict stale watches when directories are removed or moved across inodes, and automatically re-watch a configured root if it is removed or renamed.

#### Scenario: Root removed and recreated
- **WHEN** a watched root directory is removed or renamed while running
- **THEN** all watches at or below the lost path are released, `Status().Watching` decrements, and the trigger retries watching the root until it reappears

#### Scenario: New directory scanned only if it contains a file
- **WHEN** a new directory appears under a watched root
- **THEN** the trigger recursively watches it and queues a scan only if the walk observes at least one non-directory entry

#### Scenario: Moved directory evicts stale source inode watch
- **WHEN** a watched directory is moved to a new watched path before cleanup removes the old watch
- **THEN** the stale source watch for that inode is evicted before adding the new watch so events report the new path

### Requirement: Debounced Queue and Bounded Shutdown Flush
Pending inotify folder paths SHALL be debounced for 10 seconds (restarted by subsequent events without shortening retry backoffs), retried with exponential backoff (1s up to 1m) on processor errors, and flushed to the processor on context cancellation within a 2-second retry budget.

#### Scenario: Burst of events debounced into one scan
- **WHEN** multiple filesystem events arrive for the same folder within 10 seconds
- **THEN** the folder is submitted to the processor once after 10 seconds of quiet

#### Scenario: Pending scans flushed during shutdown
- **WHEN** the trigger context is canceled while debounced scans are still in memory
- **THEN** the queue flushes all pending scans to the processor, retrying transient errors up to the 2-second flush deadline
