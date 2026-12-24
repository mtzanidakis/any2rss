package config

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// The source types.
const (
	TypeSitemap   = "sitemap"
	TypeWordPress = "wordpress"
)

const (
	defaultLimit = 50
	maxLimit     = 100
)

// Feed is the validated configuration of one feed.
type Feed struct {
	Name     string
	Type     string
	Title    string
	Site     *url.URL
	Limit    int
	CacheTTL time.Duration

	// Only for TypeSitemap. Include and Exclude are nil when not set.
	URL     *url.URL
	Include *regexp.Regexp
	Exclude *regexp.Regexp

	// Only for TypeWordPress.
	Categories        []string
	ExcludeCategories []string
}

type field struct {
	// types that accept the field; all of them when empty.
	types    []string
	required bool
	set      func(*Feed, *yaml.Node) error
}

var fields = map[string]field{
	"type":      {required: true, set: func(f *Feed, n *yaml.Node) error { return setString(&f.Type, n) }},
	"title":     {required: true, set: func(f *Feed, n *yaml.Node) error { return setString(&f.Title, n) }},
	"site":      {required: true, set: func(f *Feed, n *yaml.Node) error { return setURL(&f.Site, n) }},
	"limit":     {set: func(f *Feed, n *yaml.Node) error { return setLimit(&f.Limit, n) }},
	"cache_ttl": {set: func(f *Feed, n *yaml.Node) error { return setDuration(&f.CacheTTL, n) }},

	"url": {
		types: []string{TypeSitemap}, required: true,
		set: func(f *Feed, n *yaml.Node) error { return setURL(&f.URL, n) },
	},
	"include": {
		types: []string{TypeSitemap},
		set:   func(f *Feed, n *yaml.Node) error { return setRegexp(&f.Include, n) },
	},
	"exclude": {
		types: []string{TypeSitemap},
		set:   func(f *Feed, n *yaml.Node) error { return setRegexp(&f.Exclude, n) },
	},

	"categories": {
		types: []string{TypeWordPress},
		set:   func(f *Feed, n *yaml.Node) error { return setSlugs(&f.Categories, n) },
	},
	"exclude_categories": {
		types: []string{TypeWordPress},
		set:   func(f *Feed, n *yaml.Node) error { return setSlugs(&f.ExcludeCategories, n) },
	},
}

var nameRE = regexp.MustCompile(`^[a-z0-9-]+$`)

// LoadFeeds reads and validates the feeds file. The error joins every problem.
func LoadFeeds(path string, defaultTTL time.Duration) ([]Feed, error) {
	data, err := os.ReadFile(path) //nolint:gosec // The path is set by whoever runs the server.
	if err != nil {
		return nil, fmt.Errorf("read the feeds file: %w", err)
	}
	return ParseFeeds(data, defaultTTL)
}

// ParseFeeds is LoadFeeds for the content of the file. The feeds are sorted by
// name.
func ParseFeeds(data []byte, defaultTTL time.Duration) ([]Feed, error) {
	var doc yaml.Node
	if err := yaml.Load(data, &doc); err != nil {
		return nil, fmt.Errorf("parse the feeds file: %w", err)
	}
	if doc.Kind == yaml.DocumentNode {
		doc = *doc.Content[0]
	}

	top, errs := mapping(&doc)
	for _, key := range slices.Sorted(maps.Keys(top)) {
		if key != "feeds" {
			errs = append(errs, fmt.Errorf("%s: unknown key", key))
		}
	}

	var nodes map[string]*yaml.Node
	if n, ok := top["feeds"]; ok {
		var problems []error
		nodes, problems = mapping(n)
		for _, p := range problems {
			errs = append(errs, fmt.Errorf("feeds: %w", p))
		}
	}
	if len(nodes) == 0 {
		errs = append(errs, errors.New("feeds: no feed is configured"))
	}

	feeds := make([]Feed, 0, len(nodes))
	for _, name := range slices.Sorted(maps.Keys(nodes)) {
		f, problems := parseFeed(name, nodes[name])
		for _, p := range problems {
			errs = append(errs, fmt.Errorf("feed %q: %w", name, p))
		}
		if f.CacheTTL == 0 {
			f.CacheTTL = defaultTTL
		}
		feeds = append(feeds, f)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return feeds, nil
}

func parseFeed(name string, n *yaml.Node) (Feed, []error) {
	f := Feed{Name: name, Limit: defaultLimit}
	var errs []error
	if !nameRE.MatchString(name) {
		errs = append(errs, fmt.Errorf("name: must match %s", nameRE))
	}

	values, problems := mapping(n)
	errs = append(errs, problems...)
	for _, key := range slices.Sorted(maps.Keys(values)) {
		fd, ok := fields[key]
		if !ok {
			errs = append(errs, fmt.Errorf("%s: unknown key", key))
			continue
		}
		if err := fd.set(&f, values[key]); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
		}
	}

	knownType := f.Type == TypeSitemap || f.Type == TypeWordPress
	if f.Type != "" && !knownType {
		errs = append(errs, fmt.Errorf("type: unknown type %q", f.Type))
	}

	for _, key := range slices.Sorted(maps.Keys(fields)) {
		fd := fields[key]
		_, isSet := values[key]
		belongs := len(fd.types) == 0 || slices.Contains(fd.types, f.Type)
		switch {
		case isSet && !belongs && knownType:
			errs = append(errs, fmt.Errorf("%s: not an option of type %s", key, f.Type))
		case !isSet && belongs && fd.required:
			errs = append(errs, fmt.Errorf("%s: is required", key))
		}
	}
	return f, errs
}

