# Proposal

## Why

[Issue #129](https://github.com/l3uddz/autoscan/issues/129) asks for continuous mutation testing. A test can execute a line and still pass when the line makes the wrong decision.

## What Changes

- Require mutation tests for changed Go code in PRs into `master`.
- Check the existing code once in full and strengthen tests for the gaps it reveals.
- Keep the existing race, complexity, dead-code and static analysis checks.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `code-quality-tooling` gains local and CI mutation checks.

## Impact

The required build can now fail before packaging a PR. The server logs each listener synchronously before starting its serving goroutine. The remaining internal refactors preserve service behavior. Changes to the public Go API, configuration, storage, release process and branch rules are out of scope.
