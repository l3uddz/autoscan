# Proposal

## Why

Rapid exposed path handling bugs after the mutation backfill. Issue #133
extends that check to behavior across Autoscan and future PRs.

## What Changes

- Generate inputs and operation sequences in Go tests in each production package.
- Exercise the complete property suite in the required PR build before Gremlins.
- Mask the entire proxy password and token in Silo errors when one contains
  the other. Previously a matching substring could leave part of a credential
  visible.

## Capabilities

### Modified Capabilities

- `code-quality-tooling` gains a repeatable property test check.
- `media-targets` covers overlapping credentials in a Silo rejection.

## Impact

The existing build job uses jq to read Go test events. The redaction fix
restores the documented media target behavior. No public API, deployment
setting or external service changes.
