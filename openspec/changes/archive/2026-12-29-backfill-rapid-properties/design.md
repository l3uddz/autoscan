# Design

## Context

A test can kill each mutation of the code it exercises while missing an
entire class of inputs. Rapid varies the inputs in ordinary Go tests.

## Goals / Non-Goals

Exercise externally observable rules in every package. Keep the existing
examples, mutation thresholds and public configuration.

## Decisions

Use package-local tests so Gremlins can select them for changed lines. Use
local HTTP servers, SQLite and virtual time for repeatable tests on Linux
and macOS. A fresh run in the build covers changes in dependent packages.
Use the existing mutation launcher to keep inputs consistent across mutants.

The runner checks Go's JSON test events with jq. A name filter alone can pass
without running any tests. The runner checks Rapid's completion line for each
selected test, including the case count. Review that line when updating Rapid.

Match the token and password together in the original Silo response and
prefer the longest match. Replacing one first can hide the other from a
second pass.

## Risks / Trade-offs

Bound the generated sequences and reuse expensive resources where isolation
allows it. Give each queue example its own SQLite database. Otherwise, pending
rows from a failed example can change the outcome when Rapid tries a smaller
input. Keep fixed examples of confirmed defects for deterministic coverage.
