# Tasks

## 1. Core Types, Callbacks, and Dead Code Removal

- [x] 1.1 Simplify `NewRewriter` in `autoscan.go` to compile rewrite patterns in a single loop without parallel-slice indexing, and verify `go test -race .` passes.
- [x] 1.2 Update `autoscan.ProcessorFunc` to `func(context.Context, ...Scan) error`, fold `Processor.AddContext` into `Processor.Add`, remove unreachable `(*datastore).Upsert`, fold `inotify.NewWithContext` into `inotify.New`, pass `context.WithoutCancel(reqCtx)` in `triggers/webhook/webhook.go` for `h.callback`, and update all callers and tests; verify `go test -race ./...` passes.
- [x] 1.3 Encapsulate `migrate.New(c.DB, "migrations")` inside `processor.New`, remove `Migrator` from `processor.Config`, remove `migrate` imports from `cmd/autoscan`, update `migrate/util.go` to use context-aware SQL calls (`noctx`), and update processor/cmd tests; verify `go test -race ./migrate/... ./processor/... ./cmd/autoscan/...` passes.

## 2. Processor and Target Cleanups

- [x] 2.1 Refactor `processor/delivery.go` (`deliverScan` cognitive complexity ≤10 via `handleScanError`; rename `(*targetWorker).rejects` to `recordRejection`), `processor/delivery_store.go` (`configureTargets` ≤10 via `marshalTargetIDs` + context-aware SQL calls preserving `context.Background()` in `removeDelivery`), `processor/datastore.go` (context-aware SQL calls in `storeScanTimesInUTC`), and `processor/status.go` (return `(time.Time, bool, error)` from `oldestPendingScan`); add `t.Helper()` to `getDatastore` in `processor/datastore_test.go` and verify `go test -race ./processor/...` passes.
- [x] 2.2 Replace the 6-parameter `httpapi.send` in `targets/internal/httpapi/httpapi.go` with an unexported `request` struct, add `t.Helper()` to `newTestClient` and check the `http.Flusher` assertion in `targets/internal/httpapi/httpapi_test.go`; verify `go test -race ./targets/...` passes.

## 3. Trigger Decomposition and Complexity Reduction

- [x] 3.1 Split `triggers/inotify/inotify.go`: extract `watchIndex` (`mu`, `watched`, `watchedByID`, `watchedSubtrees`) into `triggers/inotify/watch.go`, move `queue` into `triggers/inotify/queue.go`, extract `visitDirEntry` from `watchTree` and `pendingScans` from `queue.flush` (both ≤10), and pass `context.WithoutCancel(ctx)` into `q.flush(ctx)`; verify `go test -race ./triggers/inotify/...` passes.
- [x] 3.2 Split cross-platform path helpers from `triggers/webhook/webhook.go` into `triggers/webhook/path.go`, reuse `cleanRootedSuffix` in `cleanSharePath`, extract `renameFolders` in `triggers/radarr/radarr.go` and `triggers/sonarr/sonarr.go` (keeping both parsers independent and ≤10), and replace `"POST"` with `http.MethodPost` in `triggers/manual/manual_test.go`; verify `go test -race ./triggers/...` passes.

## 4. CLI Configuration and Wiring Cleanup

- [x] 4.1 Refactor `cmd/autoscan/config.go` to drop the `targets/plex` import using a generic `collectVerbosity` helper and `c.webhookTriggers()`, extract `durationWarnings` and `triggerTargetWarnings` from `validateConfig` (≤10), remove unused `app`/`filename` parameters from `defaultConfigDirectory`, and introduce `authConfig` with `enabled()` / `incomplete()` used across `config.go`, `main.go`, and `router.go`; verify `go test -race ./cmd/autoscan/...` passes.
- [x] 4.2 Refactor `cmd/autoscan/main.go` to extract `serveAndWait` from `run` (≤10) and use `net.ListenConfig.Listen` in `startServers` (`noctx`), and replace unused handler parameter names with `_` in `cmd/autoscan/router.go` and tests; verify `go test -race ./cmd/autoscan/...` passes.

## 5. Strict Lint and Dead-Code Enforcement

- [x] 5.1 Update `.golangci.yml` to enable the curated full practical linter suite (`gocognit` ≤10, `gocyclo` ≤10, `nestif` ≤5, `unparam`, `ineffassign`, `wastedassign`, `errcheck`, `errchkjson`, `errorlint`, `bodyclose`, `rowserrcheck`, `sqlclosecheck`, `contextcheck`, `noctx`, `gosec`, `gocritic`, `modernize`, `zerologlint`, `nilerr`, `nilnesserr`, `nilnil`, `revive`, `dupl`, `prealloc`, `perfsprint`, `recvcheck`, `thelper`, `tparallel`, `usestdlibvars`, `usetesting`, `misspell`, `dupword`, etc.) with documented rationale comments for intentional exclusions (`unconvert`, `iface`, `gosec G304`, cleanup `errcheck` functions, `revive` docstring rules) and zero `//nolint` directives.
- [x] 5.2 Pin `go:golang.org/x/tools/cmd/deadcode` in `mise.toml`, add `deadcode ./cmd/autoscan` to `[tasks.lint]`, and update `AGENTS.md` to document the max complexity of 10, the updated lint gate, and archiving OpenSpec changes before reporting a PR ready for review.

## 6. Full Verification

- [x] 6.1 Run `mise run vendor`, verify `git diff --exit-code -- go.mod go.sum`, run `mise run test`, run `mise run lint` (including `deadcode ./cmd/autoscan`), and verify cross-platform compilation with `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build ./cmd/autoscan` and `GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build ./cmd/autoscan`.

## Workflow follow-up

- Archive `solid-cleanup-and-strict-lint` via `openspec archive`, verify `openspec validate --all --strict`, and commit the synced specs and archived change before reporting the PR as ready for review.
