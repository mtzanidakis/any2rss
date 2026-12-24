package source

import (
	"context"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mtzanidakis/any2rss/internal/config"
	"github.com/mtzanidakis/any2rss/internal/feed"
)

const apiPath = "/blog/wp-json/wp/v2/"

// fakeWordPress answers each endpoint with a fixed body and keeps the queries.
// An endpoint without a body answers with status 500.
type fakeWordPress struct {
	bodies map[string]string

	mu      sync.Mutex
	queries map[string][]url.Values
}

func (f *fakeWordPress) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	endpoint, ok := strings.CutPrefix(r.URL.Path, apiPath)
	if !ok {
		http.NotFound(w, r)
		return
	}
	f.mu.Lock()
	f.queries[endpoint] = append(f.queries[endpoint], r.URL.Query())
	body, ok := f.bodies[endpoint]
	f.mu.Unlock()
	if !ok {
		http.Error(w, "broken", http.StatusInternalServerError)
		return
	}
	_, _ = io.WriteString(w, body)
}

func (f *fakeWordPress) set(endpoint, body string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.bodies[endpoint] = body
}

func (f *fakeWordPress) seen(endpoint string) []url.Values {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.queries[endpoint])
}

func newFake(t *testing.T, bodies map[string]string) (*fakeWordPress, *config.Feed) {
	t.Helper()
	f := &fakeWordPress{bodies: bodies, queries: map[string][]url.Values{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, &config.Feed{
		Name: "x", Type: config.TypeWordPress, Limit: 7, Site: mustParse(t, srv.URL+"/blog/?q=1#top"),
	}
}

func post(id int) string {
	return fmt.Sprintf(`{"guid":{"rendered":"https://blog.example.com/?p=%d"},"link":"https://blog.example.com/%d/",`+
		`"date_gmt":"2026-05-%02dT10:00:00","modified_gmt":"2026-05-%02dT11:00:00",`+
		`"title":{"rendered":"Post %d"},"excerpt":{"rendered":""},"content":{"rendered":"<p>Body</p>","protected":false},`+
		`"featured_media":0}`, id, id, id, id, id)
}

func wpEntries(t *testing.T, cfg *config.Feed) (entries []feed.Entry, log string, err error) {
	t.Helper()
	logger, buf := testLogger()
	entries, err = newWordPress(cfg, testClient(), logger).Entries(t.Context())
	return entries, buf.String(), err
}

func TestWordPressEntry(t *testing.T) {
	t.Parallel()
	fake, cfg := newFake(t, map[string]string{"posts": `[{
		"guid": {"rendered": "https://blog.example.com/?post_type=post&#038;p=1"},
		"link": "https://blog.example.com/cats/",
		"date_gmt": "2026-05-04T21:30:00",
		"modified_gmt": "2026-05-05T06:00:00",
		"title": {"rendered": "Cats &#038; <em>dogs</em>"},
		"excerpt": {"rendered": "<p>Short</p>\n"},
		"content": {"rendered": "\n<p>Long</p>\n", "protected": false},
		"featured_media": 0
	}]`})
	entries, log, err := wpEntries(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	want := feed.Entry{
		ID:        "https://blog.example.com/?post_type=post&p=1",
		Title:     feed.Text{Value: "Cats & dogs"},
		Link:      "https://blog.example.com/cats/",
		Published: time.Date(2026, 5, 4, 21, 30, 0, 0, time.UTC),
		Updated:   time.Date(2026, 5, 5, 6, 0, 0, 0, time.UTC),
		Summary:   feed.Text{Value: "<p>Short</p>", HTML: true},
		Content:   feed.Text{Value: "<p>Long</p>", HTML: true},
	}
	if len(entries) != 1 || entries[0] != want {
		t.Errorf("got %+v, want %+v", entries, want)
	}
	if log != "" {
		t.Errorf("unexpected log: %s", log)
	}

	wantQuery := url.Values{
		"per_page": {"7"},
		"_fields":  {"guid,link,date_gmt,modified_gmt,title,excerpt,content,featured_media"},
	}
	if got := fake.seen("posts"); len(got) != 1 || got[0].Encode() != wantQuery.Encode() {
		t.Errorf("posts queries = %v, want one %v", got, wantQuery)
	}
	if got := len(fake.seen("categories")) + len(fake.seen("media")); got != 0 {
		t.Errorf("%d requests for categories and media, want none", got)
	}
}

func TestWordPressFallbacks(t *testing.T) {
	t.Parallel()
	const day = "2026-05-04T10:00:00"
	tests := []struct {
		name, guid, modified string
		wantID, wantUpdated  string
	}{
		{"empty guid", "", day, "https://blog.example.com/a/", "2026-05-04T10:00:00Z"},
		{"no modified date", "g", "", "g", "2026-05-04T10:00:00Z"},
		{"modified before it was published", "g", "2026-05-01T10:00:00", "g", "2026-05-04T10:00:00Z"},
		{"modified after it was published", "g", "2026-05-05T10:00:00", "g", "2026-05-05T10:00:00Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, cfg := newFake(t, map[string]string{"posts": fmt.Sprintf(
				`[{"guid":{"rendered":%q},"link":"https://blog.example.com/a/","date_gmt":%q,"modified_gmt":%q}]`,
				tt.guid, day, tt.modified)})
			entries, _, err := wpEntries(t, cfg)
			if err != nil || len(entries) != 1 {
				t.Fatalf("got %v, %v", entries, err)
			}
			if got := entries[0].ID; got != tt.wantID {
				t.Errorf("id = %q, want %q", got, tt.wantID)
			}
			if got := entries[0].Updated.Format(time.RFC3339); got != tt.wantUpdated {
				t.Errorf("updated = %s, want %s", got, tt.wantUpdated)
			}
		})
	}
}

