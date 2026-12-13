# Contributing

Bug reports, new scanner integrations and hardening are the most useful
contributions. For a security problem, please follow
[SECURITY.md](SECURITY.md) instead.

## Development setup

You need Go 1.26+, Docker with Compose, and
[golangci-lint v2](https://golangci-lint.run/welcome/install/).

```bash
make test               # unit tests, no services needed
make test-integration   # starts Postgres and Redis in Docker, runs everything
make lint               # gofmt, go vet and golangci-lint
make lint-api           # lint api/openapi.yaml with Redocly
make up                 # the full stack on http://localhost:8080
```

Tests that need Postgres or Redis skip themselves unless
`SCANHUB_TEST_DATABASE_URL` and `SCANHUB_TEST_REDIS_URL` are set. Each
test gets its own schema and key prefix, so they can share one database.

## Changing the API

Update `api/openapi.yaml` in the same pull request. A test walks every
operation in the document and fails if the router does not serve it.

## Adding a migration

Add the next numbered file to `internal/db/migrations/`. Migrations run on
deploy while the previous version may still be serving, so keep them
additive: add columns as nullable or with a default, and drop things only
in a later release once no running code uses them.

## Adding a scanner

Implement `scanner.Runner` (`Validate` and `Run`), register it in
`scanner.NewRegistry`, and add the kind to the `kind` check constraint
with a migration. Validate every field strictly: inputs end up on a
command line.

## Pull requests

- One change per pull request, one logical step per commit.
- Commits follow [Conventional Commits](https://www.conventionalcommits.org):
  `feat(api): ...`, `fix(worker): ...`, `test(store): ...`. Explain the
  why in the body when it is not obvious from the subject.
- Add a line to the *Unreleased* section of [CHANGELOG.md](CHANGELOG.md)
  for anything a user or operator would notice.
