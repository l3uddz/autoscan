# code-quality-tooling Specification

## Purpose
Defines the local and CI checks for formatting, static analysis, complexity, unreachable code, module tidiness and mutation testing.

## Requirements

### Requirement: Reproducible Toolchain and Build Verification
Local development and CI SHALL use the Go, `golangci-lint`, `deadcode`, `jq`, `goreleaser`, and `gremlins` versions pinned in `mise.toml`. `mise run setup` SHALL install the pinned toolchain and configure `core.hooksPath` to `.githooks`. Every PR into `master` SHALL pass `mise run vendor` (with a clean `go.mod`/`go.sum` diff), `mise run test` (with `-race`), `mise run lint`, `mise run rapid:diff`, `mise run rapid`, and `mise run mutation` in order before packaging.

#### Scenario: CI build job runs verification commands in order
- **WHEN** a pull request targets `master`
- **THEN** CI runs `mise run vendor`, verifies `go.mod` and `go.sum` are unchanged, runs `mise run test`, runs `mise run lint`, runs `mise run rapid:diff` against the PR base commit, runs `mise run rapid`, and runs `mise run mutation` against the PR base commit before packaging

#### Scenario: Local setup configures the pre-push hook
- **WHEN** a contributor runs `mise run setup`
- **THEN** Git `core.hooksPath` points to `.githooks` and `.githooks/pre-push` enforces `mise run rapid:diff` on branch pushes that change Go files while skipping branch deletions and tag pushes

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

### Requirement: Go Declaration Documentation Gate
`mise run lint` SHALL run `godoclint` with `default: none`, `enable: [require-doc]`, and `ignore-unexported: false` across the active OS and the alternate OS (`GOOS=windows` on Unix, `GOOS=linux` on Windows), including unexported declarations and `_test.go` files, without inline `//nolint` suppressions.

#### Scenario: Undocumented Go declaration fails lint
- **WHEN** any exported or unexported Go declaration in production or `_test.go` code lacks a doc comment
- **THEN** `godoclint` (`require-doc`) fails `mise run lint`

#### Scenario: Undocumented non-Unix build-tagged declaration fails lint on Unix
- **WHEN** a Go declaration behind `//go:build !unix` lacks a doc comment and `mise run lint` runs on Linux
- **THEN** the `GOOS=windows` `golangci-lint run` pass fails `mise run lint`

### Requirement: Whole-Program Dead Code Gate
`mise run lint` SHALL run `deadcode ./cmd/autoscan` to verify that no non-generated production function compiled in the active build configuration is unreachable from `main()`.

#### Scenario: Function referenced only by tests fails dead-code check
- **WHEN** a non-generated production function compiled in the active build configuration is called only from `_test.go` files and is unreachable from `./cmd/autoscan`
- **THEN** `deadcode ./cmd/autoscan` reports the unreachable function and fails `mise run lint`

### Requirement: Mutation testing on pull requests
The required build for each PR into `master` SHALL run `mise run mutation` before packaging, comparing the checkout with the PR base commit. Locally the task SHALL compare against the merge base with `origin/master` unless `BASE` supplies another revision.

#### Scenario: Changed Go code contains a test gap
- **WHEN** a mutation on a changed line survives or no test covers it
- **THEN** the task fails and reports the affected line

#### Scenario: No production Go code changed
- **WHEN** a PR changes only documentation
- **THEN** the mutation check succeeds without evaluating mutations in unchanged code

### Requirement: Full and focused mutation checks
The project SHALL provide `mise run mutation:full` to check all packages or the packages supplied after `--`. Both mutation tasks SHALL enable every mutator from the pinned tool and require 100% test efficacy and 100% mutant coverage.

#### Scenario: A test for unchanged code is weakened
- **WHEN** the weakened test lets a mutation survive in an unchanged package
- **THEN** both the full run and a run targeting that package fail

#### Scenario: A mutation causes a hang
- **WHEN** a mutant times out
- **THEN** the tool retries it in isolation and reports any repeated timeout separately from the scores

### Requirement: Diff-scoped property coverage gate
The project SHALL provide `mise run rapid:diff` (run in `.githooks/pre-push` and in PR CI against the PR base commit) to fail whenever any added or modified executable production Go line since the merge base with `BASE` (default `origin/master`) is not exercised by at least one `TestRapid...` property. The check SHALL fall back to consuming packages via `-coverpkg` when needed and share `unleash.exclude-files` exclusions from `.gremlins.yaml`.

#### Scenario: Uncovered changed production line fails rapid:diff
- **WHEN** a branch adds or modifies an executable production Go line not executed by any `TestRapid...` property in its package or any consuming package
- **THEN** `mise run rapid:diff` and `.githooks/pre-push` fail and report the exact file, line range, enclosing function, and snippet

#### Scenario: Consuming package property satisfies cross-module fallback
- **WHEN** a changed executable production Go line is not executed by its own package's `TestRapid...` tests but is executed by a consuming package's `TestRapid...` test
- **THEN** `mise run rapid:diff` falls back to consuming packages with `-coverpkg` and passes

### Requirement: Auditable escape-hatch annotations and property naming
Escape-hatch annotations (`//norapid: <reason>` and `//nomutant:<mutator> <reason>`) SHALL require a non-empty reason. Bare, malformed, dangling, or file-level `//norapid:` annotations, bare or reasonless `//nomutant` annotations, and unregistered `Test*` functions calling `rapid.Check` or `rapid.MakeCheck` SHALL fail `mise run lint`, `mise run rapid:diff`, and `mise run mutation`.

#### Scenario: Bare or reasonless escape-hatch annotation is rejected
- **WHEN** production Go code contains bare `//norapid`, `//norapid:` with no reason, file-level or dangling `//norapid:`, bare `//nomutant`, spaced `// nomutant:`, or reasonless `//nomutant:<mutator>`
- **THEN** `mise run lint`, `mise run rapid:diff`, and `mise run mutation` fail and report the exact file and line

#### Scenario: Unregistered or skipped Rapid property is rejected
- **WHEN** a `*_test.go` file defines a `Test*` function calling `rapid.Check` without the `TestRapid` prefix, or a `TestRapid...` test skips or exits without completing `rapid.Check`
- **THEN** `mise run rapid:diff` fails and reports the offending test

### Requirement: Property tests alongside mutation testing
The required PR build SHALL run 1,000 fresh cases per Rapid property across
all Go packages before the diff mutation check. Gremlins SHALL give the
baseline and each mutant the same generated inputs and disable writing
Rapid failure files.

#### Scenario: Missing or incomplete property tests
- **WHEN** a package has no `TestRapid` property or a selected test skips or runs too few cases
- **THEN** the required build fails and names the package

#### Scenario: An input exposes a defect outside the diff
- **WHEN** a generated property fails in any package
- **THEN** the required build fails and reports the failing input for replay

#### Scenario: A generated input kills a mutant
- **WHEN** a property fails only on a mutation
- **THEN** Gremlins counts the kill and leaves no failure example in the checkout
