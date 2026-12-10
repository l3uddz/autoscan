# code-quality-tooling Specification

## Purpose
Defines local and CI verification tasks (`mise.toml`, `.golangci.yml`, `.github/workflows/ci.yml`) that enforce formatting, static analysis, complexity bounds, and module tidiness.

## Requirements

### Requirement: Reproducible Toolchain and Build Verification
Local development and CI SHALL use the Go, `golangci-lint`, `deadcode`, and `goreleaser` versions pinned in `mise.toml`, and every PR into `master` SHALL pass `mise run vendor` (with a clean `go.mod`/`go.sum` diff), `mise run test` (with `-race`), and `mise run lint`.

#### Scenario: CI build job runs verification commands in order
- **WHEN** a pull request targets `master`
- **THEN** CI runs `mise run vendor`, verifies `go.mod` and `go.sum` are unchanged, runs `mise run test`, and runs `mise run lint` before packaging

### Requirement: Formatting and Static Analysis Gate
`mise run lint` SHALL verify `gofmt` formatting via `golangci-lint fmt --diff` and run `golangci-lint run` using `.golangci.yml` with the curated full practical linter suite, enforcing a maximum cognitive complexity of 10 (`gocognit`), cyclomatic complexity of 10 (`gocyclo`), and nesting complexity score of 5 (`nestif`) on production code without inline `//nolint` suppressions.

#### Scenario: Production function exceeds complexity threshold
- **WHEN** a production Go function has cognitive complexity above 10, cyclomatic complexity above 10, or nesting complexity above 5
- **THEN** `mise run lint` fails while exempting `_test.go` files from the complexity checks

#### Scenario: Formatting drift fails lint
- **WHEN** any Go file is not formatted according to `gofmt`
- **THEN** `golangci-lint fmt --diff` fails `mise run lint`

#### Scenario: Cross-platform builds remain lint-clean on Linux and macOS
- **WHEN** `mise run lint` passes on Linux and `GOOS=darwin go build ./...` runs
- **THEN** `.golangci.yml` does not force removal of cross-platform type conversions required by `darwin`

### Requirement: Whole-Program Dead Code Gate
`mise run lint` SHALL run `deadcode ./cmd/autoscan` to verify that no non-generated production function compiled in the active build configuration is unreachable from `main()`.

#### Scenario: Function referenced only by tests fails dead-code check
- **WHEN** a non-generated production function compiled in the active build configuration is called only from `_test.go` files and is unreachable from `./cmd/autoscan`
- **THEN** `deadcode ./cmd/autoscan` reports the unreachable function and fails `mise run lint`
