package source

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log/slog"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mtzanidakis/any2rss/internal/config"
	"github.com/mtzanidakis/any2rss/internal/feed"
	"github.com/mtzanidakis/any2rss/internal/fetch"
)

const (
	// wpMaxPage is the largest per_page that the API accepts.
	wpMaxPage = 100
	// categoryTTL limits how long a category that was deleted and made again
	// gives an empty feed: WordPress has no error for an id that is gone.
	categoryTTL = time.Hour
)

type wpRendered struct {
	Rendered string `json:"rendered"`
}

type wpPost struct {
	GUID          wpRendered `json:"guid"`
	Link          string     `json:"link"`
	DateGMT       string     `json:"date_gmt"`
	ModifiedGMT   string     `json:"modified_gmt"`
	Title         wpRendered `json:"title"`
	Excerpt       wpRendered `json:"excerpt"`
	Content       wpRendered `json:"content"`
	FeaturedMedia int        `json:"featured_media"`
}

type wpMedia struct {
	ID        int    `json:"id"`
	SourceURL string `json:"source_url"`
	AltText   string `json:"alt_text"`
	MIMEType  string `json:"mime_type"`
}

type wpCategory struct {
	ID   int    `json:"id"`
	Slug string `json:"slug"`
}

// wordPress reads the posts of a WordPress site from its REST API.
type wordPress struct {
	cfg    *config.Feed
	client *fetch.Client
	logger *slog.Logger
	now    func() time.Time

	mu sync.Mutex
	// filter is the part of the posts query that selects the categories.
	filter        url.Values
	filterExpires time.Time
}

func newWordPress(cfg *config.Feed, client *fetch.Client, logger *slog.Logger) *wordPress {
	return &wordPress{cfg: cfg, client: client, logger: logger, now: time.Now}
}

// Entries returns the latest posts, newest first.
func (w *wordPress) Entries(ctx context.Context) ([]feed.Entry, error) {
	filter, err := w.categoryFilter(ctx)
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"per_page": {strconv.Itoa(w.cfg.Limit)},
		"_fields":  {"guid,link,date_gmt,modified_gmt,title,excerpt,content,featured_media"},
	}
	for key, values := range filter {
		query[key] = values
	}
	posts, err := wpGet[wpPost](ctx, w, "posts", query)
	if err != nil {
		return nil, err
	}

	images := w.images(ctx, posts)
	entries := make([]feed.Entry, 0, len(posts))
	skipped := 0
	for i := range posts {
		entry, ok := posts[i].entry()
		if !ok {
			skipped++
			continue
		}
		if image, ok := images[posts[i].FeaturedMedia]; ok {
			entry.Content.Value = withImage(entry.Content.Value, &image)
		}
		entries = append(entries, entry)
	}
	if err := reportSkipped(ctx, w.logger, skipped, len(posts)); err != nil {
		return nil, err
	}
	return arrange(entries), nil
}

func (p *wpPost) entry() (feed.Entry, bool) {
	published, err := parseGMT(p.DateGMT)
	if err != nil || !isWebURL(p.Link) {
		return feed.Entry{}, false
	}
	// A scheduled post was last modified before it was published.
	updated, err := parseGMT(p.ModifiedGMT)
	if err != nil || updated.Before(published) {
		updated = published
	}
	// WordPress escapes the ampersands of the guid.
	id := strings.TrimSpace(html.UnescapeString(p.GUID.Rendered))
	if id == "" {
		id = p.Link
	}
	return feed.Entry{
		ID:        id,
		Title:     feed.Text{Value: plainText(p.Title.Rendered)},
		Link:      p.Link,
		Published: published,
		Updated:   updated,
		Summary:   feed.Text{Value: strings.TrimSpace(p.Excerpt.Rendered), HTML: true},
		Content:   feed.Text{Value: strings.TrimSpace(p.Content.Rendered), HTML: true},
	}, true
}

var (
	// commentRE and tagRE must not be one expression: every tag after a comment
	// that never ends would then cost a scan of the rest of the title.
	commentRE = regexp.MustCompile(`(?s)<!--.*?-->`)
	brRE      = regexp.MustCompile(`(?i)<br\b[^>]*>`)
	// tagRE needs a letter after the "<", so that "1 < 2" is not a tag.
	tagRE = regexp.MustCompile(`</?[a-zA-Z][^>]*>`)
)

// plainText turns the HTML of a title into one line of text. Feed readers do not
// agree on titles with markup: some show the tags and the entities as they are.
func plainText(s string) string {
	s = commentRE.ReplaceAllString(s, "")
	s = brRE.ReplaceAllString(s, " ")
	s = tagRE.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(html.UnescapeString(s)), " ")
}

