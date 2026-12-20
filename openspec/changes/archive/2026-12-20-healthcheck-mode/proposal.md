# Proposal

Tracking issue: https://github.com/l3uddz/autoscan/issues/123

## Why

The Docker image is built `FROM scratch`, so it has no shell, `curl`, or `wget`. Nothing inside the container can call `GET /health`, and a Docker health check cannot work with the official image.

## What Changes

- Add the flag `--healthcheck`. It makes `autoscan` a short-lived client that checks the server with the same configuration and reports the result in its exit code.
- Document the flag in the Docker section of `README.md`.

### Out of Scope
- A `HEALTHCHECK` in `docker/Dockerfile`. It would change the behavior of existing installs, for example under Docker Swarm or a tool that restarts unhealthy containers.
- The state of the targets. `GET /status` reports it, and a restart of autoscan does not repair a target.

## Capabilities

### Modified Capabilities
- `cli-and-config`: Add the health check mode.

## Impact

- **Code**: `cmd/autoscan`. The behavior of the server does not change.
- **Docs**: `README.md`.
