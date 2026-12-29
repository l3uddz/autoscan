# Spec Delta

## ADDED Requirements

### Requirement: Joining Windows folders and relative file paths
Sonarr and Radarr webhooks SHALL keep the base folder's separator style and drive-relative status when finding the parent of a relative file, before applying rewrites.

#### Scenario: A child of a share uses forward slashes
- **WHEN** a download has base `\\nas/TV` and relative file `Season 1/episode.mkv` with no rewrite
- **THEN** the queued folder is `\\nas/TV/Season 1`

#### Scenario: A bare drive stays relative
- **WHEN** a download has base `C:` and relative file `episode.mkv` or `./episode.mkv` with no rewrite
- **THEN** the handler returns HTTP 400 and queues no scan