// categoryFilter resolves the slugs of the configuration and keeps the result
// for categoryTTL.
func (w *wordPress) categoryFilter(ctx context.Context) (url.Values, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	slugs := slices.Concat(w.cfg.Categories, w.cfg.ExcludeCategories)
	if len(slugs) == 0 {
		return nil, nil
	}
	now := w.now()
	if now.Before(w.filterExpires) {
		return w.filter, nil
	}

	ids := make(map[string]string, len(slugs))
	for chunk := range slices.Chunk(slugs, wpMaxPage) {
		categories, err := wpGet[wpCategory](ctx, w, "categories", url.Values{
			"slug":     {strings.Join(chunk, ",")},
			"per_page": {strconv.Itoa(wpMaxPage)},
			"_fields":  {"id,slug"},
		})
		if err != nil {
			return nil, err
		}
		for _, c := range categories {
			ids[normalizeSlug(c.Slug)] = strconv.Itoa(c.ID)
		}
	}

	filter := url.Values{}
	var errs []error
	for _, p := range []struct {
		param string
		slugs []string
	}{
		{"categories", w.cfg.Categories},
		{"categories_exclude", w.cfg.ExcludeCategories},
	} {
		if len(p.slugs) == 0 {
			continue
		}
		terms := make([]string, 0, len(p.slugs))
		for _, slug := range p.slugs {
			id, ok := ids[normalizeSlug(slug)]
			if !ok {
				errs = append(errs, fmt.Errorf("the site has no category with the slug %q", slug))
			}
			terms = append(terms, id)
		}
		filter.Set(p.param+"[terms]", strings.Join(terms, ","))
		filter.Set(p.param+"[include_children]", "true")
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	w.filter, w.filterExpires = filter, now.Add(categoryTTL)
	return filter, nil
}

// normalizeSlug makes both forms of a slug that is not ASCII equal. WordPress
// stores and returns it percent-encoded.
func normalizeSlug(slug string) string {
	if s, err := url.PathUnescape(slug); err == nil {
		slug = s
	}
	return strings.ToLower(slug)
}

// images returns the featured images of the posts by id. A failure is only
// logged: the posts are worth more than their images.
func (w *wordPress) images(ctx context.Context, posts []wpPost) map[int]wpMedia {
	var ids []string
	for i := range posts {
		id := strconv.Itoa(posts[i].FeaturedMedia)
		if posts[i].FeaturedMedia > 0 && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	media, err := wpGet[json.RawMessage](ctx, w, "media", url.Values{
		"include":  {strings.Join(ids, ",")},
		"per_page": {strconv.Itoa(wpMaxPage)},
		"_fields":  {"id,source_url,alt_text,mime_type"},
	})
	if err != nil {
		w.logger.WarnContext(ctx, "serving the feed without images", "error", err)
		return nil
	}
	images := make(map[int]wpMedia, len(media))
	for _, raw := range media {
		// WordPress sends false as the URL of a file that is gone. One such
		// item must not cost the others their image.
		var m wpMedia
		if err := json.Unmarshal(raw, &m); err != nil {
			w.logger.WarnContext(ctx, "skipped an image", "error", err)
			continue
		}
		if strings.HasPrefix(m.MIMEType, "image/") && isWebURL(m.SourceURL) {
			images[m.ID] = m
		}
	}
	return images
}

func withImage(content string, image *wpMedia) string {
	if hasImage(content, image.SourceURL) {
		return content
	}
	img := `<p><img src="` + html.EscapeString(image.SourceURL) + `" alt="` + html.EscapeString(image.AltText) + `"></p>`
	return strings.TrimSpace(img + "\n" + content)
}

var originalRE = regexp.MustCompile(`-(?:scaled|rotated)$`)

// hasImage reports whether content shows the image, in any of the sizes that
// WordPress makes of it. It compares the paths only, because the scheme and the
// host can differ.
func hasImage(content, src string) bool {
	u, err := url.Parse(src)
	if err != nil {
		return false
	}
	if u.RawQuery != "" || path.Ext(u.Path) == "" {
		// Not a plain file, so the path alone does not name the image.
		re, err := regexp.Compile(`(?i)<img\s[^>]*` + regexp.QuoteMeta(src) + `["'\s]`)
		return err == nil && re.MatchString(html.UnescapeString(content))
	}
	variants := func(p string) string {
		ext := path.Ext(p)
		stem := originalRE.ReplaceAllString(strings.TrimSuffix(p, ext), "")
		return regexp.QuoteMeta(stem) + `(?:-\d+x\d+|-scaled|-rotated)?` + regexp.QuoteMeta(ext)
	}
	re, err := regexp.Compile(`(?i)<img\s[^>]*(?:` + variants(u.Path) + `|` + variants(u.EscapedPath()) + `)`)
	return err == nil && re.MatchString(content)
}

// wpGet returns the list at the endpoint of the API.
func wpGet[T any](ctx context.Context, w *wordPress, endpoint string, query url.Values) ([]T, error) {
	u := w.cfg.Site.JoinPath("wp-json/wp/v2", endpoint) //nolint:gosec // The endpoint is a constant of the caller.
	u.RawQuery = query.Encode()
	u.Fragment = ""
	body, err := w.client.Get(ctx, u)
	if err != nil {
		return nil, err
	}
	var list []T
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("the WordPress API gave no list of %s: %w", endpoint, shorten(err))
	}
	if list == nil {
		return nil, fmt.Errorf("the WordPress API gave no list of %s: null", endpoint)
	}
	return list, nil
}

// parseGMT reads the date form of the *_gmt fields, which is UTC without saying
// so.
func parseGMT(s string) (time.Time, error) {
	return time.Parse("2006-01-02T15:04:05", s)
}
