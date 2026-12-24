package config

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const validFeeds = `
feeds:
  example-news-24:
    type: sitemap
    title: Example News
    site: https://news.example.com/
    url: https://news.example.com/news-sitemap.xml
    include: "/article/"
    exclude: "/article/sponsored"
    limit: 100
    cache_ttl: 15m
  example-blog:
    type: wordpress
    title: Example Blog
    site: http://blog.example.com/en
    categories: [politics, economy]
    exclude_categories: [viral]
`

func TestLoadFeeds(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "feeds.yaml")
	if err := os.WriteFile(path, []byte(validFeeds), 0o600); err != nil {
		t.Fatal(err)
	}
	feeds, err := LoadFeeds(path, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(feeds) != 2 {
		t.Fatalf("got %d feeds, want 2", len(feeds))
	}

	blog, news := feeds[0], feeds[1]
	if blog.Name != "example-blog" || blog.Type != TypeWordPress || blog.Title != "Example Blog" ||
		blog.Site.String() != "http://blog.example.com/en" {
		t.Errorf("blog = %+v", blog)
	}
	if blog.Limit != 50 || blog.CacheTTL != time.Hour {
		t.Errorf("blog defaults: limit %d, ttl %s", blog.Limit, blog.CacheTTL)
	}
	if !slices.Equal(blog.Categories, []string{"politics", "economy"}) ||
		!slices.Equal(blog.ExcludeCategories, []string{"viral"}) {
		t.Errorf("blog categories: %q, not %q", blog.Categories, blog.ExcludeCategories)
	}

	if news.Name != "example-news-24" || news.Type != TypeSitemap || news.Title != "Example News" ||
		news.Site.String() != "https://news.example.com/" ||
		news.URL.String() != "https://news.example.com/news-sitemap.xml" {
		t.Errorf("news = %+v", news)
	}
	if news.Limit != 100 || news.CacheTTL != 15*time.Minute {
		t.Errorf("news: limit %d, ttl %s", news.Limit, news.CacheTTL)
	}
	if news.Include.String() != "/article/" || news.Exclude.String() != "/article/sponsored" {
		t.Errorf("news filters: %v, not %v", news.Include, news.Exclude)
	}
}

func TestLoadFeedsMissingFile(t *testing.T) {
	t.Parallel()
	_, err := LoadFeeds(filepath.Join(t.TempDir(), "none.yaml"), time.Hour)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want a not-exist error", err)
	}
}

