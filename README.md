# any2rss

A small HTTP service that turns websites without a usable feed into Atom feeds
for a self-hosted feed reader.

It reads what a site already publishes for machines, and does not scrape pages:

| Type | Reads | Use it when |
|---|---|---|
| `sitemap` | a Google News sitemap | the site has a news sitemap: look for one in its `robots.txt` |
| `wordpress` | the WordPress REST API | `https://<site>/wp-json/wp/v2/posts` shows JSON |

Feeds are built on request and kept in memory for a while. There is no database
and no state on disk. If a site fails, the feed answers with status 502 and the
reason, so the reader shows the problem instead of a feed that is silently empty
or old.

## Quick start

Create a `feeds.yaml`, for example from [feeds.example.yaml](feeds.example.yaml):

```yaml
feeds:
  example-blog:
    type: wordpress
    title: Example Blog
    site: https://blog.example.com/
```

Start the service and get the feed:

```bash
docker run --rm --read-only --publish 127.0.0.1:8080:8080 \
  --volume ./feeds.yaml:/config/feeds.yaml:ro \
  ghcr.io/mtzanidakis/any2rss:latest

curl http://localhost:8080/feeds/example-blog
```

The container runs as user 10001, which must be able to read the file.

For Docker Compose, see [compose.example.yaml](compose.example.yaml). It joins
the network of the feed reader and publishes no port.

## Endpoints

| Path | Answer |
|---|---|
| `/feeds/{name}` | the feed; 404 for an unknown name, 502 if the site fails |
| `/healthz` | 200, without contacting any site |

Feeds have an `ETag`, so a reader that sends it back gets a 304 when nothing
changed.

## Configuration

### Server

| Variable | Default | |
|---|---|---|
| `ANY2RSS_CONFIG` | `/config/feeds.yaml` | path of the feeds file |
| `ANY2RSS_LISTEN` | `:8080` | bind address |
| `ANY2RSS_CACHE_TTL` | `10m` | how long a feed is kept, unless it has its own `cache_ttl` |
| `ANY2RSS_FETCH_TIMEOUT` | `30s` | limit for one request to a site |
| `ANY2RSS_LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error` |

In the container, change only the port of `ANY2RSS_LISTEN`: the health check
connects to `127.0.0.1`.

`HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` work as usual.

### Feeds

The key of each feed is its name in the URL: lower case letters, digits and
dashes.

| Option | Type | | |
|---|---|---|---|
| `type` | all | required | `sitemap` or `wordpress` |
| `title` | all | required | title of the feed |
| `site` | all | required | URL of the site. For `wordpress`, the API is looked up below it |
| `limit` | all | `50` | number of entries, 1 to 100 |
| `cache_ttl` | all | | for example `15m` or `1h` |
| `url` | `sitemap` | required | URL of the sitemap |
| `include` | `sitemap` | | keep only the items whose URL matches this [regular expression](https://pkg.go.dev/regexp/syntax) |
| `exclude` | `sitemap` | | drop the items whose URL matches this one |
| `categories` | `wordpress` | | list of category slugs to keep, with their child categories |
| `exclude_categories` | `wordpress` | | list of category slugs to drop, with their child categories |

The slug of a category is the last part of the address of its page.

The file is read once, at start. If something is wrong with it, the service logs
every problem and exits. Restart it after a change.

## Use with a feed reader

Put both containers on the same Docker network and subscribe to
`http://any2rss:8080/feeds/<name>`. Some readers refuse addresses in a private
network until an option allows them.

- A `sitemap` feed has only titles, links and dates. Let the reader fetch the
  text of the articles, if it can.
- A `wordpress` feed has the content as the site publishes it, with the featured
  image at the top.
- A site is not asked again within the `cache_ttl` of a feed, however often the
  reader asks. A failure is not kept: the next request tries the site again.

## Limits

- No HTML scraping, headless browser, captcha solving or browser impersonation.
  A site that asks for a Cloudflare challenge does not work, and the feed says so.
- Sitemaps need the Google News extension, because others have no titles. A
  sitemap index is not followed: use the URL of the news sitemap itself.
- An answer of a site can be at most 10 MiB.
- There is no authentication. Do not expose the service to the internet.

## Be a good neighbour

Read the terms of the sites that you use this with, and respect them. The
generated feeds are for your own reading: the content belongs to the sites, so
keep the feeds private and do not republish them. Do not lower `cache_ttl`
without a reason. The service tells the sites what it is, with the User-Agent
`any2rss/<version> (+https://github.com/mtzanidakis/any2rss)`.

## Development

[mise](https://mise.jdx.dev/) installs the tools and runs the tasks:

```bash
mise trust && mise install
mise run ci         # everything that CI checks in the code
mise run container  # build the image and check that it gets healthy
mise run build && ANY2RSS_CONFIG=feeds.yaml ./any2rss
```

[docs/PLAN.md](docs/PLAN.md) is the specification and [AGENTS.md](AGENTS.md) the
guide for contributors, human or not.

## License

MIT, see [LICENSE](LICENSE).
