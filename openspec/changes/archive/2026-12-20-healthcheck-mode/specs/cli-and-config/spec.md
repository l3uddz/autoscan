## ADDED Requirements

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
