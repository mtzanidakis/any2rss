// Package source reads the entries of a feed from a website. There is one type
// per kind of website.
package source

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mtzanidakis/any2rss/internal/config"
	"github.com/mtzanidakis/any2rss/internal/feed"
	"github.com/mtzanidakis/any2rss/internal/fetch"
)

const sitemapNS = "http://www.sitemaps.org/schemas/sitemap/0.9"

type newsSitemap struct {
	Items []newsItem `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 url"`
}

type newsItem struct {
	Loc  string `xml:"http://www.sitemaps.org/schemas/sitemap/0.9 loc"`
	News struct {
		Date  string `xml:"http://www.google.com/schemas/sitemap-news/0.9 publication_date"`
		Title string `xml:"http://www.google.com/schemas/sitemap-news/0.9 title"`
	} `xml:"http://www.google.com/schemas/sitemap-news/0.9 news"`
}

// Sitemap reads a Google News sitemap.
type Sitemap struct {
	cfg    *config.Feed
	client *fetch.Client
	logger *slog.Logger
}

// NewSitemap returns the source for a feed of type sitemap.
func NewSitemap(cfg *config.Feed, client *fetch.Client, logger *slog.Logger) *Sitemap {
	return &Sitemap{cfg: cfg, client: client, logger: logger}
}

// Entries returns the entries of the sitemap that pass the filters, newest
// first.
func (s *Sitemap) Entries(ctx context.Context) ([]feed.Entry, error) {
	body, err := s.client.Get(ctx, s.cfg.URL)
	if err != nil {
		return nil, err
	}
	items, err := parseSitemap(body)
	if err != nil {
		return nil, err
	}

	entries := make([]feed.Entry, 0, len(items))
	skipped := 0
	for i := range items {
		entry, ok := items[i].entry()
		if !ok {
			skipped++
			continue
		}
		if s.wants(entry.Link) {
			entries = append(entries, entry)
		}
	}
	if skipped > 0 {
		if skipped == len(items) {
			return nil, fmt.Errorf("none of the %d items of the sitemap has a link, a news title and a date", skipped)
		}
		s.logger.WarnContext(ctx, "skipped items without a link, title or date", "skipped", skipped, "items", len(items))
	}

	slices.SortFunc(entries, func(a, b feed.Entry) int {
		return cmp.Or(
			b.Published.Compare(a.Published),
			strings.Compare(a.Link, b.Link),
			strings.Compare(a.Title.Value, b.Title.Value),
		)
	})
	entries = uniqueIDs(entries)
	return entries[:min(len(entries), s.cfg.Limit)], nil
}

// uniqueIDs keeps the first entry with each id. An id twice in one feed is not
// valid Atom.
func uniqueIDs(entries []feed.Entry) []feed.Entry {
	seen := make(map[string]bool, len(entries))
	return slices.DeleteFunc(entries, func(e feed.Entry) bool {
		dup := seen[e.ID]
		seen[e.ID] = true
		return dup
	})
}

func (s *Sitemap) wants(link string) bool {
	if s.cfg.Include != nil && !s.cfg.Include.MatchString(link) {
		return false
	}
	return s.cfg.Exclude == nil || !s.cfg.Exclude.MatchString(link)
}

func (i *newsItem) entry() (feed.Entry, bool) {
	link, title := strings.TrimSpace(i.Loc), strings.TrimSpace(i.News.Title)
	date, err := parseW3CDate(strings.TrimSpace(i.News.Date))
	if err != nil || title == "" || !isWebURL(link) {
		return feed.Entry{}, false
	}
	return feed.Entry{
		ID:        link,
		Title:     feed.Text{Value: title},
		Link:      link,
		Published: date,
		Updated:   date,
	}, true
}

var (
	errHTML = errors.New("found an HTML page, want a news sitemap")
	htmlRE  = regexp.MustCompile(`(?i)<html[\s>]`)
)

func parseSitemap(body []byte) ([]newsItem, error) {
	d := xml.NewDecoder(bytes.NewReader(body))
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the response is not a sitemap: it has no XML element")
		}
		if err != nil {
			// Most HTML pages are not well-formed XML.
			if htmlRE.Match(body) {
				return nil, errHTML
			}
			return nil, fmt.Errorf("the response is not a sitemap: %w", shorten(err))
		}
		root, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if err := checkRoot(root.Name); err != nil {
			return nil, err
		}
		var sitemap newsSitemap
		if err := d.DecodeElement(&sitemap, &root); err != nil {
			return nil, fmt.Errorf("the sitemap is not valid: %w", shorten(err))
		}
		return sitemap.Items, nil
	}
}

// shorten limits the message of err, which can quote any part of the response.
func shorten(err error) error {
	return fmt.Errorf("%.200s", err.Error())
}

func checkRoot(name xml.Name) error {
	switch {
	case name.Local == "urlset" && name.Space == sitemapNS:
		return nil
	case name.Local == "sitemapindex":
		return errors.New("found a sitemap index, want the news sitemap itself")
	case strings.EqualFold(name.Local, "html"):
		return errHTML
	default:
		return fmt.Errorf("found the root element %.100q in the namespace %.100q, want a news sitemap", name.Local, name.Space)
	}
}

func parseW3CDate(s string) (time.Time, error) {
	var (
		t   time.Time
		err error
	)
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00", time.DateOnly} {
		if t, err = time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return t, err
}

func isWebURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
