# code-quality-tooling Specification

## Purpose
Defines local and CI verification tasks (`mise.toml`, `.golangci.yml`, `.github/workflows/ci.yml`) that enforce formatting, static analysis, complexity bounds, and module tidiness.

## Requirements

### Requirement: Reproducible Toolchain and Build Verification
Local development and CI SHALL use the Go, `golangci-lint`, and `goreleaser` versions pinned in `mise.toml`, and every PR into `master` SHALL pass `mise run vendor` (with a clean `go.mod`/`go.sum` diff), `mise run test` (with `-race`), and `mise run lint`.

#### Scenario: CI build job runs verification commands in order
- **WHEN** a pull request targets `master`
- **THEN** CI runs `mise run vendor`, verifies `go.mod` and `go.sum` are unchanged, runs `mise run test`, and runs `mise run lint` before packaging

### Requirement: Formatting and Static Analysis Gate
`mise run lint` SHALL verify `gofmt` formatting via `golangci-lint fmt --diff` and run `golangci-lint run` using `.golangci.yml` without inline `//nolint` suppressions.

#### Scenario: Production function exceeds complexity threshold
- **WHEN** a production Go function exceeds the configured `gocognit` threshold in `.golangci.yml`
- **THEN** `mise run lint` fails while exempting `_test.go` files from the complexity check

#### Scenario: Formatting drift fails lint
- **WHEN** any Go file is not formatted according to `gofmt`
- **THEN** `golangci-lint fmt --diff` fails `mise run lint`
