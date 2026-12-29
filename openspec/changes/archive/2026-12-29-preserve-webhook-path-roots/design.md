# Design

## Context

A Windows prefix can contain backslashes even when folders use forward slashes.
The media target matches the resulting folder against a library path literally.

## Goals / Non-Goals

Keep the input path form for rewrite rules. Leave Unix paths, the order of
validation and target matching alone.

## Decisions

Extract the file's parent before joining it to the base. Use the last separator
in the base and keep a bare drive relative. Go's filepath package follows the
host OS, so the shared webhook code uses strings on Linux and macOS.

Generate paths in the Go suite with Rapid to exercise combinations and shrink
failures. Gremlins runs the tests with a fixed seed and disables failure file
writes. Otherwise a successful mutation run could save failing examples in
the checkout.

## Risks / Trade-offs

A random sample can miss a particular root. Fixed regression cases cover the
observed failures on every run, including short mutation runs.
