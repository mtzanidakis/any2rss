// Package source reads the entries of a feed from a website. There is one file
// per type of website.
package source

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"

	"github.com/mtzanidakis/any2rss/internal/config"
	"github.com/mtzanidakis/any2rss/internal/feed"
	"github.com/mtzanidakis/any2rss/internal/fetch"
)

// Source is a website that a feed is made from.
type Source interface {
	// Entries returns the entries of the feed, newest first. The message of an
	// error is short and fit for the user of the feed, unless the error holds a
	// *fetch.Error, which has its own Reason.
	Entries(ctx context.Context) ([]feed.Entry, error)
}

// New returns the source for the type of cfg.
func New(cfg *config.Feed, client *fetch.Client, logger *slog.Logger) (Source, error) {
	switch cfg.Type {
	case config.TypeSitemap:
		return newSitemap(cfg, client, logger), nil
	case config.TypeWordPress:
		return newWordPress(cfg, client, logger), nil
	default:
		return nil, fmt.Errorf("no source for type %q", cfg.Type)
	}
}

// reportSkipped logs how many of the items could not be used. It is an error if
// that is all of them.
func reportSkipped(ctx context.Context, logger *slog.Logger, skipped, total int) error {
	if skipped == 0 {
		return nil
	}
	if skipped == total {
		return fmt.Errorf("none of the %d items has all of the link, title and date", total)
	}
	logger.WarnContext(ctx, "skipped items without a link, title or date", "skipped", skipped, "items", total)
	return nil
}

// arrange sorts the entries, newest first, and keeps the first with each id: an
// id twice in one feed is not valid Atom. The result does not depend on the
// order of the entries.
func arrange(entries []feed.Entry) []feed.Entry {
	slices.SortFunc(entries, func(a, b feed.Entry) int {
		return cmp.Or(
			b.Published.Compare(a.Published),
			strings.Compare(a.Link, b.Link),
			strings.Compare(a.Title.Value, b.Title.Value),
		)
	})
	seen := make(map[string]bool, len(entries))
	return slices.DeleteFunc(entries, func(e feed.Entry) bool {
		dup := seen[e.ID]
		seen[e.ID] = true
		return dup
	})
}

// shorten limits the message of err, which can quote any part of the response.
func shorten(err error) error {
	return fmt.Errorf("%.200s", err.Error())
}

func isWebURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
