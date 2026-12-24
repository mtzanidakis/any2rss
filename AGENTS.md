# AGENTS.md

Guidance for AI agents working on this repository.

## Purpose

any2rss is a small HTTP service that turns websites without a usable feed into
Atom feeds for a self-hosted feed reader. [docs/PLAN.md](docs/PLAN.md) is the
specification: read it before you change behaviour, and change it in the same PR
when the behaviour is meant to change.

## Commands

[mise](https://mise.jdx.dev/) pins the tools and holds the tasks. Run
`mise trust` and `mise install` once per clone.

```
mise run ci          # every check that CI runs for the code; run before a commit
mise run build       # build ./any2rss
mise run test        # tests with the race detector
mise run test:cover  # the same, and require 85% coverage per internal package
mise run lint        # golangci-lint, and go.mod must be tidy
mise run vet
mise run vuln        # govulncheck
mise run fmt         # gofmt and goimports
mise run tidy
mise run container   # build the image and check that it gets healthy
mise run commitlint  # commits since origin/main, and $PR_TITLE if set
```

## Layout

- `cmd/any2rss`: wiring only.
- `internal/config`: the environment and the feeds file, with all the validation.
  A new option is one entry in the `fields` table in `feeds.go`.
- `internal/feed`: the feed that sources produce, and the Atom writer.
- `internal/fetch`: the shared HTTP client. Its errors have a short `Reason` for
  the user, and the full message for the log.
- `internal/source`: one file per source type. A new type is a new file, a case in
  `New`, and its name and options in `internal/config`.
- `internal/server`: routes, the cache of built feeds, and graceful shutdown.

## Conventions

- Standard library first. Justify a new dependency in the PR.
- `log/slog` JSON, `context.Context` as the first parameter, errors wrapped with
  `%w`.
- Comments only where the reason is not obvious. No emojis.
- Tests are table-driven, use `httptest` for upstreams and an injected clock. No
  real network and no sleeps. Cover the failure paths.
- Tests are linted too. Every `//nolint` names the linter and the reason.
- GitHub Actions are pinned to a commit SHA with the version in a comment, and
  every job lists its own `permissions`.
- The repository is public. Never write the name, domain or content of a real
  site or server that somebody uses this with. Use `example.com`.

## Workflow

One branch and one PR per change, squash-merged when CI is green. The full
workflow, with two independent review rounds before the commit, is in
[docs/PLAN.md](docs/PLAN.md#workflow-for-every-step).

Commits and PR titles are Conventional Commits, checked by commitlint. Types and
scopes are in `.commitlintrc.yml`. Header at most 72 characters, body lines at
most 100. The PR title becomes the commit on `main`.

## Gotchas

- commitlint does not skip merge commits. Rebase a branch on `main`, do not merge
  `main` into it.
- A job name in `ci.yml` or `commits.yml` is a required check on `main`. If you
  rename one, the branch protection must change too.
- Nothing in a feed may depend on the time of the request, or the `ETag` changes
  without a reason.
- The Go version is in `mise.toml`, `go.mod` and the `Dockerfile`. Dependabot
  updates only the last one. The `container` task fails if that one is older.
- One released image is three package versions on ghcr. A new platform or
  attestations change the number that the cleanup job in `release.yml` keeps.
- An error must reach the client as a 502. Do not turn one into an empty feed, an
  entry or old content.

## Release

Push a tag `vX.Y.Z` on `main`. `release.yml` runs the checks, pushes the image
and creates the GitHub release.
