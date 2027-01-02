# Changelog

All notable changes to this project are documented here. The format is
based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `injecteval` scans accept combined defenses, such as
  `"defense": "spotlight+toolguard"`.
- Migration `0008_scan_callback_due`.
- `POST /v1/scans/{id}/redeliver` sends the callback of a finished scan again,
  for a receiver that was down for more than a day or lost the event.
- `scanhub_callbacks_total` has the outcome `postponed`, for a delivery that
  failed and will be tried again later.

### Changed

- A callback whose receiver is down is tried again for a day, with waits that
  grow from a minute to four hours. It used to be given up after three
  attempts within seconds.
- The delivery ID of a callback is derived from the scan, so it stays the same
  when another worker sends the event again.

### Fixed

- A callback is no longer lost when its worker stops before it was delivered.
  Another worker sends it within about two minutes.

## [0.4.0] - 2026-12-29

### Added

- API keys for scripts and CI jobs: `POST`, `GET` and `DELETE` on
  `/v1/api-keys`. A key works as a bearer token on the scan endpoints only,
  can expire, and is stored hashed.
- Migration `0007_api_keys`.
- `scanhub reset-password <email>` for operators: gives an account whose
  password was forgotten a temporary one and ends its logins.
- `GET /v1/scans/{id}?wait=20` holds the response until the scan finishes,
  for up to 20 seconds, so scripts do not have to poll.
- `GET /v1/scans?view=summary` lists scans without their `input` and
  `result`, for overviews that do not need the documents.

### Changed

- The worker image ships toolsentry v0.8.0, so a submitted document that
  holds an `instructions` string next to its tools has that scanned too.
- The worker image ships injecteval v0.4.0. Its canary grader recognizes
  more ways to encode leaked data, so attack success rates can be higher
  than with v0.3.0 for the same model.

### Fixed

- `injecteval` scans accept the `toolguard` defense, which the API refused
  although the worker's injecteval has it.

## [0.3.0] - 2026-12-24

### Added

- `POST /v1/auth/delete-account` removes the caller's account with its
  refresh tokens and scans, after checking the password. Scans still
  running are stopped.
- `POST /v1/auth/password` changes the caller's password. It needs the
  current one, revokes every refresh token of the account and returns
  tokens for a new login.
- Migration `0006_refresh_tokens_user` indexes refresh tokens by user.
- `DELETE /v1/scans/{id}` removes a finished scan with its input and
  result, without waiting for the retention purge.
- `SCANHUB_CALLBACK_SECRET_PREVIOUS`: while set, callbacks carry a second
  `v1` signature made with the old secret, so the callback secret can be
  rotated without failed verifications.

### Changed

- The worker image pins its scanners to released versions (toolsentry
  v0.6.0, injecteval v0.3.0) instead of whatever was newest at build time.
  Override them with the `TOOLSENTRY_VERSION` and `INJECTEVAL_REF` build
  arguments.

## [0.2.0] - 2026-12-19

### Added

- `callback_url` on `POST /v1/scans`: once the scan succeeds or fails, the
  worker posts a `scan.finished` event signed with HMAC-SHA256
  (`Scanhub-Signature`), retrying timeouts, 408, 429 and 5xx. Turned on
  with `SCANHUB_CALLBACK_SECRET`.
- An SSRF guard for callbacks: URLs are validated by the API, and every
  connection is checked against loopback, private, link-local, carrier NAT
  and NAT64 ranges after DNS resolution. Redirects are not followed.
- `scanhub_callbacks_total` metric by outcome.
- Migration `0005_scan_callbacks`.

## [0.1.0] - 2026-12-18

First release.

### Added

- HTTP API: registration, login with JWT bearer tokens, submitting, listing
  (cursor pagination), fetching and canceling scans.
- `toolsentry` and `injecteval` scan kinds, run as sandboxed subprocesses
  with timeouts, output caps and an allowlisted environment.
- Redis-backed job queue with per-worker processing lists, heartbeats and
  recovery of jobs from crashed workers.
- Worker with bounded retries for transient failures and graceful shutdown.
- Exponential backoff with jitter between retry attempts, configured with
  `SCANHUB_RETRY_BASE_DELAY` and `SCANHUB_RETRY_MAX_DELAY` (#6).
- Rate limits shared through Redis: registration and login per client IP,
  scan submission per user, answered with `429` and `Retry-After`
  (`SCANHUB_RATE_AUTH`, `SCANHUB_RATE_SCANS`, `SCANHUB_CLIENT_IP_HEADER`) (#7).
- Prometheus metrics on a separate listener (`SCANHUB_METRICS_ADDR`):
  request durations by route, scan outcomes, attempt durations, retries,
  recovered jobs and queue depth (#8).
- Canceling a running scan: the worker running it is notified over Redis
  pub/sub and kills the scanner's process group (#10).
- `SCANHUB_RETENTION` to delete finished scans after a set time.
- Interactive API reference at `/docs`.
- `deploy/demo`: a hardened Compose stack, pull-based deploys with a
  systemd timer and a Cloudflare Worker in front of the public demo.
- Embedded SQL migrations behind a Postgres advisory lock (`scanhub migrate`).
- OpenAPI 3.1 document served at `/openapi.yaml`, tested against the router.
- Liveness and readiness probes, request IDs and structured JSON logs.
- Multi-stage Dockerfile (distroless API image, worker image with scanners)
  and a Docker Compose stack.
- CI: golangci-lint, Redocly lint, tests against Postgres and Redis, image builds.
- Rotating refresh tokens: login also returns one, `POST /v1/auth/refresh`
  trades it for new tokens and `POST /v1/auth/logout` revokes the login.
  Reusing a rotated token revokes every token from that login. Lifetime
  set with `SCANHUB_REFRESH_TTL` (default 30 days, `0` to turn off), and
  access tokens default to 15 minutes since refreshing is cheap (#9).
- `Idempotency-Key` header on `POST /v1/scans`: a retry with the same key
  returns the original scan (`200`, `Idempotent-Replayed: true`) instead
  of queueing another, and a key reused with a different request is a
  `422`. Migration `0004` adds the key to the scans table.
- `kind` and `status` filters on `GET /v1/scans`, each taking one or more
  values (`?status=failed,canceled`). They combine with cursor
  pagination; an unknown value is a `400`.

[Unreleased]: https://github.com/roei10101/scanhub/compare/v0.4.0...HEAD
[0.4.0]: https://github.com/roei10101/scanhub/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/roei10101/scanhub/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/roei10101/scanhub/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/roei10101/scanhub/releases/tag/v0.1.0
