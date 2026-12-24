package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func setConfig(t *testing.T, feeds string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "feeds.yaml")
	if err := os.WriteFile(path, []byte(feeds), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ANY2RSS_CONFIG", path)
	t.Setenv("ANY2RSS_LISTEN", "127.0.0.1:0")
}

func TestRun(t *testing.T) {
	var sitemapHits atomic.Int32
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/blog/wp-json/wp/v2/posts" {
			_, _ = io.WriteString(w, `[{"link":"https://example.com/a","date_gmt":"2026-05-04T10:00:00","title":{"rendered":"`+r.UserAgent()+`"}}]`) //nolint:gosec // Test server.
			return
		}
		if r.URL.Path == "/slow.xml" {
			<-r.Context().Done()
			return
		}
		sitemapHits.Add(1)
		_, _ = io.WriteString(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"/>`)
	}))
	defer site.Close()
	setConfig(t, `
feeds:
  news: {type: sitemap, title: News, site: "`+site.URL+`", url: "`+site.URL+`/sitemap.xml"}
  slow: {type: sitemap, title: Slow, site: "`+site.URL+`", url: "`+site.URL+`/slow.xml"}
  blog: {type: wordpress, title: Blog, site: "`+site.URL+`/blog"}
`)
	t.Setenv("ANY2RSS_FETCH_TIMEOUT", "200ms")
	t.Setenv("ANY2RSS_CACHE_TTL", "1h")

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	logs, logWriter := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := run(ctx, logWriter)
		_ = logWriter.Close()
		done <- err
	}()

	lines := bufio.NewScanner(logs)
	if !lines.Scan() {
		t.Fatalf("no log line: %v", <-done)
	}
	var started struct {
		Msg, Version, Listen string
		Feeds                int
	}
	if err := json.Unmarshal(lines.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	if started.Msg != "starting" || started.Version != "dev" || started.Feeds != 3 {
		t.Errorf("first log line = %s", lines.Text())
	}
	go func() { _, _ = io.Copy(io.Discard, logs) }()

	for _, tt := range []struct {
		path   string
		status int
		want   string
	}{
		{"/healthz", http.StatusOK, "ok"},
		{"/feeds/news", http.StatusOK, "<title>News</title>"},
		{"/feeds/news", http.StatusOK, "<title>News</title>"},
		{"/feeds/blog", http.StatusOK, "any2rss/dev (+https://github.com/mtzanidakis/any2rss)"},
		{"/feeds/slow", http.StatusBadGateway, "did not answer in time"},
	} {
		resp, err := http.Get("http://" + started.Listen + tt.path)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != tt.status || !strings.Contains(string(body), tt.want) {
			t.Errorf("%s: status %d, %v, body %s; want %d and %q", tt.path, resp.StatusCode, err, body, tt.status, tt.want)
		}
	}
	if n := sitemapHits.Load(); n != 1 {
		t.Errorf("%d requests to the site for two to the feed, want 1", n)
	}

	cancel()
	if err := <-done; err != nil {
		t.Errorf("run = %v after a clean shutdown", err)
	}
}

func TestRunLogLevel(t *testing.T) {
	setConfig(t, `feeds: {x: {type: wordpress, title: X, site: "https://example.com"}}`)
	t.Setenv("ANY2RSS_LOG_LEVEL", "warn")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var logs bytes.Buffer
	if err := run(ctx, &logs); err != nil {
		t.Fatal(err)
	}
	if logs.Len() != 0 {
		t.Errorf("logs = %s, want nothing below warn", &logs)
	}
}

func TestRunErrors(t *testing.T) {
	const good = `feeds: {x: {type: wordpress, title: X, site: "https://example.com"}}`
	tests := []struct {
		name, feeds, env, value string
		want                    []string
	}{
		{"bad environment", good, "ANY2RSS_CACHE_TTL", "x", []string{"ANY2RSS_CACHE_TTL: "}},
		{"bad feeds", `feeds: {x: {type: rss}}`, "", "", []string{`feed "x": type: unknown type`, `feed "x": title: is required`}},
		{"bad environment and feeds", `feeds: {x: {type: rss}}`, "ANY2RSS_LOG_LEVEL", "x", []string{"ANY2RSS_LOG_LEVEL: ", `feed "x": type: unknown type`}},
		{"bad address", good, "ANY2RSS_LISTEN", "127.0.0.1:none", []string{"listen: "}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setConfig(t, tt.feeds)
			if tt.env != "" {
				t.Setenv(tt.env, tt.value)
			}
			err := run(t.Context(), io.Discard)
			if err == nil {
				t.Fatal("run gave no error")
			}
			for _, want := range tt.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("run = %v, want an error with %q", err, want)
				}
			}
		})
	}
}
