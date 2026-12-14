# Changelog

All notable changes to this project are documented here. The format is
based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- HTTP API: registration, login with JWT bearer tokens, submitting, listing
  (cursor pagination), fetching and canceling scans.
- `toolsentry` and `injecteval` scan kinds, run as sandboxed subprocesses
  with timeouts, output caps and an allowlisted environment.
- Redis-backed job queue with per-worker processing lists, heartbeats and
  recovery of jobs from crashed workers.
- Worker with bounded retries for transient failures and graceful shutdown.
- Exponential backoff with jitter between retry attempts, configured with
  `SCANHUB_RETRY_BASE_DELAY` and `SCANHUB_RETRY_MAX_DELAY` (#1).
- Embedded SQL migrations behind a Postgres advisory lock (`scanhub migrate`).
- OpenAPI 3.1 document served at `/openapi.yaml`, tested against the router.
- Liveness and readiness probes, request IDs and structured JSON logs.
- Multi-stage Dockerfile (distroless API image, worker image with scanners)
  and a Docker Compose stack.
- CI: golangci-lint, Redocly lint, tests against Postgres and Redis, image builds.

[Unreleased]: https://github.com/roei10101/scanhub/commits/main
