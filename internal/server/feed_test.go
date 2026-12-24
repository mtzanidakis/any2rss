package server

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mtzanidakis/any2rss/internal/config"
	"github.com/mtzanidakis/any2rss/internal/feed"
	"github.com/mtzanidakis/any2rss/internal/fetch"
)

type sourceFunc func(ctx context.Context) ([]feed.Entry, error)

func (f sourceFunc) Entries(ctx context.Context) ([]feed.Entry, error) { return f(ctx) }

type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func testFeed(name string, src sourceFunc) Feed {
	return Feed{
		Config: &config.Feed{
			Name: name, Title: "Title of " + name, CacheTTL: 10 * time.Minute,
			Site: &url.URL{Scheme: "https", Host: "news.example.com", Path: "/", User: url.UserPassword("u", "secret")},
		},
		Source: src,
	}
}

func entry(title string) feed.Entry {
	at := time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC)
	return feed.Entry{ID: "https://news.example.com/a", Link: "https://news.example.com/a", Title: feed.Text{Value: title}, Published: at, Updated: at}
}

func get(ctx context.Context, h http.Handler, path string) *httptest.ResponseRecorder {
	return do(h, httptest.NewRequest(http.MethodGet, path, http.NoBody).WithContext(ctx))
}

func do(h http.Handler, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func testLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, nil)), &buf
}

func TestFeed(t *testing.T) {
	t.Parallel()
	one := testFeed("one", func(context.Context) ([]feed.Entry, error) { return []feed.Entry{entry("first")}, nil })
	two := testFeed("two", func(context.Context) ([]feed.Entry, error) { return []feed.Entry{entry("second")}, nil })
	logger, _ := testLogger()
	h := New([]Feed{one, two}, logger)

	ids := map[string]bool{}
	for name, title := range map[string]string{"one": "first", "two": "second"} {
		rec := get(t.Context(), h, "/feeds/"+name)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d", name, rec.Code)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/atom+xml; charset=utf-8" {
			t.Errorf("Content-Type = %q", got)
		}
		var doc struct {
			ID    string `xml:"id"`
			Title string `xml:"title"`
			Link  struct {
				Href string `xml:"href,attr"`
			} `xml:"link"`
			Entries []struct {
				Title string `xml:"title"`
			} `xml:"entry"`
		}
		if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if doc.Title != "Title of "+name || doc.Link.Href != "https://news.example.com/" ||
			len(doc.Entries) != 1 || doc.Entries[0].Title != title {
			t.Errorf("%s: got %+v", name, doc)
		}
		if strings.Contains(rec.Body.String(), "secret") {
			t.Error("the password of the site is in the feed")
		}
		ids[doc.ID] = true
	}
	if len(ids) != 2 {
		t.Errorf("ids = %v, want one per feed", ids)
	}
	if one.Config.Site.User == nil || one.Config.Site.Fragment != "" {
		t.Errorf("building the feed changed the site to %s", one.Config.Site)
	}

	for _, path := range []string{"/feeds/three", "/feeds/", "/feeds/one/x"} {
		if rec := get(t.Context(), h, path); rec.Code != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, rec.Code)
		}
	}
}

func TestFeedIsCachedForTheTTL(t *testing.T) {
	t.Parallel()
	builds := 0
	f := testFeed("x", func(context.Context) ([]feed.Entry, error) {
		builds++
		return []feed.Entry{entry("x")}, nil
	})
	logger, _ := testLogger()
	c := &clock{now: time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC)}
	h := newHandler([]Feed{f}, logger, c.Now)

	var first string
	for i, step := range []struct {
		after time.Duration
		want  int
	}{{0, 1}, {0, 1}, {10*time.Minute - 1, 1}, {1, 2}, {10*time.Minute - 1, 2}, {time.Hour, 3}} {
		c.now = c.now.Add(step.after)
		rec := get(t.Context(), h, "/feeds/x")
		if rec.Code != http.StatusOK || builds != step.want {
			t.Errorf("step %d: status %d after %d builds, want %d builds", i, rec.Code, builds, step.want)
		}
		if first == "" {
			first = rec.Body.String() + rec.Header().Get("ETag")
		}
		if rec.Body.String()+rec.Header().Get("ETag") != first {
			t.Errorf("step %d: the same items gave other bytes", i)
		}
	}
}

func TestConditionalRequests(t *testing.T) {
	t.Parallel()
	title := "old"
	f := testFeed("x", func(context.Context) ([]feed.Entry, error) { return []feed.Entry{entry(title)}, nil })
	logger, _ := testLogger()
	c := &clock{}
	h := newHandler([]Feed{f}, logger, c.Now)

	etag := get(t.Context(), h, "/feeds/x").Header().Get("ETag")
	if len(etag) < 10 || etag[0] != '"' || etag[len(etag)-1] != '"' {
		t.Fatalf("ETag = %q, want a strong one", etag)
	}
	for _, tt := range []struct {
		ifNoneMatch string
		want        int
	}{
		{etag, http.StatusNotModified},
		{`"other", ` + etag, http.StatusNotModified},
		{"W/" + etag, http.StatusNotModified},
		{"*", http.StatusNotModified},
		{`"other"`, http.StatusOK},
	} {
		req := httptest.NewRequest(http.MethodGet, "/feeds/x", http.NoBody)
		req.Header.Set("If-None-Match", tt.ifNoneMatch)
		rec := do(h, req)
		if rec.Code != tt.want || rec.Header().Get("ETag") != etag || (rec.Body.Len() == 0) != (tt.want == http.StatusNotModified) {
			t.Errorf("If-None-Match %s: status %d, ETag %s, %d bytes", tt.ifNoneMatch, rec.Code, rec.Header().Get("ETag"), rec.Body.Len())
		}
	}

	title = "new"
	c.now = c.now.Add(time.Hour)
	req := httptest.NewRequest(http.MethodGet, "/feeds/x", http.NoBody)
	req.Header.Set("If-None-Match", etag)
	rec := do(h, req)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") == etag {
		t.Errorf("after a change: status %d, ETag %s", rec.Code, rec.Header().Get("ETag"))
	}
}

