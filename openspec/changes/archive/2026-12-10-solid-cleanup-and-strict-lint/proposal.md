# Proposal

Tracking issue: https://github.com/l3uddz/autoscan/issues/121

## Why

A codebase-wide SOLID/YAGNI/DRY/KISS audit and read-only linter pass identified structural debt that slows down maintenance—including an 801-line `triggers/inotify/inotify.go` combining three responsibilities, two dead production functions (`(*datastore).Upsert` and `inotify.New`) invisible to per-package `unused`, leaky cross-package wiring in `cmd/autoscan`, and 9 functions exceeding a cognitive complexity of 10. Tightening `golangci-lint` to a comprehensive practical suite (complexity ≤10) and adding whole-program `deadcode` checks in `mise run lint` will catch these regressions automatically while refactoring the existing debt cleanly.

## What Changes

### Tooling & Static Analysis
- Expand `.golangci.yml` from 4 linters to a curated full practical suite of high-signal linters (including `gocognit` ≤10, `gocyclo` ≤10, `nestif` ≤5, `unparam`, `ineffassign`, `wastedassign`, `errcheck`, `errchkjson`, `errorlint`, `bodyclose`, `rowserrcheck`, `sqlclosecheck`, `contextcheck`, `noctx`, `gosec`, `gocritic`, `modernize`, `zerologlint`, `nilerr`, `nilnesserr`, `nilnil`, `revive`, `dupl`, `prealloc`, `perfsprint`, `recvcheck`, `thelper`, `tparallel`, `usestdlibvars`, `usetesting`, `misspell`, `dupword`, etc.) with zero inline `//nolint` directives.
- Pin `go:golang.org/x/tools/cmd/deadcode` in `mise.toml` and run `deadcode ./cmd/autoscan` as part of `mise run lint`.
- Update `AGENTS.md` to reflect the lowered complexity ceiling (10) and expanded lint gate.

### Behavior-Preserving SOLID / YAGNI / DRY / KISS Refactors
- **Dead code & callback unification** (**Go API change** — internal packages of the `autoscan` binary): Remove unreachable `(*datastore).Upsert` and `inotify.New`, unify `autoscan.ProcessorFunc` to `func(context.Context, ...Scan) error`, fold `inotify.NewWithContext` into `inotify.New`, and fold `Processor.AddContext` into `Processor.Add`. Webhook triggers pass `context.WithoutCancel(reqCtx)` when calling `h.callback` so client disconnects do not cancel scan submission while retaining request context values and satisfying `contextcheck`.
- **SRP decomposition in `triggers/inotify`**: Extract `watchIndex` (mutex + `watched`/`watchedByID`/`watchedSubtrees`) into `triggers/inotify/watch.go` and move `queue` into `triggers/inotify/queue.go`. Pass `context.WithoutCancel(ctx)` into `q.flush(ctx)` to satisfy `contextcheck`.
- **SRP & DRY in `triggers/webhook`**: Move cross-platform path helpers (`CleanFolder`, `ParentFolder`, `FileFolder`, UNC/device helpers) into `triggers/webhook/path.go`, and reuse `cleanRootedSuffix` in `cleanSharePath`.
- **DIP / DRY / YAGNI in `cmd/autoscan`**: Remove the `targets/plex` import from `cmd/autoscan/config.go` via a generic `collectVerbosity` helper and shared `webhookTriggers()` helper; remove unused `app`/`filename` parameters from `defaultConfigDirectory`; extract an `authConfig` type with `enabled()` / `incomplete()` predicates.
- **Encapsulation in `processor` / `migrate`** (**Go API change**): Construct `migrate.New(c.DB, "migrations")` inside `processor.New` and remove `Migrator` from `processor.Config`, dropping the `"migrations"` directory coupling and `migrate` import from `cmd/autoscan`.
- **Cognitive complexity ≤10 (9 functions)**: Extract focused helpers in `processor/delivery.go` (`deliverScan`), `cmd/autoscan/main.go` (`run`), `triggers/radarr/radarr.go` (`parse`), `triggers/sonarr/sonarr.go` (`parse`), `cmd/autoscan/config.go` (`validateConfig`, `verbosityWarnings`), `triggers/inotify/inotify.go` (`watchTree`), `triggers/inotify/queue.go` (`flush`), and `processor/delivery_store.go` (`configureTargets`).
- **CQS, parameter explosion, and lint-readiness cleanups**: Rename `(*targetWorker).rejects` to `recordRejection`; replace the 6-argument `httpapi.send` with an unexported `request` struct; simplify `autoscan.NewRewriter` to a single loop (resolving `gosec G602`); return `(time.Time, bool, error)` from `oldestPendingScan` (resolving `nilnil`); update production SQL/listener calls to context-aware methods (`noctx`); clean up test helpers (`thelper`, `forcetypeassert`, `usestdlibvars`) and unused handler params (`_`).

### Out of Scope
- Changing observable runtime behavior (config YAML format, HTTP routes/status codes, webhook request cancellation semantics, SQLite schema/migrations, retry schedules, or target protocols).
- Merging `triggers/sonarr` and `triggers/radarr` parsers (distinct upstream event schemas and rename rules), splitting `targets/internal/media.API`, or merging `manual.Config` with `webhook.Config`.
- Enabling `default: all` in `.golangci.yml` or linters that conflict with cross-platform builds (`unconvert` breaks `GOOS=darwin` on `fileid_unix.go:24`) or domain design (`iface` flags `autoscan.Target`).

## Capabilities

### New Capabilities
<!-- None: no new runtime capabilities are introduced. -->

### Modified Capabilities
- `code-quality-tooling`: Tighten the static analysis gate in `.golangci.yml` (curated full practical linter suite, `gocognit` and `gocyclo` max 10, `nestif` max 5) and add whole-program `deadcode ./cmd/autoscan` reachability checking to `mise run lint`.

## Impact

- **Tooling & docs**: `.golangci.yml`, `mise.toml`, `AGENTS.md`.
- **Production code**: `autoscan.go`, `cmd/autoscan/{main,config,router,database}.go`, `migrate/util.go`, `processor/{processor,datastore,delivery,delivery_store,status}.go`, `targets/internal/httpapi/httpapi.go`, `triggers/inotify/{inotify,watch,queue}.go`, `triggers/webhook/{webhook,path}.go`, `triggers/{radarr,sonarr}/...`.
- **Tests**: Updated call sites for `ProcessorFunc`/`Add`/`UpsertContext`/`inotify.New`/`processor.Config` plus `thelper`/`forcetypeassert`/`usestdlibvars` fixes.
- **External compatibility**: Zero breaking changes to CLI flags, `config.yml`, HTTP API, Docker image, or SQLite database files. Exported Go signatures in `autoscan`, `processor`, and `triggers/inotify` are tightened (confirmed Go-only API surface for an application repo).
