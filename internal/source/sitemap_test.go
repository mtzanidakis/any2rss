package source

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mtzanidakis/any2rss/internal/config"
	"github.com/mtzanidakis/any2rss/internal/feed"
	"github.com/mtzanidakis/any2rss/internal/fetch"
)

const sitemapHead = `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"
  xmlns:n="http://www.google.com/schemas/sitemap-news/0.9"
  xmlns:image="http://www.google.com/schemas/sitemap-image/1.1">`

func newsURL(loc, date, title string) string {
	return "<url><loc>" + loc + "</loc><n:news><n:publication><n:name>Example</n:name></n:publication>" +
		"<n:publication_date>" + date + "</n:publication_date><n:title>" + title + "</n:title></n:news></url>"
}

func sitemapXML(urls ...string) string {
	return sitemapHead + strings.Join(urls, "\n") + "</urlset>"
}

func testClient() *fetch.Client {
	return fetch.New("test", time.Minute)
}

func testLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

func mustParse(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func sitemapEntries(t *testing.T, body string, change func(*config.Feed)) (entries []feed.Entry, log string, err error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()
	cfg := &config.Feed{Name: "x", Type: config.TypeSitemap, Limit: 50, URL: mustParse(t, srv.URL)}
	if change != nil {
		change(cfg)
	}
	logger, buf := testLogger()
	entries, err = newSitemap(cfg, testClient(), logger).Entries(t.Context())
	return entries, buf.String(), err
}

func links(entries []feed.Entry) []string {
	var out []string
	for i := range entries {
		out = append(out, strings.TrimPrefix(entries[i].Link, "https://news.example.com/"))
	}
	return out
}

func TestSitemapEntry(t *testing.T) {
	t.Parallel()
	body := "\uFEFF" + sitemapXML(`<url>
		<image:image><image:loc>https://news.example.com/cat.jpg</image:loc><image:title>A cat</image:title></image:image>
		<loc> https://news.example.com/article/1?a=1&amp;b=2 </loc>
		<image:loc>https://news.example.com/dog.jpg</image:loc>
		<lastmod>2030-01-01</lastmod>
		<n:news>
			<n:publication_date> 2026-05-04T03:02:01+03:00 </n:publication_date>
			<n:title><![CDATA[ Cats & <dogs> ]]></n:title>
			<image:title>A dog</image:title>
			<image:publication_date>2031-01-01</image:publication_date>
		</n:news>
		<image:news><n:title>Other</n:title></image:news>
	</url>
	<image:url><loc>https://news.example.com/image</loc></image:url>`)
	entries, log, err := sitemapEntries(t, body, nil)
	if err != nil {
		t.Fatal(err)
	}
	date := time.Date(2026, 5, 4, 0, 2, 1, 0, time.UTC)
	want := feed.Entry{
		ID:        "https://news.example.com/article/1?a=1&b=2",
		Title:     feed.Text{Value: "Cats & <dogs>"},
		Link:      "https://news.example.com/article/1?a=1&b=2",
		Published: date,
		Updated:   date,
	}
	if len(entries) != 1 || entries[0] != want {
		t.Errorf("got %+v, want %+v", entries, want)
	}
	if log != "" {
		t.Errorf("unexpected log: %s", log)
	}
}

func TestSitemapOrderFiltersAndLimit(t *testing.T) {
	t.Parallel()
	const base = "https://news.example.com/"
	body := sitemapXML(
		newsURL(base+"article/old", "2026-01-01", "old"),
		newsURL(base+"article/tie-b", "2026-01-03T12:00Z", "tie b"),
		newsURL(base+"article/tie-a", "2026-01-03T14:00:00+02:00", "tie a"),
		newsURL(base+"video/new", "2026-01-05", "new"),
		newsURL(base+"article/sponsored/x", "2026-01-04", "sponsored"),
	)
	tests := []struct {
		name   string
		change func(*config.Feed)
		want   []string
	}{
		{"all", nil, []string{"video/new", "article/sponsored/x", "article/tie-a", "article/tie-b", "article/old"}},
		{
			"include",
			func(f *config.Feed) { f.Include = regexp.MustCompile("/article/") },
			[]string{"article/sponsored/x", "article/tie-a", "article/tie-b", "article/old"},
		},
		{
			"exclude",
			func(f *config.Feed) { f.Exclude = regexp.MustCompile("sponsored|/tie-.$") },
			[]string{"video/new", "article/old"},
		},
		{
			"include and exclude, then limit",
			func(f *config.Feed) {
				f.Include, f.Exclude, f.Limit = regexp.MustCompile("/article/"), regexp.MustCompile("/article/sponsored"), 2
			},
			[]string{"article/tie-a", "article/tie-b"},
		},
		{"nothing matches", func(f *config.Feed) { f.Include = regexp.MustCompile("/none/") }, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			entries, _, err := sitemapEntries(t, body, tt.change)
			if err != nil {
				t.Fatal(err)
			}
			if got := links(entries); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSitemapKeepsTheNewestOfAURL(t *testing.T) {
	t.Parallel()
	const base = "https://news.example.com/"
	body := sitemapXML(
		newsURL(base+"a", "2026-01-02", "first"),
		newsURL(base+"b", "2026-01-01", "b"),
		newsURL(base+"a", "2026-01-03", "updated"),
		newsURL(base+"a", "2026-01-03", "same date"),
	)
	entries, _, err := sitemapEntries(t, body, func(f *config.Feed) { f.Limit = 2 })
	if err != nil {
		t.Fatal(err)
	}
	if got := links(entries); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("got %q", got)
	}
	if got := entries[0].Title.Value; got != "same date" {
		t.Errorf("title = %q", got)
	}
}

func TestSitemapSkipsUnusableItems(t *testing.T) {
	t.Parallel()
	const base = "https://news.example.com/"
	unusable := []string{
		"<url><loc>" + base + "plain</loc><lastmod>2026-01-01</lastmod></url>",
		newsURL(" ", "2026-01-01", "no link"),
		newsURL("/relative", "2026-01-01", "relative link"),
		newsURL("https:///no-host", "2026-01-01", "no host"),
		newsURL("ftp://news.example.com/x", "2026-01-01", "not a web link"),
		newsURL(base+"no-title", "2026-01-01", " "),
		newsURL(base+"no-date", "", "no date"),
		newsURL(base+"bad-date", "yesterday", "bad date"),
	}

	entries, log, err := sitemapEntries(t, sitemapXML(append(unusable, newsURL(base+"good", "2026-01-01", "good"))...), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := links(entries); !slices.Equal(got, []string{"good"}) {
		t.Errorf("got %q", got)
	}
	if !strings.Contains(log, "skipped=8 items=9") {
		t.Errorf("log = %q", log)
	}

	entries, _, err = sitemapEntries(t, sitemapXML(unusable...), nil)
	if err == nil || !strings.Contains(err.Error(), "none of the 8 items") || entries != nil {
		t.Errorf("got %v, %v; want an error for only unusable items", entries, err)
	}

	// A filter that removes the usable items is not an error.
	onlyOne := func(f *config.Feed) { f.Exclude = regexp.MustCompile("good") }
	entries, _, err = sitemapEntries(t, sitemapXML(unusable[0], newsURL(base+"good", "2026-01-01", "good")), onlyOne)
	if err != nil || len(entries) != 0 {
		t.Errorf("got %v, %v; want no entries and no error", entries, err)
	}
}

func TestSitemapPlainHTTPLink(t *testing.T) {
	t.Parallel()
	entries, log, err := sitemapEntries(t, sitemapXML(newsURL("http://news.example.com/a", "2026-01-01", "a")), nil)
	if err != nil || len(entries) != 1 || log != "" {
		t.Errorf("got %v, %v, log %q; want one entry", entries, err, log)
	}
}

func TestSitemapErrorIsShort(t *testing.T) {
	t.Parallel()
	name := strings.Repeat("a", 10_000)
	for _, body := range []string{sitemapHead + "<" + name + "></url>", "<" + name + " b>", "<" + name + "/>"} {
		if _, _, err := sitemapEntries(t, body, nil); err == nil || len(err.Error()) > 300 {
			t.Errorf("err = %.400v, want a short error", err)
		}
	}
}

func TestSitemapWithoutItems(t *testing.T) {
	t.Parallel()
	entries, _, err := sitemapEntries(t, sitemapXML(), nil)
	if err != nil || len(entries) != 0 {
		t.Errorf("got %v, %v; want no entries and no error", entries, err)
	}
}

func TestSitemapErrors(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, body, want string }{
		{"empty", "", "it has no XML element"},
		{"JSON", `{"a": 1}`, "it has no XML element"},
		{"sitemap index", `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"/>`, "found a sitemap index"},
		{"HTML page", "<!DOCTYPE html>\n<html lang=\"en\"><head><meta charset=utf-8></head></html>", "found an HTML page"},
		{"HTML5 page", "<!doctype html><HTML lang=en><body>", "found an HTML page"},
		{"HTML after a bad comment", "<!-- a -- b --><html><body>", "found an HTML page"},
		{"RSS", `<rss version="2.0"></rss>`, `found the root element "rss"`},
		{"other namespace", `<urlset xmlns="https://example.com/ns"></urlset>`, `in the namespace "https://example.com/ns"`},
		{"broken before the root", "<?xml version='1.0'?><<", "the response is not a sitemap: XML syntax error"},
		{"truncated", sitemapHead + newsURL("https://news.example.com/", "2026-01-01", "x"), "the sitemap is not valid: XML syntax error"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			entries, _, err := sitemapEntries(t, tt.body, nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) || entries != nil {
				t.Errorf("got %v, %v; want an error with %q", entries, err, tt.want)
			}
		})
	}
}

func TestSitemapFetchError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	logger, _ := testLogger()
	cfg := &config.Feed{Limit: 50, URL: mustParse(t, srv.URL)}
	if _, err := newSitemap(cfg, testClient(), logger).Entries(t.Context()); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("err = %v, want the status", err)
	}
}

func TestParseW3CDate(t *testing.T) {
	t.Parallel()
	tests := []struct{ in, want string }{
		{"2026-05-04", "2026-05-04T00:00:00Z"},
		{"2026-05-04T10:20Z", "2026-05-04T10:20:00Z"},
		{"2026-05-04T10:20+03:00", "2026-05-04T07:20:00Z"},
		{"2026-05-04T10:20:30Z", "2026-05-04T10:20:30Z"},
		{"2026-05-04T23:20:30-05:00", "2026-05-05T04:20:30Z"},
		{"2026-05-04T10:20:30.45+01:00", "2026-05-04T09:20:30.45Z"},
		{"2026-13-04", ""},
		{"04/05/2026", ""},
		{"", ""},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()
			got, err := parseW3CDate(tt.in)
			if tt.want == "" {
				if err == nil {
					t.Errorf("got %s, want an error", got)
				}
				return
			}
			if err != nil || got.Format(time.RFC3339Nano) != tt.want {
				t.Errorf("got %s, %v, want %s", got.Format(time.RFC3339Nano), err, tt.want)
			}
		})
	}
}
