# Plan

any2rss is a small HTTP service in Go. It turns websites without a usable feed
into Atom feeds for a self-hosted feed reader. It runs in a container, on the
same private network as the reader, with no public exposure.

This document is the specification. When the code and this document disagree,
one of them has a bug.

The repository is public. The sites and servers that somebody uses it with are
private: no real site names, server names or domains in code, docs, tests,
commits or pull requests. Use `example.com` and invented content.

## Specification

### Behaviour

- `GET /feeds/{name}` returns the configured feed as Atom 1.0, with
  `Content-Type: application/atom+xml; charset=utf-8`. Unknown name: 404.
- `GET /healthz` returns 200 without contacting any site.
- Feeds are built on request and kept in memory for a TTL. Concurrent requests
  for one feed that is not cached cause one upstream fetch, and a client that
  disconnects must not fail that fetch for the others.
- Conditional requests: a strong `ETag` from the body, and 304 for a matching
  `If-None-Match`. The same items must always give the same bytes, so nothing in
  the document may depend on the time of the request. Feed `updated` is that of
  the newest entry, and a fixed constant for an empty feed.
- **Errors are visible.** If the upstream fails, answer 502 with a short plain
  text reason and log the detail. Never serve an error as a feed entry, never
  answer with an empty feed instead of an error, never hide a failure behind old
  content. Failures are not cached.
- A response with the header `cf-mitigated: challenge` gets its own clear error
  message.
- A valid source with no matching items is an empty feed with status 200 and a
  warning in the log.

### Configuration

Server settings come from the environment, the feeds from one YAML file.

| Env | Default | Notes |
|---|---|---|
| `ANY2RSS_CONFIG` | `/config/feeds.yaml` | path of the feeds file |
| `ANY2RSS_LISTEN` | `:8080` | bind address |
| `ANY2RSS_CACHE_TTL` | `10m` | default for all feeds |
| `ANY2RSS_FETCH_TIMEOUT` | `30s` | per upstream request |
| `ANY2RSS_LOG_LEVEL` | `info` | debug, info, warn, error |

```yaml
feeds:
  example-news:
    type: sitemap
    title: Example News
    site: https://news.example.com/
    url: https://news.example.com/news-sitemap.xml
    include: "/article/"          # optional regexp on the item URL
    exclude: "/article/sponsored" # optional
    limit: 50                     # optional, default 50
    cache_ttl: 15m                # optional

  example-blog:
    type: wordpress
    title: Example Blog
    site: https://blog.example.com/
    categories: [politics, economy]  # optional, slugs
    exclude_categories: [viral]      # optional, slugs
```

Validate everything at start and exit with a non-zero status and a message that
names the feed and the field: unknown keys, unknown type, an option that does
not belong to the type, a bad name (allowed: `[a-z0-9-]+`), a URL that is not
absolute http(s), a bad regexp, a limit outside 1 to 100. Report all problems,
not only the first. No hot reload.

### Source `sitemap`

- Google News sitemaps, parsed with `encoding/xml` by namespace. Other
  sitemaps have no titles and are out of scope: a sitemap index, an HTML page or
  any other root element is an error that says what was found.
- Accept the W3C date forms: date only, with or without seconds, with offset
  or `Z`.
- Skip items without a link, title or date, and log how many. If the sitemap has
  items and all of them are unusable, that is an error.
- Newest first, then apply `limit`. Entry id is the URL.

### Source `wordpress`

- `GET {site}/wp-json/wp/v2/posts` with `_fields` limited to what is used, and
  `per_page` from `limit`. `site` may contain a path.
- Category slugs are resolved with `/categories?slug=...` and the ids are cached.
  A slug that does not exist is an error that names it: WordPress would silently
  return nothing. Include child categories, for example with
  `categories[terms]=8&categories[include_children]=true`.
- `date_gmt` and `modified_gmt` have no zone and are UTC.
- Entry id is `guid.rendered`: it survives a change of the slug. Fall back to
  the link if it is empty.
- Content and excerpt are HTML: write them as `type="html"`. The excerpt is the
  `summary`.
- The title is HTML too, but write it as plain text: drop the tags and decode the
  entities. Some feed readers show the markup of a title as it is.
- Featured images come from one batched
  `/media?include=<ids>&_fields=id,source_url,alt_text,mime_type` request and go
  at the top of the content, unless the content already has that image. If this
  request fails, log it and serve the feed without images. `_embed` returns the
  same images but is many times larger.

### Fetching

- One shared `http.Client` with timeouts, a response limit of 10 MiB after
  decompression (exceeding it is an error, not a truncated body), and the honest
  User-Agent `any2rss/<version> (+https://github.com/mtzanidakis/any2rss)`.
- Standard `HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` work.
- URLs come only from the config file, never from a request.

### Out of scope

A headless browser, captcha solving, browser impersonation, CSS selector
scraping, full-text extraction, a database, a web UI, authentication, metrics.
Adding a third source type later must be easy, but do not build a plugin system.

## Tooling

- **mise** pins Go `1.27.5`, golangci-lint `2.16.0`, and Node 24 for commitlint
  only. Tasks: `build`, `test` (`go test -race -covermode=atomic ./...`),
  `test:cover`, `lint`, `vet`, `fmt`, `tidy`, `vuln` (govulncheck), `commitlint`,
  and `ci`, which runs every check that CI runs for the code. CI calls the mise
  tasks, so local and CI checks cannot drift apart.