func TestParseFeedsOptionalFields(t *testing.T) {
	t.Parallel()
	feeds, err := ParseFeeds([]byte(`
feeds:
  a: {type: sitemap, title: 2026, site: "https://example.com", url: "https://example.com/s.xml"}
  b: &b {type: wordpress, title: B, site: "https://example.com", limit: 1}
  c: *b
  d: {type: wordpress, title: D, site: "https://example.com", categories: &s [a], exclude_categories: *s}
`), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if f := feeds[0]; f.Title != "2026" || f.Include != nil || f.Exclude != nil {
		t.Errorf("a = %+v", f)
	}
	if f := feeds[1]; f.Categories != nil || f.ExcludeCategories != nil || f.Limit != 1 {
		t.Errorf("b = %+v", f)
	}
	if f := feeds[2]; f.Name != "c" || f.Title != "B" {
		t.Errorf("c = %+v", f)
	}
	if f := feeds[3]; !slices.Equal(f.ExcludeCategories, []string{"a"}) {
		t.Errorf("d = %+v", f)
	}
}

func TestParseFeedsErrors(t *testing.T) {
	t.Parallel()
	const (
		sitemap   = "feeds:\n  x:\n    type: sitemap\n    title: X\n    site: https://example.com\n    url: https://example.com/s.xml\n"
		wordpress = "feeds:\n  x:\n    type: wordpress\n    title: X\n    site: https://example.com\n"
	)
	tests := []struct {
		name string
		yaml string
		want []string
	}{
		{"empty file", "", []string{"parse the feeds file"}},
		{"not YAML", "feeds: [", []string{"parse the feeds file"}},
		{"not a mapping", "- a", []string{"line 1: must be a mapping"}},
		{"only a comment", "# a", []string{"parse the feeds file"}},
		{"null top level key", "null: 1\n" + sitemap, []string{"null: unknown key"}},
		{"no feeds key", "{}", []string{"feeds: no feed is configured"}},
		{"empty feeds", "feeds:", []string{"feeds: no feed is configured"}},
		{"feeds is a list", "feeds: [a]", []string{"feeds: line 1: must be a mapping"}},
		{"unknown top level key", "feed: {}\n" + sitemap, []string{"feed: unknown key"}},
		{"same feed twice", sitemap + "  x: {}\n", []string{"feeds: x: is set twice, again in line 7"}},
		{"feed is a string", "feeds: {x: y}", []string{`feed "x": line 1: must be a mapping`}},
		{
			"empty feed", "feeds: {x: }",
			[]string{`feed "x": type: is required`, `feed "x": title: is required`, `feed "x": site: is required`},
		},
		{"upper case name", strings.Replace(sitemap, "  x:", "  Bad:", 1), []string{`feed "Bad": name: must match`}},
		{"underscore in name", strings.Replace(sitemap, "  x:", "  a_b:", 1), []string{`feed "a_b": name: must match`}},
		{"slash in name", strings.Replace(sitemap, "  x:", "  a/b:", 1), []string{`feed "a/b": name: must match`}},
		{"dot in name", strings.Replace(sitemap, "  x:", "  a.b:", 1), []string{`feed "a.b": name: must match`}},
		{"empty name", strings.Replace(sitemap, "  x:", "  '':", 1), []string{`feed "": name: must match`}},
		{"name with a newline", strings.Replace(sitemap, "  x:", `  "x\n":`, 1), []string{`feed "x\n": name: must match`}},
		{"unknown key", sitemap + "    colour: red\n", []string{`feed "x": colour: unknown key`}},
		{"same key twice", sitemap + "    limit: 1\n    limit: 2\n    colour: red\n", []string{`feed "x": limit: is set twice, again in line 8`, `feed "x": colour: unknown key`}},
		{"null key", sitemap + "    ~: 3\n", []string{`feed "x": ~: unknown key`}},
		{"feed named null", strings.Replace(sitemap, "  x:", "  null:", 1) + "    limit: 0\n", []string{`feed "null": limit: must be`}},
		{"merge key", sitemap + "    <<: {limit: 3}\n", []string{`feed "x": <<: unknown key`}},
		{"unknown type", strings.Replace(sitemap, "sitemap", "rss", 1), []string{`feed "x": type: unknown type "rss"`}},
		{"sitemap without url", "feeds: {x: {type: sitemap, title: X, site: 'https://example.com'}}", []string{`feed "x": url: is required`}},
		{"sitemap with categories", sitemap + "    categories: [a]\n", []string{`feed "x": categories: not an option of type sitemap`}},
		{"sitemap with exclude_categories", sitemap + "    exclude_categories: [a]\n", []string{`feed "x": exclude_categories: not an option of type sitemap`}},
		{"wordpress with url", wordpress + "    url: https://example.com\n", []string{`feed "x": url: not an option of type wordpress`}},
		{"wordpress with include", wordpress + "    include: a\n", []string{`feed "x": include: not an option of type wordpress`}},
		{"wordpress with exclude", wordpress + "    exclude: a\n", []string{`feed "x": exclude: not an option of type wordpress`}},
		{"empty title", strings.Replace(sitemap, "title: X", "title: ' '", 1), []string{`feed "x": title: must not be empty`}},
		{"title is a list", strings.Replace(sitemap, "title: X", "title: [X]", 1), []string{`feed "x": title: `}},
		{"relative site", strings.Replace(wordpress, "https://example.com", "/blog", 1), []string{`feed "x": site: must be an absolute`}},
		{"site without scheme", strings.Replace(wordpress, "https://example.com", "example.com", 1), []string{`feed "x": site: must be an absolute`}},
		{"site without host", strings.Replace(wordpress, "https://example.com", "https:///a", 1), []string{`feed "x": site: must be an absolute`}},
		{"site with only a port", strings.Replace(wordpress, "https://example.com", "https://:443", 1), []string{`feed "x": site: must be an absolute`}},
		{"ftp url", strings.Replace(sitemap, "url: https", "url: ftp", 1), []string{`feed "x": url: must be an absolute`}},
		{"bad url", strings.Replace(sitemap, "url: https://example", "url: https://%zz", 1), []string{`feed "x": url: `}},
		{"empty url", strings.Replace(sitemap, "url: https://example.com/s.xml", "url:", 1), []string{`feed "x": url: must not be empty`}},
		{"bad include", sitemap + "    include: '['\n", []string{`feed "x": include: error parsing regexp`}},
		{"bad exclude", sitemap + "    exclude: '('\n", []string{`feed "x": exclude: error parsing regexp`}},
		{"empty include", sitemap + "    include:\n", []string{`feed "x": include: must not be empty`}},
		{"limit zero", sitemap + "    limit: 0\n", []string{`feed "x": limit: must be from 1 to 100, got 0`}},
		{"limit too high", sitemap + "    limit: 101\n", []string{`feed "x": limit: must be from 1 to 100, got 101`}},
		{"limit empty", sitemap + "    limit:\n", []string{`feed "x": limit: must be from 1 to 100`}},
		{"limit not a number", sitemap + "    limit: many\n", []string{`feed "x": limit: `}},
		{"bad ttl", sitemap + "    cache_ttl: soon\n", []string{`feed "x": cache_ttl: `}},
		{"ttl without a unit", sitemap + "    cache_ttl: 15\n", []string{`feed "x": cache_ttl: `}},
		{"zero ttl", sitemap + "    cache_ttl: 0s\n", []string{`feed "x": cache_ttl: must be positive`}},
		{"empty ttl", sitemap + "    cache_ttl:\n", []string{`feed "x": cache_ttl: must not be empty`}},
		{"categories is a string", wordpress + "    categories: a\n", []string{`feed "x": categories: must be a list`}},
		{"no categories", wordpress + "    categories:\n", []string{`feed "x": categories: must not be empty`}},
		{"empty list of categories", wordpress + "    categories: []\n", []string{`feed "x": categories: must not be empty`}},
		{"null slug", wordpress + "    categories: [a, ~]\n", []string{`feed "x": categories: must not be empty`}},
		{"empty slug", wordpress + "    categories: ['']\n", []string{`feed "x": categories: must not be empty`}},
		{"slug is a list", wordpress + "    categories: [[a]]\n", []string{`feed "x": categories: `}},
		{"two slugs in one", wordpress + "    exclude_categories: ['a,b']\n", []string{`feed "x": exclude_categories: "a,b" is not a slug`}},
		{"slug with a space", wordpress + "    categories: ['a b']\n", []string{`feed "x": categories: "a b" is not a slug`}},
		{
			"every problem of every feed",
			"extra: 1\nfeeds:\n  a: {type: rss, title: A, site: nope, limit: 0}\n  b: {type: sitemap, colour: red}\n",
			[]string{
				"extra: unknown key",
				`feed "a": type: unknown type "rss"`, `feed "a": site: must be an absolute`, `feed "a": limit: must be`,
				`feed "b": colour: unknown key`, `feed "b": title: is required`, `feed "b": site: is required`,
				`feed "b": url: is required`,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := ParseFeeds([]byte(tt.yaml), time.Hour)
			if err == nil {
				t.Fatal("got no error")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

func TestParseFeedsKeepsPasswordsOutOfErrors(t *testing.T) {
	t.Parallel()
	for _, site := range []string{"https://user:sec ret@example.com", "ftp://user:secret@example.com"} {
		_, err := ParseFeeds([]byte("feeds: {x: {type: wordpress, title: X, site: '"+site+"'}}"), time.Hour)
		if err == nil || !strings.Contains(err.Error(), `feed "x": site: `) || strings.Contains(err.Error(), "sec") {
			t.Errorf("site %q: err = %v", site, err)
		}
	}
}
