# Design

## Context

See `proposal.md` for motivation and scope (tracking issue `#121`). Autoscan is a compact (~4.9 kLoC production Go) single-binary service targeting Linux (`amd64`, `arm64`, `arm/v7`) and macOS (`darwin`) with `CGO_ENABLED=0`. All refactors must preserve runtime behavior, YAML `config.yml` compatibility, HTTP endpoints, and SQLite migration compatibility (`schema_migration` with `component = 'processor'`).

## Goals / Non-Goals

**Goals:**
- Enforce a curated full practical `golangci-lint` suite with cognitive/cyclomatic complexity ≤10 and whole-program `deadcode ./cmd/autoscan` without any `//nolint` directives.
- Eliminate dead production functions, leaky cross-package coupling, and multi-responsibility files while keeping every package idiomatic and easy to navigate.
- Sequence changes into small, reviewable, behavior-preserving commits that keep tests and linters passing at each step.

**Non-Goals:**
- Altering runtime semantics (such as making HTTP webhook triggers cancel SQLite writes on client disconnect).
- Introducing speculative interfaces, factories, or shared abstractions across packages with distinct domain rules.

## Decisions

### 1. Curated full `golangci-lint` suite + `deadcode` instead of `default: all`
- **Decision:** Explicitly enable ~60 high-signal linters in `.golangci.yml` (`govet`, `staticcheck` all, `unused`, `unparam`, `ineffassign`, `wastedassign`, `errcheck`, `errchkjson`, `errorlint`, `bodyclose`, `rowserrcheck`, `sqlclosecheck`, `contextcheck`, `noctx`, `gosec`, `gocritic`, `modernize`, `zerologlint`, `gocognit <= 10`, `gocyclo <= 10`, `nestif <= 5`, `dupl`, `revive`, `nilerr`, `nilnesserr`, `nilnil`, `fatcontext`, `containedctx`, `prealloc`, `perfsprint`, `recvcheck`, `thelper`, `tparallel`, `usestdlibvars`, `usetesting`, `misspell`, `dupword`, etc.), paired with `go:golang.org/x/tools/cmd/deadcode` pinned in `mise.toml` and executed in `mise run lint`.
- **Alternatives considered:**
  - `linters.default: all` in `.golangci.yml`: Rejected because v2.15.0 enables mutually contradictory formatting linters (`wsl_v5` vs `nlreturn`, `nonamedreturns` vs `nakedret`), irrelevant framework linters (`arangolint`, `clickhouselint`, `promlinter`, `ginkgolinter`), and style linters hostile to idiomatic Go in this repo (`exhaustruct_v5`, `ireturn`, `mnd`, `err113`, `wrapcheck`, `gochecknoglobals`, `varnamelen`, `tagliatelle`).
  - Relying solely on `golangci-lint`'s `unused`: Rejected because `unused` skips anything referenced by `_test.go`, missing `(*datastore).Upsert` and `inotify.New`.
- **Intentional exclusions in `.golangci.yml` (documented inline, zero `//nolint`):**
  - `unconvert` left disabled: flags `uint64(st.Dev)` in `triggers/inotify/fileid_unix.go:24` on Linux amd64, but removing it breaks `GOOS=darwin` (`st.Dev` is `int32` on macOS).
  - `iface` left disabled: false-positives on `autoscan.Target` in the root vocabulary package.
  - `gosec` excludes `G304`: opening the user-configured `--config` file in `cmd/autoscan/config.go` is core CLI behavior.
  - `errcheck` excludes cleanup-only calls (`(*database/sql.Tx).Rollback`, `(*database/sql.Rows).Close`, `(*os.File).Close`, `(*database/sql.DB).Close`, `(net.Listener).Close`) where deferred close/rollback errors after commit or error-path cleanup are intentionally ignored.
  - `revive` disables `exported` and `package-comments` rules so we do not add signature-restating docstrings solely to appease a linter while keeping `unused-parameter` and structural checks active.

### 2. Unify `autoscan.ProcessorFunc` with `context.Context` while keeping webhook behavior identical
- **Decision:** Change `autoscan.ProcessorFunc` to `func(context.Context, ...Scan) error`, fold `Processor.AddContext` into `Processor.Add`, delete `(*datastore).Upsert`, and fold `inotify.NewWithContext` into `inotify.New`. In `triggers/webhook/webhook.go`, call `h.callback(context.WithoutCancel(reqCtx), scans...)` to preserve non-canceling HTTP behavior while retaining request context values and satisfying `contextcheck`.
- **Alternatives considered:**
  - Keeping both `Add`/`AddContext` and `New`/`NewWithContext`: Rejected because `deadcode ./cmd/autoscan` fails on `inotify.New` and `datastore.Upsert`, and `autoscan` is distributed as a binary rather than a versioned Go library.
  - Passing `r.Context()` inside `triggers/webhook`: Deferred as an explicit behavior change—would abort SQLite upserts if a webhook client times out or disconnects mid-write.

