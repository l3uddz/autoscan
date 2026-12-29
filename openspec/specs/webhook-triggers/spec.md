# webhook-triggers Specification

## Purpose
Defines the shared HTTP webhook pipeline (`triggers/webhook`), manual trigger (`triggers/manual`), `-arr` webhook triggers (`sonarr`, `radarr`, `lidarr`, `readarr`), and cross-platform Unix/Windows/UNC path handling.

## Requirements

### Requirement: Shared Webhook Request Pipeline
Every webhook trigger SHALL parse its HTTP request into an `Event`, ignore `Test` events with HTTP 200, apply configured regex rewrite rules in first-match order, deduplicate rewritten folders while preserving order, reject any folder that is not an absolute Unix or Windows path after rewriting with HTTP 400, and forward scans with the trigger's priority and a shared timestamp to the processor callback.

#### Scenario: Test event acknowledged without scanning
- **WHEN** a webhook receives an event with type `Test` (case-insensitive)
- **THEN** the handler logs receipt, does not invoke the processor callback, and responds with HTTP 200

#### Scenario: Relative folder after rewrite rejected
- **WHEN** a rewritten folder does not start with `/`, `\\`, or a Windows drive letter followed by `\` or `/` (for example `tv/Show`, `C:TV\Show`, or `C:`)
- **THEN** the handler responds with HTTP 400 and enqueues no scans from the request

#### Scenario: Oversized JSON body rejected
- **WHEN** an `-arr` webhook request body exceeds 10 MiB (including trailing bytes after the first JSON value)
- **THEN** JSON decoding fails and the handler responds with HTTP 400

### Requirement: Route Registration and Authentication
HTTP triggers SHALL mount under `/triggers` and share Basic authentication with `/status` whenever both `authentication.username` and `authentication.password` are non-empty, while `/health` remains unauthenticated.

#### Scenario: Unique trigger route names enforced
- **WHEN** two `-arr` triggers share a `name`, or a `name` starts with `/`, equals `manual`, starts with `manual/`, or contains `{`, `}`, or `*`
- **THEN** startup configuration validation fails with an error

#### Scenario: Basic authentication applied only when both credentials exist
- **WHEN** both `authentication.username` and `authentication.password` are set
- **THEN** `/status` and `/triggers/*` require HTTP Basic authentication and `/health` returns HTTP 200 without authentication

### Requirement: Manual Trigger Behavior
The manual trigger at `/triggers/manual` SHALL serve its embedded HTML form on `GET`, return HTTP 200 on `HEAD`, and scan all cleaned `dir` query parameters on other HTTP methods, returning HTTP 400 when `dir` is missing or empty.

#### Scenario: Manual scan with multiple directories
- **WHEN** a client sends `POST /triggers/manual?dir=/a/b&dir=/c/d`
- **THEN** each directory is cleaned, rewritten, validated as absolute, and submitted to the processor

#### Scenario: Missing or empty dir parameter
- **WHEN** a client sends `POST /triggers/manual` without `dir` or with `dir=`
- **THEN** the handler responds with HTTP 400

### Requirement: Upstream -arr Event Parsing and Cross-Platform Paths
Each `-arr` trigger SHALL parse its upstream event schema (`Sonarr`: `Download`, `EpisodeFileDelete`, `SeriesDelete`, `Rename`; `Radarr`: `Download`, `MovieFileDelete`, `MovieDelete`, `Rename`; `Lidarr` and `Readarr`: `Download` via `trackFiles`/`bookFiles`), preserve Windows separator style and drive/UNC/device-volume roots during path cleaning and parent extraction, and acknowledge unhandled event types with HTTP 200 without queuing scans.

#### Scenario: Sonarr and Radarr rename events preserve distinct semantics
- **WHEN** Sonarr receives a `Rename` event
- **THEN** it queues the parent of each `renamedEpisodeFiles[].previousPath` and the folder of each `renamedEpisodeFiles[].relativePath` under `series.path`
- **WHEN** Radarr receives a `Rename` event
- **THEN** it queues `movie.folderPath` plus the parent of each `renamedMovieFiles[].previousPath`

#### Scenario: Windows drive, UNC, and device volume paths preserved
- **WHEN** `CleanFolder` or `ParentFolder` processes a Windows path such as `C:\TV\Show\..`, `\\server\share\..\file.mkv`, or `\\?\UNC\server\share\dir\..`
- **THEN** it keeps the volume prefix and separator style without allowing `..` to escape the volume root

### Requirement: Joining Windows folders and relative file paths
Sonarr and Radarr webhooks SHALL keep the base folder's separator style and drive-relative status when finding the parent of a relative file, before applying rewrites.

#### Scenario: A child of a share uses forward slashes
- **WHEN** a download has base `\\nas/TV` and relative file `Season 1/episode.mkv` with no rewrite
- **THEN** the queued folder is `\\nas/TV/Season 1`

#### Scenario: A bare drive stays relative
- **WHEN** a download has base `C:` and relative file `episode.mkv` or `./episode.mkv` with no rewrite
- **THEN** the handler returns HTTP 400 and queues no scan
