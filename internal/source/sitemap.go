package source

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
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

// sitemap reads a Google News sitemap.
type sitemap struct {
	cfg    *config.Feed
	client *fetch.Client
	logger *slog.Logger
}

func newSitemap(cfg *config.Feed, client *fetch.Client, logger *slog.Logger) *sitemap {
	return &sitemap{cfg: cfg, client: client, logger: logger}
}

// Entries returns the entries of the sitemap that pass the filters, newest
// first.
func (s *sitemap) Entries(ctx context.Context) ([]feed.Entry, error) {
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
	if err := reportSkipped(ctx, s.logger, skipped, len(items)); err != nil {
		return nil, err
	}

	entries = arrange(entries)
	return entries[:min(len(entries), s.cfg.Limit)], nil
}

func (s *sitemap) wants(link string) bool {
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
		var doc newsSitemap
		if err := d.DecodeElement(&doc, &root); err != nil {
			return nil, fmt.Errorf("the sitemap is not valid: %w", shorten(err))
		}
		return doc.Items, nil
	}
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
