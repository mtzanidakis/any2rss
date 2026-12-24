package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/mtzanidakis/any2rss/internal/config"
	"github.com/mtzanidakis/any2rss/internal/feed"
	"github.com/mtzanidakis/any2rss/internal/fetch"
	"github.com/mtzanidakis/any2rss/internal/source"
)

// Feed is a configured feed with the source of its entries.
type Feed struct {
	Config *config.Feed
	Source source.Source
}

// document is a built feed. It does not change after it is built.
type document struct {
	body    []byte
	etag    string
	expires time.Time
}

// feedCache builds one feed on request and keeps it for its TTL.
type feedCache struct {
	Feed
	logger *slog.Logger
	now    func() time.Time

	builds singleflight.Group
	mu     sync.Mutex
	doc    *document
}

func (c *feedCache) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	doc, err := c.get(r.Context())
	// The request can be canceled with the client still there, so it gets an
	// answer in any case: without one, net/http sends an empty 200.
	if err != nil {
		http.Error(w, reason(err), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/atom+xml; charset=utf-8")
	w.Header().Set("ETag", doc.etag)
	// ServeContent handles If-None-Match.
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(doc.body))
}

// get returns the feed from memory, or builds it. All the requests that wait
// for the same build share its result, and it goes on when they disconnect.
func (c *feedCache) get(ctx context.Context) (*document, error) {
	if doc := c.cached(); doc != nil {
		return doc, nil
	}
	result := c.builds.DoChan("", func() (any, error) {
		// Another build can have finished since the check above.
		if doc := c.cached(); doc != nil {
			return doc, nil
		}
		return c.build(context.WithoutCancel(ctx))
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-result:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(*document), nil
	}
}

func (c *feedCache) cached() *document {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if c.doc == nil || !now.Before(c.doc.expires) {
		return nil
	}
	return c.doc
}

func (c *feedCache) build(ctx context.Context) (*document, error) {
	start := c.now()
	entries, err := c.Source.Entries(ctx)
	if err != nil {
		c.logger.ErrorContext(ctx, "cannot build the feed", "error", err)
		return nil, err
	}
	if len(entries) == 0 {
		c.logger.WarnContext(ctx, "the feed is empty: the source has no matching items")
	}
	body, err := newFeed(c.Config, entries).Atom()
	if err != nil {
		c.logger.ErrorContext(ctx, "cannot build the feed", "error", err)
		return nil, err
	}

	end := c.now()
	sum := sha256.Sum256(body)
	doc := &document{
		body:    body,
		etag:    `"` + hex.EncodeToString(sum[:16]) + `"`,
		expires: end.Add(c.Config.CacheTTL),
	}
	c.mu.Lock()
	c.doc = doc
	c.mu.Unlock()
	c.logger.InfoContext(ctx, "built the feed", "entries", len(entries), "duration", end.Sub(start).String())
	return doc, nil
}

func newFeed(cfg *config.Feed, entries []feed.Entry) *feed.Feed {
	link := *cfg.Site
	// A password that the site needs is not for the readers of the feed.
	link.User = nil
	// Two feeds of one site need different ids.
	id := link
	id.Fragment, id.RawFragment = cfg.Name, ""
	return &feed.Feed{ID: id.String(), Title: cfg.Title, Link: link.String(), Entries: entries}
}

// reason is what the client gets to know about err.
func reason(err error) string {
	var fetchErr *fetch.Error
	if errors.As(err, &fetchErr) {
		return fetchErr.Reason
	}
	return err.Error()
}
