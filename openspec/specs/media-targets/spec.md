# media-targets Specification

## Purpose
Defines the shared target HTTP client (`targets/internal/httpapi`), shared media-server target lifecycle (`targets/internal/media`), and concrete target implementations (`plex`, `emby`, `jellyfin`, `silo`, `autoscan`).

## Requirements

### Requirement: Hardened Target HTTP Client
All targets SHALL issue HTTP requests through `targets/internal/httpapi` using `net/url` path joining and query encoding, a 30-second request timeout, a 10 MiB JSON response limit, redirect validation (same host and port, same HTTP method, no HTTPS-to-HTTP downgrade, max 10 redirects), credential redaction in logs and errors, and `autoscan.ErrTargetUnavailable` wrapping for network errors, truncated bodies, disallowed redirects, and HTTP 404/408/429/5xx (except 501).

#### Scenario: Cross-host or downgraded redirect rejected
- **WHEN** a target redirects a request to a different host, different port, different HTTP method, or from `https` to `http`
- **THEN** the client aborts the redirect and returns an error wrapping `autoscan.ErrTargetUnavailable`

#### Scenario: Oversized JSON response fails without unbounded reads
- **WHEN** a target JSON response body exceeds 10 MiB
- **THEN** `GetJSON` stops reading at the limit and returns an error

#### Scenario: Credentials omitted from errors and logs
- **WHEN** a request fails against a base URL containing `user:password@` or configured `SecretParams`
- **THEN** the error omits the raw URL and trace logs redact the password and strip secret query parameters

### Requirement: Target Configuration Validation and Identification
Each target SHALL validate its base URL (`http://` or `https://`, non-empty host, no query or fragment), rewrite regexes, and (for Plex/Emby/Jellyfin/Silo) token characters (no quotes or control characters) at startup, and be identified across restarts by kind, host, SHA-256 digest of the configured URL, and occurrence index.

#### Scenario: Invalid target URL or token fails startup
- **WHEN** a target URL has a query string or fragment, or a token contains a quote or control character
- **THEN** startup validation returns an error naming the target index (for example `plex-1`)

### Requirement: Shared Library Matching and Rate-Limited Reloading
Plex, Emby, Jellyfin, and Silo targets SHALL apply target rewrite rules, match scan folders at directory boundaries (preserving `/` or `\` separator style), reload the server's library list at most once per minute when a folder matches no library (suppressing repeated reloads for the same unmatched folder for 1 hour), and return `autoscan.ErrNoLibrary` when no library matches.

#### Scenario: Newly added library discovered via reload
- **WHEN** a scan folder matches no cached library and at least 1 minute has elapsed since the previous library load
- **THEN** the target reloads libraries from the server and sends the scan if the reloaded list contains the folder

### Requirement: Concrete Target Protocols
Each target SHALL implement its server's protocol: Plex (`>= 1.20`, `X-Plex-Token`, per-section refresh), Emby (`/emby` prefix, `X-Emby-Token`, `Created` update), Jellyfin (`MediaBrowser` token header or `ApiKey` query fallback, `Modified` update), Silo (`/api/v2` API, `Bearer` token header or `token` query fallback, one scan request per library), and Autoscan (`HEAD`/`POST` `/triggers/manual` with optional Basic auth).

#### Scenario: Plex enforces minimum server version and refreshes unique sections
- **WHEN** a Plex target connects to a server reporting a version older than `1.20`
- **THEN** initialization fails with an unsupported-version error
- **WHEN** a scan folder matches multiple locations in the same Plex section
- **THEN** Plex sends one refresh request per unique section ID

#### Scenario: Jellyfin behind Basic-auth reverse proxy
- **WHEN** a Jellyfin target URL contains `user:password@`
- **THEN** initial requests send the Jellyfin token via the `ApiKey` query parameter (not re-added on followed redirects) while redacting `ApiKey` and the userinfo password from autoscan's logs; reverse-proxy access logs may still record `ApiKey` unless configured to strip it (see `README.md`)

#### Scenario: Silo scans each enabled library
- **WHEN** a scan folder is in several enabled Silo libraries
- **THEN** Silo gets one request with `library_id` and `path` for each unique library
- **WHEN** a scan folder is only in disabled Silo libraries
- **THEN** the target returns `autoscan.ErrNoLibrary` and sends no scan request

#### Scenario: Silo behind Basic-auth reverse proxy
- **WHEN** a Silo target URL contains `user:password@`
- **THEN** the target sends the token in the `token` query parameter and redacts the token and the userinfo password from autoscan's logs

### Requirement: Silo Scan of a Missing Folder
If Silo reports that the scan folder does not exist, the Silo target SHALL request one scan of the parent folder in the same library. If the parent folder is a library root or does not exist, the target SHALL request no other scan for that library. If no library has a folder to scan, the target SHALL return `autoscan.ErrFolderMissing`. For any other rejection, the target SHALL return an error that contains the reason that Silo gives, without the token and the password of the target URL.

#### Scenario: Deleted season
- **WHEN** Silo reports that `/mnt/tv/Show/Season 1` does not exist, `/mnt/tv/Show` exists, and `/mnt/tv` is the library root
- **THEN** the target requests a scan of `/mnt/tv/Show`

#### Scenario: Deletion directly below a library root
- **WHEN** Silo reports that `/mnt/tv/Show` does not exist and `/mnt/tv` is the library root
- **THEN** the target requests no scan of `/mnt/tv` and returns `autoscan.ErrFolderMissing`

#### Scenario: Folder without read permission
- **WHEN** Silo rejects a scan with HTTP 400 for a cause other than a missing path
- **THEN** the target requests no scan of the parent folder and returns an error that does not wrap `autoscan.ErrTargetUnavailable`

#### Scenario: Reason repeats a credential
- **WHEN** the reason of a rejected request contains the token or the URL password, also in URL-encoded form
- **THEN** the error contains `xxxxx` instead of the credential

#### Scenario: One credential contains the other
- **WHEN** a Silo rejection repeats the proxy password and the token, and one contains the other
- **THEN** the error replaces each entire credential with `xxxxx` without leaving a prefix or suffix