func TestEmptyFeed(t *testing.T) {
	t.Parallel()
	f := testFeed("x", func(context.Context) ([]feed.Entry, error) { return nil, nil })
	logger, logs := testLogger()
	rec := get(t.Context(), New([]Feed{f}, logger), "/feeds/x")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "<entry>") {
		t.Errorf("status %d, body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "feed=x") {
		t.Errorf("logs = %s, want a warning with the feed", logs)
	}
}

func TestUpstreamErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want string
	}{
		{"source error", errors.New("found an HTML page"), "found an HTML page\n"},
		{
			"fetch error",
			&fetch.Error{Reason: "the site did not answer in time", URL: "https://internal.example.com", Err: errors.New("detail")},
			"the site did not answer in time\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var fail error
			builds := 0
			f := testFeed("x", func(context.Context) ([]feed.Entry, error) {
				builds++
				return []feed.Entry{entry("x")}, fail
			})
			logger, logs := testLogger()
			c := &clock{}
			h := newHandler([]Feed{f}, logger, c.Now)

			// Older content in memory must not hide the failure.
			if rec := get(t.Context(), h, "/feeds/x"); rec.Code != http.StatusOK {
				t.Fatalf("status %d", rec.Code)
			}
			c.now = c.now.Add(time.Hour)
			fail = tt.err
			for range 2 {
				rec := get(t.Context(), h, "/feeds/x")
				if rec.Code != http.StatusBadGateway || rec.Body.String() != tt.want {
					t.Errorf("status %d, body %q, want 502 and %q", rec.Code, rec.Body, tt.want)
				}
				if got := rec.Header().Get("Content-Type"); got != "text/plain; charset=utf-8" {
					t.Errorf("Content-Type = %q", got)
				}
				if rec.Header().Get("ETag") != "" {
					t.Error("the error has an ETag")
				}
			}
			if builds != 3 {
				t.Errorf("%d builds, want 3: failures are not cached", builds)
			}
			if got := logs.String(); !strings.Contains(got, "level=ERROR") || !strings.Contains(got, "feed=x") ||
				!strings.Contains(got, tt.err.Error()) {
				t.Errorf("logs = %s, want the whole error", got)
			}

			fail = nil
			if rec := get(t.Context(), h, "/feeds/x"); rec.Code != http.StatusOK {
				t.Errorf("status %d after the site recovered", rec.Code)
			}
		})
	}
}

func TestConcurrentRequestsShareOneBuild(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var builds atomic.Int32
		release := make(chan struct{})
		f := testFeed("x", func(ctx context.Context) ([]feed.Entry, error) {
			builds.Add(1)
			select {
			case <-release:
				return []feed.Entry{entry("x")}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		other := testFeed("y", func(context.Context) ([]feed.Entry, error) { return nil, nil })
		logger, _ := testLogger()
		h := New([]Feed{f, other}, logger)

		// The first request starts the build and then disconnects.
		first, disconnect := context.WithCancel(t.Context())
		firstDone := make(chan *httptest.ResponseRecorder, 1)
		go func() { firstDone <- get(first, h, "/feeds/x") }()
		synctest.Wait()

		codes := make(chan int, 5)
		for range cap(codes) {
			go func() { codes <- get(t.Context(), h, "/feeds/x").Code }()
		}
		synctest.Wait()
		disconnect()
		if rec := <-firstDone; rec.Code != http.StatusBadGateway {
			t.Errorf("the client that left got status %d, want an error", rec.Code)
		}
		synctest.Wait()

		if rec := get(t.Context(), h, "/feeds/y"); rec.Code != http.StatusOK {
			t.Errorf("another feed: status %d", rec.Code)
		}

		close(release)
		for range cap(codes) {
			if code := <-codes; code != http.StatusOK {
				t.Errorf("status %d", code)
			}
		}
		if n := builds.Load(); n != 1 {
			t.Errorf("%d builds, want 1", n)
		}
	})
}

func TestRequestsDuringBuilds(t *testing.T) {
	t.Parallel()
	f := testFeed("x", func(context.Context) ([]feed.Entry, error) { return []feed.Entry{entry("x")}, nil })
	f.Config.CacheTTL = 1
	h := New([]Feed{f}, slog.New(slog.DiscardHandler))
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 200 {
				if rec := get(t.Context(), h, "/feeds/x"); rec.Code != http.StatusOK {
					t.Errorf("status %d", rec.Code)
				}
			}
		})
	}
	wg.Wait()
}

func TestBuildUsesTheCacheOfABuildThatJustFinished(t *testing.T) {
	t.Parallel()
	c := &feedCache{
		Feed: testFeed("x", func(context.Context) ([]feed.Entry, error) {
			t.Error("a second build started")
			return nil, nil
		}),
		logger: slog.New(slog.DiscardHandler),
	}
	// The clock is read under the lock at each look at the cache. The document
	// arrives after the first look has found an expired one.
	want := &document{expires: time.Unix(1, 0)}
	c.doc = &document{expires: time.Unix(0, 0)}
	looks := 0
	c.now = func() time.Time {
		looks++
		if looks == 2 {
			c.doc = want
		}
		return time.Unix(0, 0)
	}
	if got, err := c.get(t.Context()); err != nil || got != want {
		t.Errorf("got %v, %v", got, err)
	}
}
