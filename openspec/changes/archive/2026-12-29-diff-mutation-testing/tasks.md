# Tasks

## 1. Mutation checks

- [x] 1.1 Pin Gremlins and share all mutators across both mise tasks. Check the detected flags against the installed help.
- [x] 1.2 Gate PRs using the event base SHA and document the commands. Verify with actionlint and exercise empty, surviving, uncovered and caught mutations in a temporary Git repository.

## 2. Backfill and verification

- [x] 2.1 Identify gaps with the full run and add behavioral tests for startup, migrations, queue state, targets, webhooks and filesystem events. Verify with the race detector.
- [x] 2.2 Run `mise run vendor`, check module files, then run `mise run test` and `mise run lint`. Confirm that over-complex and unreachable functions fail in isolation.
- [x] 2.3 Verify both `mise run mutation` and `mise run mutation:full` with zero survivors and zero uncovered mutants. Review timeouts.