func TestWordPressOrderAndUnusablePosts(t *testing.T) {
	t.Parallel()
	noDate := `{"link":"https://blog.example.com/x/","date_gmt":null}`
	noLink := `{"link":"javascript:alert(1)","date_gmt":"2026-05-04T10:00:00"}`

	_, cfg := newFake(t, map[string]string{"posts": "[" + strings.Join([]string{post(1), noDate, post(3), noLink, post(2)}, ",") + "]"})
	entries, log, err := wpEntries(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := range entries {
		ids = append(ids, strings.TrimPrefix(entries[i].ID, "https://blog.example.com/?p="))
	}
	if !slices.Equal(ids, []string{"3", "2", "1"}) {
		t.Errorf("ids = %q", ids)
	}
	if !strings.Contains(log, "skipped=2 items=5") {
		t.Errorf("log = %q", log)
	}

	_, cfg = newFake(t, map[string]string{"posts": "[" + noDate + "," + noLink + "]"})
	if entries, _, err := wpEntries(t, cfg); err == nil || !strings.Contains(err.Error(), "none of the 2 items") {
		t.Errorf("got %v, %v; want an error for only unusable posts", entries, err)
	}

	_, cfg = newFake(t, map[string]string{"posts": "[]"})
	if entries, _, err := wpEntries(t, cfg); err != nil || len(entries) != 0 {
		t.Errorf("got %v, %v; want no entries and no error", entries, err)
	}
}

func TestWordPressCategories(t *testing.T) {
	t.Parallel()
	const categories = `[{"id":8,"slug":"politics"},{"id":9,"slug":"economy"},{"id":10,"slug":"viral"},{"id":11,"slug":"%ce%bd%ce%ad%ce%b1"}]`
	tests := []struct {
		name             string
		include, exclude []string
		wantSlugs        string
		want             url.Values
	}{
		{
			"include", []string{"politics", "economy"}, nil, "politics,economy",
			url.Values{"categories[terms]": {"8,9"}, "categories[include_children]": {"true"}},
		},
		{
			"exclude", nil, []string{"viral"}, "viral",
			url.Values{"categories_exclude[terms]": {"10"}, "categories_exclude[include_children]": {"true"}},
		},
		{
			"both", []string{"politics"}, []string{"viral"}, "politics,viral",
			url.Values{
				"categories[terms]": {"8"}, "categories[include_children]": {"true"},
				"categories_exclude[terms]": {"10"}, "categories_exclude[include_children]": {"true"},
			},
		},
		{
			"other case", []string{"Politics"}, nil, "Politics",
			url.Values{"categories[terms]": {"8"}, "categories[include_children]": {"true"}},
		},
		{
			"not ASCII", []string{"νέα"}, []string{"%CE%BD%CE%AD%CE%B1"}, "νέα,%CE%BD%CE%AD%CE%B1",
			url.Values{
				"categories[terms]": {"11"}, "categories[include_children]": {"true"},
				"categories_exclude[terms]": {"11"}, "categories_exclude[include_children]": {"true"},
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fake, cfg := newFake(t, map[string]string{"categories": categories, "posts": "[" + post(1) + "]"})
			cfg.Categories, cfg.ExcludeCategories = tt.include, tt.exclude
			logger, _ := testLogger()
			w := newWordPress(cfg, testClient(), logger)
			for range 2 {
				if _, err := w.Entries(t.Context()); err != nil {
					t.Fatal(err)
				}
			}

			lookups := fake.seen("categories")
			if len(lookups) != 1 {
				t.Fatalf("%d category lookups for two fetches, want 1", len(lookups))
			}
			if got := lookups[0]; got.Get("slug") != tt.wantSlugs || got.Get("per_page") != "100" || got.Get("_fields") != "id,slug" {
				t.Errorf("category lookup = %v", got)
			}
			queries := fake.seen("posts")
			if len(queries) != 2 {
				t.Fatalf("%d posts requests, want 2", len(queries))
			}
			for _, got := range queries {
				got.Del("per_page")
				got.Del("_fields")
				if got.Encode() != tt.want.Encode() {
					t.Errorf("posts filter = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

func TestWordPressUnknownCategories(t *testing.T) {
	t.Parallel()
	fake, cfg := newFake(t, map[string]string{"categories": `[{"id":8,"slug":"politics"}]`, "posts": "[" + post(1) + "]"})
	cfg.Categories, cfg.ExcludeCategories = []string{"politics", "nope"}, []string{"gone"}
	logger, _ := testLogger()
	w := newWordPress(cfg, testClient(), logger)

	_, err := w.Entries(t.Context())
	if err == nil || !strings.Contains(err.Error(), `"nope"`) || !strings.Contains(err.Error(), `"gone"`) ||
		strings.Contains(err.Error(), "politics") {
		t.Errorf("err = %v, want it to name the unknown slugs", err)
	}
	if n := len(fake.seen("posts")); n != 0 {
		t.Errorf("%d posts requests without a valid filter", n)
	}

	// The failure is not kept.
	fake.set("categories", `[{"id":8,"slug":"politics"},{"id":9,"slug":"nope"},{"id":10,"slug":"gone"}]`)
	if _, err := w.Entries(t.Context()); err != nil {
		t.Errorf("err = %v after the categories were created", err)
	}
}

func TestWordPressCategoriesExpire(t *testing.T) {
	t.Parallel()
	fake, cfg := newFake(t, map[string]string{"categories": `[{"id":8,"slug":"politics"}]`, "posts": "[]"})
	cfg.Categories = []string{"politics"}
	logger, _ := testLogger()
	w := newWordPress(cfg, testClient(), logger)
	now := time.Date(2026, 5, 4, 0, 0, 0, 0, time.UTC)
	w.now = func() time.Time { return now }

	for _, step := range []struct {
		after time.Duration
		want  string
	}{{0, "8"}, {categoryTTL - 1, "8"}, {1, "99"}, {categoryTTL - 1, "99"}} {
		now = now.Add(step.after)
		if _, err := w.Entries(t.Context()); err != nil {
			t.Fatal(err)
		}
		queries := fake.seen("posts")
		if got := queries[len(queries)-1].Get("categories[terms]"); got != step.want {
			t.Errorf("after %s: category id = %s, want %s", step.after, got, step.want)
		}
		fake.set("categories", `[{"id":99,"slug":"politics"}]`)
	}
}

func TestWordPressManyCategories(t *testing.T) {
	t.Parallel()
	fake, cfg := newFake(t, map[string]string{"categories": `[{"id":8,"slug":"a"}]`, "posts": "[]"})
	cfg.Categories = slices.Repeat([]string{"a"}, 101)
	if _, _, err := wpEntries(t, cfg); err != nil {
		t.Fatal(err)
	}
	var sizes []int
	for _, q := range fake.seen("categories") {
		sizes = append(sizes, len(strings.Split(q.Get("slug"), ",")))
	}
	if !slices.Equal(sizes, []int{100, 1}) {
		t.Errorf("slugs per lookup = %v, want at most the page size", sizes)
	}
}

func TestWordPressImages(t *testing.T) {
	t.Parallel()
	posts := "[" + strings.Join([]string{
		strings.Replace(post(4), `"featured_media":0`, `"featured_media":40`, 1),
		strings.Replace(post(3), `"featured_media":0`, `"featured_media":30`, 1),
		strings.Replace(post(2), `"featured_media":0`, `"featured_media":40`, 1),
		strings.Replace(post(1), `"featured_media":0`, `"featured_media":50`, 1),
		strings.Replace(post(5), `"featured_media":0`, `"featured_media":60`, 1),
		post(6),
	}, ",") + "]"
	const media = `[
		{"id":40,"source_url":"https://blog.example.com/a.jpg?x=1&y=2","alt_text":"A \"big\" <cat>","mime_type":"image/jpeg"},
		{"id":30,"source_url":"https://blog.example.com/clip.mp4","alt_text":"","mime_type":"video/mp4"},
		{"id":50,"source_url":false,"alt_text":"","mime_type":"image/png"},
		{"id":60,"source_url":"javascript:alert(1)","alt_text":"","mime_type":"image/png"}]`
	const withCat = `<p><img src="https://blog.example.com/a.jpg?x=1&amp;y=2" alt="A &#34;big&#34; &lt;cat&gt;"></p>` + "\n<p>Body</p>"

	fake, cfg := newFake(t, map[string]string{"posts": posts, "media": media})
	entries, log, err := wpEntries(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for i := range entries {
		got = append(got, entries[i].Content.Value)
	}
	want := []string{"<p>Body</p>", "<p>Body</p>", withCat, "<p>Body</p>", withCat, "<p>Body</p>"}
	if !slices.Equal(got, want) {
		t.Errorf("contents:\n%q\nwant:\n%q", got, want)
	}
	if strings.Count(log, "\n") != 1 || !strings.Contains(log, "skipped an image") {
		t.Errorf("log = %q, want one line for the image without a URL", log)
	}
	wantQuery := url.Values{"include": {"40,30,50,60"}, "per_page": {"100"}, "_fields": {"id,source_url,alt_text,mime_type"}}
	if q := fake.seen("media"); len(q) != 1 || q[0].Encode() != wantQuery.Encode() {
		t.Errorf("media queries = %v, want one %v", q, wantQuery)
	}

	_, cfg = newFake(t, map[string]string{"posts": posts})
	entries, log, err = wpEntries(t, cfg)
	if err != nil || len(entries) != 6 {
		t.Fatalf("got %d entries, %v when the images fail", len(entries), err)
	}
	if entries[2].Content.Value != "<p>Body</p>" {
		t.Errorf("content = %q", entries[2].Content.Value)
	}
	if !strings.Contains(log, "without images") || !strings.Contains(log, "status 500") {
		t.Errorf("log = %q", log)
	}
}

func TestWithImage(t *testing.T) {
	t.Parallel()
	const src = "https://blog.example.com/uploads/2026/big-cat.jpg"
	tests := []struct {
		name, src, content string
		added              bool
	}{
		{"no content", src, "", true},
		{"no image", src, "<p>Text</p>", true},
		{"same image", src, `<p><img class="x" src="` + src + `"></p>`, false},
		{"upper case tag", src, `<IMG SRC="` + src + `">`, false},
		{"other host and scheme", src, `<img src="http://cdn.example.com/uploads/2026/big-cat.jpg?w=300">`, false},
		{"other size", src, "<img\nsrc='/uploads/2026/big-cat-1024x683.jpg'>", false},
		{"scaled original", "https://blog.example.com/uploads/2026/big-cat-scaled.jpg", `<img src="/uploads/2026/big-cat-300x200.jpg">`, false},
		{"rotated original", "https://blog.example.com/uploads/2026/big-cat-rotated.jpg", `<img src="/uploads/2026/big-cat-300x200.jpg">`, false},
		{"scaled in the content", src, `<img src="/uploads/2026/big-cat-scaled.jpg">`, false},
		{"encoded in the content", "https://blog.example.com/uploads/γάτα.jpg", `<img src="/uploads/%ce%b3%ce%ac%cf%84%ce%b1.jpg">`, false},
		{"encoded in the media", "https://blog.example.com/uploads/%CE%B3%CE%AC%CF%84%CE%B1.jpg", `<img src="/uploads/γάτα-300x200.jpg">`, false},
		{"other image", src, `<img src="/uploads/2026/big-cat-2.jpg">`, true},
		{"other month", src, `<img src="/uploads/2025/big-cat.jpg">`, true},
		{"dot is not a wildcard", src, `<img src="/uploads/2026/big-catxjpg">`, true},
		{"special characters", "https://blog.example.com/uploads/a+b.jpg", `<img src="/uploads/a+b.jpg">`, false},
		{"same script", "https://img.example.com/file?id=40", `<img src="https://img.example.com/file?id=40">`, false},
		{"same script, escaped", "https://img.example.com/file.php?a=1&b=2", `<img src="https://img.example.com/file.php?a=1&#038;b=2">`, false},
		{"script with another query", "https://img.example.com/file.php?id=40", `<img src="https://img.example.com/file.php?id=99">`, true},
		{"longer name without an extension", "https://img.example.com/photos/1", `<img src="https://img.example.com/photos/10">`, true},
		{"no path", "https://img.example.com", `<img src="/x.png">`, true},
		{"only a link to it", src, `<a href="` + src + `">photo</a>`, true},
		{"link after another image", src, `<img src="/x.png"><a href="` + src + `">photo</a>`, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := withImage(tt.content, &wpMedia{SourceURL: tt.src})
			want := tt.content
			if tt.added {
				want = strings.TrimSpace(`<p><img src="` + html.EscapeString(tt.src) + `" alt=""></p>` + "\n" + tt.content)
			}
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func TestWordPressErrors(t *testing.T) {
	t.Parallel()
	withCategory := func(f *config.Feed) { f.Categories = []string{"a"} }
	tests := []struct {
		name   string
		bodies map[string]string
		change func(*config.Feed)
		want   string
	}{
		{"posts fail", nil, nil, "status 500"},
		{"no API", nil, func(f *config.Feed) { f.Site = f.Site.JoinPath("..") }, "status 404"},
		{"posts are HTML", map[string]string{"posts": "<html></html>"}, nil, "the WordPress API gave no list of posts: invalid character"},
		{"posts are an object", map[string]string{"posts": `{"code":"x"}`}, nil, "the WordPress API gave no list of posts"},
		{"posts are null", map[string]string{"posts": "null"}, nil, "the WordPress API gave no list of posts: null"},
		{"categories fail", map[string]string{"posts": "[]"}, withCategory, "status 500"},
		{"categories are null", map[string]string{"posts": "[]", "categories": "null"}, withCategory, "the WordPress API gave no list of categories"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, cfg := newFake(t, tt.bodies)
			if tt.change != nil {
				tt.change(cfg)
			}
			entries, _, err := wpEntries(t, cfg)
			if err == nil || !strings.Contains(err.Error(), tt.want) || entries != nil {
				t.Errorf("got %v, %v; want an error with %q", entries, err, tt.want)
			}
		})
	}
}

func TestWordPressConcurrentFetches(t *testing.T) {
	t.Parallel()
	fake, cfg := newFake(t, map[string]string{"categories": `[{"id":8,"slug":"a"}]`, "posts": "[" + post(1) + "]"})
	cfg.Categories = []string{"a"}
	logger, _ := testLogger()
	w := newWordPress(cfg, testClient(), logger)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := w.Entries(context.Background()); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if n := len(fake.seen("categories")); n != 1 {
		t.Errorf("%d category lookups, want 1", n)
	}
}

func TestPlainText(t *testing.T) {
	t.Parallel()
	tests := []struct{ name, in, want string }{
		{"plain", "Cats and dogs", "Cats and dogs"},
		{"numeric entities", "Cats &#8211; &#8220;dogs&#8221; &#x2026;", "Cats – “dogs” …"},
		{"named entities", "Cats &amp; dogs&hellip;", "Cats & dogs…"},
		{"tags", `<em class="a">Cats</em> and <STRONG>dogs</STRONG>, H<sub>2</sub>O`, "Cats and dogs, H2O"},
		{"line breaks", "Cats<br>and<BR />big<br/>\n dogs", "Cats and big dogs"},
		{"comments", "Cats <!-- a > b\n-->and<!-- c --> dogs", "Cats and dogs"},
		// Takes hours if the time is not linear.
		{"comments without an end", strings.Repeat("<!--<b>", 1<<17), strings.Repeat("<!--", 1<<17)},
		{"escaped tag is text", "The &lt;em&gt; tag", "The <em> tag"},
		{"unescaped once", "Write &amp;#8211; here", "Write &#8211; here"},
		{"less than", "1 < 2 and 3 > 2", "1 < 2 and 3 > 2"},
		{"space around", " \n&nbsp;<b> Cats </b>\n", "Cats"},
		{"only markup", `<img src="a.png">`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := plainText(tt.in); got != tt.want {
				t.Errorf("plainText(%.80q) = %.80q, want %.80q", tt.in, got, tt.want)
			}
		})
	}
}