- **golangci-lint**: `.golangci.yml`, which includes `gosec`, `bodyclose` and
  `errorlint`. The goimports `local-prefixes` is this module's path. Tests are
  linted too. Every `//nolint` names the linter and the reason.
- **Layout**: `cmd/any2rss/main.go` and `internal/...`. `CGO_ENABLED=0` for
  builds.
- **Dependencies**: prefer the standard library. Expected: a maintained YAML
  library, `caarlos0/env`, and `golang.org/x/sync/singleflight`. Justify anything
  else in the PR. Use current stable versions, checked when you add them, not
  from memory.
- **Code**: `log/slog` JSON, `context.Context` first, errors wrapped with `%w`,
  graceful shutdown on SIGTERM and SIGINT. Comments only where the reason is not
  obvious. No emojis.
- **Tests**: table-driven, `httptest` for upstreams, an injected clock for the
  TTL, no real network and no sleeps. At least 85% coverage in every package
  under `internal/`. Cover the failure paths of the spec, not only the happy
  ones.

### GitHub

- `ci.yml` on PRs and on pushes to `main`: lint and vet, test with the race
  detector and coverage, govulncheck, build, and a container build without push.
- `commits.yml` on PRs, including `edited`: commitlint for the PR title and every
  commit. Pass the title through an environment variable, never inline in the
  script. Skip Dependabot.
- `release.yml` on tags `v*`: run the checks, build and push
  `ghcr.io/mtzanidakis/any2rss` for `linux/amd64` and `linux/arm64` with the tags
  `vX.Y.Z` and `latest`, create a GitHub release with generated notes, and keep
  the last 5 images.
- Actions pinned to a commit SHA with the version in a comment. Least
  `permissions` per job.
- Dependabot weekly for `gomod`, `github-actions` and `docker`, grouped, with
  Conventional Commit prefixes.

### Container

Multi-stage: `golang:1.27.5-alpine` to the latest stable `alpine`, with
`ca-certificates` and `tzdata`, a non-root user, a `HEALTHCHECK` on `/healthz`,
OCI labels, and the version set with `-ldflags`. It must run with a read-only
root filesystem.

## Workflow, for every step

1. Branch from an up-to-date `main`: `feat/...`, `ci/...`, `docs/...`.
2. Implement the step with its tests.
3. Run `mise run ci`. It must pass.
4. **Two review rounds before the commit.** Each is a new agent with a fresh
   context. It gets the uncommitted diff (including new files), `docs/PLAN.md`
   and `AGENTS.md`. It does not get the author's reasoning or conclusions, or
   the findings of the other round. Ask for concrete defects with file, line and
   a failure scenario, and accept "no findings" as an answer.
   - Round 1: correctness against the plan, edge cases, concurrency.
   - Round 2: security, tests that would miss a real bug, maintainability,
     consistency, and leaks of private context.
5. After each round, check every finding, fix the real ones and run
   `mise run ci` again. Round 2 sees the code with the fixes of round 1. If the
   fixes of round 2 are substantial, run one more round. A rejected finding is
   recorded in the PR with the reason.
6. Commit, push and open a PR: what changed, decisions taken, and a summary of
   the review rounds. Do not name private context.
7. Wait for CI. If it fails, fix the cause and push. When it is green,
   squash-merge, delete the branch, update `main` and start the next step.

An agent that cannot start sub-agents says so in the PR and does both rounds
itself as separate passes over the diff. It does not present that as an
independent review.

Never force-push to `main`, and never bypass or weaken a failing check.

**Conventional Commits** for commits and PR titles, enforced by commitlint with
`.commitlintrc.yml`: types `feat fix refactor test chore docs ci build perf
style`, the scopes listed there, imperative subject in lower case, no trailing
period, header at most 72 characters, body lines at most 100. The PR title
becomes the commit on `main`.

## Steps, one PR each

1. **Scaffold.** This plan, `AGENTS.md` with a one-line `CLAUDE.md` that points
   to it, mise, linting, commitlint, `ci.yml`, `commits.yml`, Dependabot,
   `.editorconfig`, `.gitignore`, and a binary that serves `/healthz`, logs its
   version and shuts down cleanly. After the merge, set the repository to squash
   merge only, PR title as commit title, and delete branch on merge. Protect
   `main`: PR required with zero approvals, CI checks required, linear history,
   no force-push.
2. **Config and feed model.** Loading and validation, the internal feed and
   entry types, and the Atom writer.
3. **Fetcher and `sitemap` source.**
4. **`wordpress` source.**
5. **Server.** Feed endpoint, cache, single fetch, conditional requests, error
   mapping, and `main` wired together.
6. **Container, release and docs.** Dockerfile, `.dockerignore`, `release.yml`,
   the container build in CI, `feeds.example.yaml`, `compose.example.yaml`, and
   the full README: what it does, quick start, configuration, use with a feed
   reader, limits, development. The README asks users to respect the terms of the
   sites they read and to keep generated feeds private.
7. **Release `v0.1.0`.** First run the real container locally with one real site
   of each source type, from a config that is not committed: valid Atom, right
   titles, UTC dates, working links, images, category filters, 304 on the second
   request, and a 502 for a broken source. Send few requests and never commit the
   responses as fixtures. Fix what is found through a PR with the same workflow.
   Then tag `v0.1.0`, and check that the workflow passed and that the image runs.
