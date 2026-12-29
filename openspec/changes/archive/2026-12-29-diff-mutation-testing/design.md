# Design

## Context

The protected branch requires `build`. Its checkout includes the PR merge commit and full history. GitHub reuses the same build steps for releases.

## Goals / Non-Goals

Give contributors the same failure locally and in CI. Keep a full check available for test-only changes. Avoid a new service, a stored list of accepted survivors or a separate release gate.

## Decisions

- Run the PR check after lint in `build`. A standalone job would need a branch ruleset change. The event's base SHA fixes the comparison even if `master` advances.
- Use the pinned Gremlins build for short tests and coverage limited to changed packages. A single Bash script reads every mutator flag from its help, including those disabled by default. Disable external Git diff drivers so Gremlins receives a standard patch.
- Run the full backfill once and fix the gaps. Run it again for releases and tool upgrades because a test-only change can affect unchanged lines.
- Keep the CLI in scope. Check process exits with subprocess tests and exclude only those two exit conditions and one slice capacity calculation. All other mutations use the same thresholds.

## Risks / Trade-offs

- Some mutations intentionally never return. Bound test memory and duration, retry timeouts serially and inspect repeated hangs separately.
- CI exercises the Linux build. The launcher uses Bash syntax available on macOS, and cross-builds check that refactors still compile on the other release platforms.