### 3. Encapsulate `watchIndex` and split `triggers/inotify` & `triggers/webhook` by responsibility
- **Decision:**
  - In `triggers/inotify`: extract a `watchIndex` struct into `watch.go` owning `mu`, `watched`, `watchedByID`, and `watchedSubtrees` behind `watch(watcher, dir)` and `removeBelow(watcher, dir)`, removing manual `*Locked` methods from `Trigger`; move `queue` into `queue.go` (matching existing `queue_test.go` / `queue_unix_test.go`) and pass `context.WithoutCancel(ctx)` into `q.flush(ctx)` for `contextcheck`.
  - In `triggers/webhook`: move lines 223–375 into `path.go` and deduplicate `cleanSharePath` via `cleanRootedSuffix`.
- **Alternatives considered:** Splitting into separate Go packages (`triggers/inotify/queue`, `triggers/webhook/winpath`). Rejected (YAGNI/KISS): file splits inside existing packages keep internal types unexported and avoid cross-package plumbing.

### 4. Encapsulate `migrate` inside `processor.New`
- **Decision:** Construct `migrate.New(c.DB, "migrations")` inside `processor.New` and remove `Migrator` from `processor.Config`. Keep the `migrate` package and `schema_migration` (`component = 'processor'`) untouched for full SQLite backward compatibility.
- **Alternatives considered:** Keeping `Migrator` in `processor.Config` as optional. Rejected (YAGNI): no second caller or alternative migrator exists anywhere in the codebase.

### 5. Decouple `cmd/autoscan/config.go` from `targets/plex`
- **Decision:** Replace the `[]plex.Config` alias loop in `verbosityWarnings` with a generic helper `collectVerbosity[T any](kind string, items []T, get func(T) string)` and a `c.webhookTriggers()` helper shared by `checkTriggerNames` and `verbosityWarnings`. Remove unused `app`/`filename` args from `defaultConfigDirectory` and add an `authConfig` struct with `enabled()` and `incomplete()` methods.

### 6. Tempting abstractions explicitly rejected (KISS / YAGNI / Sandi Metz)
- **Do not merge `triggers/sonarr` and `triggers/radarr`**: Despite both having cognitive complexity 14 today, their JSON schemas and `Rename` semantics differ (Sonarr scans per-file relative paths; Radarr scans `movie.folderPath` directly for older releases). Extract `renameFolders` locally in each package instead.
- **Do not split `targets/internal/media.API`**: All three media targets need `Libraries` for `ErrNoLibrary` detection and log fields; ignoring `libs` in Emby/Jellyfin `Scan` is simpler than a split interface hierarchy.
- **Do not merge `manual.Config` with `webhook.Config`**: `KnownFields(true)` relies on `manual.Config` not declaring a `name` YAML key.
- **Do not change `removeDelivery` shutdown semantics**: Keep `context.Background()` (via `BeginTx`/`ExecContext` to satisfy `noctx`) so a scan already accepted by a target still commits during shutdown.

### 7. Targeted complexity & clean-code extractions
- `processor/delivery.go`: extract `handleScanError` from `deliverScan` (15 → ≤8); rename `(*targetWorker).rejects` to `recordRejection`.
- `processor/delivery_store.go`: extract `marshalTargetIDs` from `configureTargets` (11 → ≤6); use `BeginTx`/`ExecContext`.
- `processor/status.go`: return `(time.Time, bool, error)` from `oldestPendingScan` to satisfy `nilnil`.
- `cmd/autoscan/main.go`: extract `serveAndWait` from `run` (14 → ≤8); use `net.ListenConfig.Listen` for `noctx`.
- `cmd/autoscan/config.go`: extract `durationWarnings` and `triggerTargetWarnings` from `validateConfig` (13 → ≤7).
- `triggers/inotify/inotify.go`: extract `visitDirEntry` from `watchTree` (13 → ≤7); extract `pendingScans` from `queue.flush` (11 → ≤7).
- `targets/internal/httpapi/httpapi.go`: replace the 6-arg `send` with an unexported `request` struct.
- `autoscan.go`: compile rewrite regexes in a single loop inside `NewRewriter` (resolving `gosec G602`).

## Risks / Trade-offs

- **[Risk] Exported Go API signatures change (`autoscan.ProcessorFunc`, `inotify.New`, `processor.Config.Migrator`)** → Mitigation: Confirm with maintainer before applying; autoscan is shipped as a standalone binary/Docker image, and no external Go module consumers are supported, while all runtime/CLI/YAML/HTTP/SQLite contracts remain 100% unchanged.
- **[Risk] Cross-platform build regressions (`GOOS=darwin`, `linux/arm/v7`) from stricter linters** → Mitigation: Leave `unconvert` disabled, and verify `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/autoscan` during apply in addition to `mise run test` and `mise run lint`.
- **[Risk] `noctx` changes to `removeDelivery` accidentally canceling commit on shutdown** → Mitigation: Explicitly pass `context.Background()` into `BeginTx`/`ExecContext` in `removeDelivery` and verify existing shutdown tests pass.
- **[Risk] `mise.toml` pinning `deadcode` requires `mise install` in CI and locally** → Mitigation: Pin an exact version matching Go 1.27 (`go:golang.org/x/tools/cmd/deadcode@v0.53.0` or matching tool version) in `mise.toml` so CI's `mise-action` installs it automatically.

## Open Questions

- Should HTTP webhook triggers (`triggers/webhook/webhook.go`) switch from `context.Background()` to `r.Context()` when calling `h.callback`, or stay on `context.Background()` to preserve current behavior? (Default in this plan: preserve `context.Background()`.)
