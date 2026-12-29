# Proposal

## Why

Rapid exposed two problems in #131. A bare drive can turn into a scan of the
drive root, and a changed separator can prevent a library match.

## What Changes

- Preserve drive-relative paths until rewrite and validation.
- Keep the separator of a Windows share or device root when joining file paths.
- Add fixed examples and a generated path test to the existing Go suite.
- Keep generated inputs stable during mutation testing and avoid saving
  examples from deliberately broken code.

## Capabilities

### Modified Capabilities

- `webhook-triggers` covers joining base folders and relative file paths.

## Impact

Sonarr and Radarr share the affected code. Rapid is a test dependency.
Public Go signatures, configuration, target matching and CI jobs stay the same.
