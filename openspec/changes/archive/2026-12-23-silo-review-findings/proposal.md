# Proposal

Tracking issue: https://github.com/l3uddz/autoscan/issues/127

## Why

The review of the Silo target found two problems. The error of a rejected request contains the reason text of the server without redaction, so a proxy that repeats the request URL can put the token in the log. A scan of a folder that no longer exists counts as delivered, so it clears the `last_error` of the target.

## What Changes

- The Silo target removes the token and the password of the URL from the reason text.
- The processor skips a scan of a folder that no longer exists, as it skips a scan of a folder in no library. The scan counts as skipped, and the target keeps its `last_error`.
- The log line of a skip now names no cause in its message. The `error` field contains it.

### Out of Scope
- Rewrite rules that add `..` below a library root. Triggers clean their paths, so only such a rule could cause a full library scan.

## Capabilities

### Modified Capabilities
- `media-targets`: Redact the reason text and skip a missing folder.
- `scan-processor`: Skip a scan on `autoscan.ErrFolderMissing`.

## Impact

- **Code**: `autoscan.go`, `processor`, `targets/internal/httpapi`, `targets/internal/media`, `targets/silo`.
- **Docs**: `README.md`.
