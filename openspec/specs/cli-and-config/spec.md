# cli-and-config Specification

## Purpose
Defines CLI flag resolution, configuration file discovery, YAML decoding and validation, HTTP server startup, and graceful shutdown behavior for the `autoscan` binary (`cmd/autoscan`).

## Requirements

### Requirement: Default File Path Resolution
The CLI SHALL resolve default paths for `--config` (`AUTOSCAN_CONFIG`), `--database` (`AUTOSCAN_DATABASE`), and `--log` (`AUTOSCAN_LOG`) only when at least one path is unset, avoiding creation of the user config directory when all three paths are explicitly configured.

#### Scenario: All paths explicitly provided
- **WHEN** `--config`, `--database`, and `--log` are all non-empty
- **THEN** the CLI uses those paths directly without probing or creating the user config directory

#### Scenario: Unset path falls back to binary directory or user config directory
- **WHEN** one or more paths are unset and `config.yml` exists next to the binary
- **THEN** unset paths resolve inside the binary directory
- **WHEN** `config.yml` does not exist next to the binary
- **THEN** unset paths resolve inside `<UserConfigDir>/autoscan` created with mode `0700`, falling back to the binary directory if unavailable

### Requirement: Waiting for Missing or Empty Configuration
The startup loader SHALL wait for a missing or empty `config.yml` file rather than exiting immediately, logging a warning once and polling every 5 seconds until the file exists and has non-zero size.

#### Scenario: Config file created after container startup
- **WHEN** `config.yml` is absent or 0 bytes at startup and later populated with valid YAML
- **THEN** startup polls until non-empty, logs that the config was found, and proceeds to decode and validate it

### Requirement: YAML Decoding, Compatibility, and Defaults
The config decoder SHALL enforce `KnownFields(true)`, support both Go duration strings and bare numeric nanosecond durations, resolve YAML merge keys (`<<`), and apply defaults (`minimum-age: 10m`, `scan-delay: 5s`, `scan-stats: 1h`, `host: [""]`, `port: 3030`) only for top-level keys absent from the effective mapping.

#### Scenario: Explicit null preserves zero value
- **WHEN** a top-level defaulted key is explicitly set to YAML `null` (directly or via `<<`)
- **THEN** that field keeps its Go zero value instead of receiving the default

#### Scenario: Unknown YAML field is rejected
- **WHEN** `config.yml` contains an unrecognized key
- **THEN** decoding fails and startup aborts before opening the SQLite database

### Requirement: Startup Configuration Validation
The startup sequence SHALL validate configuration, targets, and triggers before opening listeners or starting background workers, failing fast on invalid values and logging warnings for likely mistakes.

#### Scenario: Invalid configuration aborts before opening datastore
- **WHEN** `host` is empty, `port` is outside `0..65535`, a trigger name is duplicated/reserved/invalid, or a target URL/token/rewrite is invalid
- **THEN** startup returns an error and does not open or create the SQLite database file

#### Scenario: Misconfiguration warnings allow startup to continue
- **WHEN** `minimum-age`, `scan-delay`, or `scan-stats` is negative, only one of `username`/`password` is set on `authentication` or an Autoscan target, an unknown `verbosity` level is set, or an inotify trigger has no `paths`
- **THEN** startup logs a warning for each issue and continues

### Requirement: HTTP Listeners and Graceful Shutdown
The server SHALL open all configured TCP listeners before serving any request, apply `ReadHeaderTimeout` (10s) and `IdleTimeout` (2m), and on `SIGINT`/`SIGTERM` or fatal server error shut down all servers concurrently and wait up to 8 seconds for open requests and background workers to finish.

#### Scenario: Listener bind failure aborts cleanly
- **WHEN** binding any configured host/port fails
- **THEN** all previously opened listeners are closed and startup fails without serving requests

#### Scenario: Stop signal triggers bounded graceful shutdown
- **WHEN** `SIGINT` or `SIGTERM` arrives after startup
- **THEN** all HTTP servers stop accepting new connections simultaneously, background workers and inotify flush receive cancellation, and shutdown finishes within the 8-second timeout

### Requirement: Health Check Mode
With `--healthcheck`, the CLI SHALL send `GET /health` to each address that the server with the same configuration listens on, and exit with code 0 only if every address returns HTTP 200 within a total of 5 seconds. It SHALL use IPv4 loopback for an empty or wildcard host, and it SHALL NOT use a proxy or follow a redirect. It cannot find the port that the operating system selects for `port: 0`, so it exits with a non-zero code for that port.

#### Scenario: Server answers
- **WHEN** every listen address from `host` and `port` returns HTTP 200
- **THEN** the CLI exits with code 0

#### Scenario: Server does not answer correctly
- **WHEN** a listen address refuses the connection, does not answer in time, or returns another status
- **THEN** the CLI writes a short message to stderr and exits with a non-zero code

#### Scenario: Server waits for its configuration
- **WHEN** the config file is missing or empty
- **THEN** the CLI exits with code 0 without waiting for the file

#### Scenario: Configuration cannot work
- **WHEN** the config file cannot be read or decoded, or the server would reject its values
- **THEN** the CLI exits with a non-zero code and its message contains no value from the file

#### Scenario: No side effects
- **WHEN** the CLI runs with `--healthcheck`
- **THEN** it does not create the config directory, open the database or the log file, or start a server
