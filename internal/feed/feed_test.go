package feed

import (
	"bytes"
	"encoding/xml"
	"testing"
	"time"
)

func atom(t *testing.T, f *Feed) string {
	t.Helper()
	b, err := f.Atom()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAtom(t *testing.T) {
	t.Parallel()
	athens := time.FixedZone("", 2*60*60)
	f := &Feed{
		ID:    "https://news.example.com/#example",
		Title: "Example & Sons",
		Link:  "https://news.example.com/",
		Entries: []Entry{
			{
				ID:        "https://news.example.com/?p=1&x=2",
				Title:     Text{Value: "Cats &amp; <em>dogs</em>", HTML: true},
				Link:      "https://news.example.com/cats/",
				Published: time.Date(2026, 5, 4, 1, 30, 0, 0, athens),
				Updated:   time.Date(2026, 5, 4, 12, 0, 0, 5, time.UTC),
				Summary:   Text{Value: "<p>Short</p>", HTML: true},
				Content:   Text{Value: "<p>Long</p>", HTML: true},
			},
			{
				ID:        "https://news.example.com/plain",
				Title:     Text{Value: "1 < 2 & \x01 done"},
				Link:      "https://news.example.com/plain",
				Published: time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC),
				Updated:   time.Date(2026, 5, 5, 0, 0, 0, 0, time.UTC),
			},
		},
	}
	want := `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <id>https://news.example.com/#example</id>
  <title>Example &amp; Sons</title>
  <updated>2026-05-05T00:00:00Z</updated>
  <author>
    <name>Example &amp; Sons</name>
  </author>
  <link rel="alternate" href="https://news.example.com/"></link>
  <generator>any2rss</generator>
  <entry>
    <id>https://news.example.com/?p=1&amp;x=2</id>
    <title type="html">Cats &amp;amp; &lt;em&gt;dogs&lt;/em&gt;</title>
    <link rel="alternate" href="https://news.example.com/cats/"></link>
    <published>2026-05-03T23:30:00Z</published>
    <updated>2026-05-04T12:00:00Z</updated>
    <summary type="html">&lt;p&gt;Short&lt;/p&gt;</summary>
    <content type="html">&lt;p&gt;Long&lt;/p&gt;</content>
  </entry>
  <entry>
    <id>https://news.example.com/plain</id>
    <title type="text">1 &lt; 2 &amp; ` + "\uFFFD" + ` done</title>
    <link rel="alternate" href="https://news.example.com/plain"></link>
    <published>2026-05-05T00:00:00Z</published>
    <updated>2026-05-05T00:00:00Z</updated>
  </entry>
</feed>
`
	got := atom(t, f)
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if again := atom(t, f); again != got {
		t.Error("the same feed gave different bytes")
	}
}

func TestAtomUpdated(t *testing.T) {
	t.Parallel()
	at := func(year int) Entry { return Entry{Updated: time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC)} }
	tests := []struct {
		name    string
		entries []Entry
		want    string
	}{
		{"no entries", nil, "1970-01-01T00:00:00Z"},
		{"newest first", []Entry{at(2026), at(2025)}, "2026-01-01T00:00:00Z"},
		{"newest last", []Entry{at(2025), at(2026)}, "2026-01-01T00:00:00Z"},
		{"older than the constant", []Entry{at(1960), at(1965)}, "1965-01-01T00:00:00Z"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var got struct {
				Updated string `xml:"updated"`
			}
			body := atom(t, &Feed{Entries: tt.entries})
			if err := xml.NewDecoder(bytes.NewBufferString(body)).Decode(&got); err != nil {
				t.Fatal(err)
			}
			if got.Updated != tt.want {
				t.Errorf("updated = %s, want %s", got.Updated, tt.want)
			}
		})
	}
}
