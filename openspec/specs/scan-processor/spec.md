# scan-processor Specification

## Purpose
Defines durable SQLite scan queuing, schema migrations, per-target delivery workers, anchor checks, retry/set-aside/skip semantics, status reporting, and periodic scan statistics in `processor` and `migrate`.

## Requirements

### Requirement: SQLite Persistence, Migrations, and UTC Normalization
The processor SHALL apply embedded SQL migrations in version order under `component = "processor"`, normalize any legacy non-UTC scan timestamps in `scan` to UTC on startup, and open SQLite with single-connection serialization, `busy_timeout(5000)`, `temp_store(MEMORY)`, and `_txlock=immediate`.

#### Scenario: Upgrading an existing database with non-UTC timestamps
- **WHEN** the datastore starts against a database containing scan times without the UTC suffix
- **THEN** those rows are rewritten to UTC in a single transaction so SQL time ordering matches chronological order

#### Scenario: Upsert preserves higher priority, newer timestamp, and updates revision
- **WHEN** a scan arrives for a folder already in `scan`
- **THEN** `priority` becomes `MAX(existing, new)`, `time` becomes `MAX(existing, new)`, `revision` changes to a new random token, and pending `scan_delivery` rows exist for all configured targets

### Requirement: Target Reconciliation and Independent Delivery Workers
The processor SHALL reconcile `scan_target` and `scan_delivery` on startup so newly configured targets receive existing queued scans, removed targets lose their deliveries, and each configured target runs an independent worker delivering scans older than `minimum-age` ordered by `priority DESC, time ASC` with `scan-delay` between deliveries.

#### Scenario: New scan wakes idle workers immediately
- **WHEN** a trigger adds one or more scans while a target worker is idle
- **THEN** idle target workers wake immediately rather than waiting for the 15-second poll interval

#### Scenario: Concurrent re-event during delivery keeps scan queued
- **WHEN** a trigger upserts a folder while a target worker is delivering an older revision of that folder
- **THEN** completing or dropping the older revision leaves the delivery row intact for the new revision

### Requirement: Anchor File Checks
When `anchors` are configured, the processor SHALL require every anchor path to exist as a non-directory before delivering a scan, sharing a single concurrent probe across all workers and `/status` calls and treating a probe exceeding 10 seconds as unavailable.

#### Scenario: Hung network mount does not spawn unbounded probes
- **WHEN** multiple target workers and `/status` requests check anchors while `os.Stat` is blocked on a hung mount
- **THEN** at most one `os.Stat` probe runs at a time, delivery waits up to 10 seconds before treating anchors as unavailable, and shutdown is not blocked

### Requirement: Failure Backoff, Skip, and Set-Aside Rules
A target worker SHALL retry failed connections or deliveries with exponential backoff (15s doubling up to 1h), skip a scan on `autoscan.ErrNoLibrary` or `autoscan.ErrFolderMissing` without disconnecting or counting a rejection, and set aside a scan rejected 5 consecutive times by an available target (at most once between two successful deliveries, never for `autoscan.ErrTargetUnavailable`).

#### Scenario: Folder outside target libraries is skipped
- **WHEN** `target.Scan` returns `autoscan.ErrNoLibrary` or `autoscan.ErrFolderMissing`
- **THEN** the delivery is removed, `ScansSkipped` increments, the target client remains connected, and the target's `last_error` is preserved

#### Scenario: Poison scan set aside after 5 rejections
- **WHEN** an available target rejects the same scan revision 5 times in a row with a non-unavailable error and no scan has been set aside since the last success
- **THEN** the delivery is dropped without incrementing `ScansProcessed` and delivery moves on to the next scan

### Requirement: Status Endpoint and Periodic Stats
`GET /status` SHALL report `can_deliver`, `blockers` (`anchor_unavailable`, `database_unavailable`, `no_targets`), `oldest_pending_scan_age_seconds`, per-target delivery state (sanitizing `last_error` so credentials/URLs/paths never leak), and `inotify` watch counts, returning HTTP 200 when `can_deliver` is `true` and HTTP 503 otherwise.

#### Scenario: Unhealthy or retrying delivery returns HTTP 503
- **WHEN** any shared blocker is active or every configured target has a `next_retry` in the future
- **THEN** `GET /status` returns HTTP 503 with `can_deliver: false` and `Cache-Control: no-store`