// mapping returns the values of a mapping by key. Loading into a map would drop
// null keys without an error, and stop at the first duplicate.
func mapping(n *yaml.Node) (map[string]*yaml.Node, []error) {
	n = resolve(n)
	if isNull(n) {
		return nil, nil
	}
	if n.Kind != yaml.MappingNode {
		return nil, []error{fmt.Errorf("line %d: must be a mapping", n.Line)}
	}
	var errs []error
	values := make(map[string]*yaml.Node, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		key := resolve(n.Content[i])
		if _, ok := values[key.Value]; ok {
			errs = append(errs, fmt.Errorf("%s: is set twice, again in line %d", key.Value, key.Line))
			continue
		}
		values[key.Value] = n.Content[i+1]
	}
	return values, errs
}

func resolve(n *yaml.Node) *yaml.Node {
	if n.Kind == yaml.AliasNode {
		return n.Alias
	}
	return n
}

func isNull(n *yaml.Node) bool {
	return n.Kind == yaml.ScalarNode && n.ShortTag() == "!!null"
}

var errEmpty = errors.New("must not be empty")

func setString(dst *string, n *yaml.Node) error {
	if err := n.Load(dst); err != nil {
		return err
	}
	if strings.TrimSpace(*dst) == "" {
		return errEmpty
	}
	return nil
}

func setURL(dst **url.URL, n *yaml.Node) error {
	var s string
	if err := setString(&s, n); err != nil {
		return err
	}
	// The messages leave the value out: it may hold a password.
	u, err := url.Parse(s)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("must be an absolute http or https URL")
	}
	*dst = u
	return nil
}

func setRegexp(dst **regexp.Regexp, n *yaml.Node) error {
	var s string
	if err := setString(&s, n); err != nil {
		return err
	}
	re, err := regexp.Compile(s)
	if err != nil {
		return err
	}
	*dst = re
	return nil
}

func setLimit(dst *int, n *yaml.Node) error {
	var limit int
	if err := n.Load(&limit); err != nil {
		return err
	}
	if limit < 1 || limit > maxLimit {
		return fmt.Errorf("must be from 1 to %d, got %d", maxLimit, limit)
	}
	*dst = limit
	return nil
}

func setDuration(dst *time.Duration, n *yaml.Node) error {
	var s string
	if err := setString(&s, n); err != nil {
		return err
	}
	d, err := parseDuration(s)
	if err != nil {
		return err
	}
	*dst = d
	return nil
}

func setSlugs(dst *[]string, n *yaml.Node) error {
	n = resolve(n)
	if isNull(n) {
		return errEmpty
	}
	if n.Kind != yaml.SequenceNode {
		return errors.New("must be a list")
	}
	// Loading into a []string would drop null items without an error.
	for _, item := range n.Content {
		var slug string
		if err := setString(&slug, item); err != nil {
			return err
		}
		// WordPress reads a comma or a space as the start of another slug.
		if strings.ContainsAny(slug, ", \t\n") {
			return fmt.Errorf("%q is not a slug", slug)
		}
		*dst = append(*dst, slug)
	}
	if len(*dst) == 0 {
		return errEmpty
	}
	return nil
}
