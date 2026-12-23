# Proposal

Tracking issue: https://github.com/l3uddz/autoscan/issues/125

## Why

Autoscan can only reach Silo through the `jellyfin` target, and only if the Jellyfin compatibility server of Silo is on. An owner who keeps that server off has no target for Silo. The built-in webhook of Silo only parses Sonarr and Radarr events.

## What Changes

- Add the target `targets.silo`. It takes the fields of the other media targets and uses the `/api/v2` API of Silo.
- Scan the parent folder if the scan folder no longer exists on the Silo server, without starting a full library scan.
- Name Silo in `README.md`, the Unraid template, and `ca_profile.xml`.

### Internal changes
- `httpapi` returns a `ResponseError` with the status and the response body. The error message does not change.
- `media` has a `UniqueByID` helper, which the Plex target now uses for its existing rule. The behavior of the Plex target does not change.

### Out of Scope
- The webhook receiver of Silo.
- The behavior of the other targets for a folder that no longer exists.

## Capabilities

### Modified Capabilities
- `media-targets`: Add the Silo target.

## Impact

- **Code**: `targets/silo`, `targets/internal/httpapi`, `targets/internal/media`, `targets/plex`, `cmd/autoscan`.
- **Docs**: `README.md`, `AGENTS.md`, `unraid/autoscan.xml`, `ca_profile.xml`.
