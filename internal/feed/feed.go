// Package feed holds the feed that the sources produce and writes it as Atom.
package feed

import (
	"encoding/xml"
	"fmt"
	"time"
)

// Text is plain text, or HTML markup when HTML is set.
type Text struct {
	Value string
	HTML  bool
}

// Feed is a feed independent of its source.
type Feed struct {
	ID      string
	Title   string
	Link    string
	Entries []Entry
}

// Entry is one item of a feed. Summary and Content are left out when empty.
type Entry struct {
	ID        string
	Title     Text
	Link      string
	Published time.Time
	Updated   time.Time
	Summary   Text
	Content   Text
}

// emptyUpdated is the updated date of a feed without entries. It is fixed so
// that the same items always give the same bytes.
var emptyUpdated = time.Unix(0, 0)

type atomFeed struct {
	XMLName   xml.Name    `xml:"http://www.w3.org/2005/Atom feed"`
	ID        string      `xml:"id"`
	Title     string      `xml:"title"`
	Updated   string      `xml:"updated"`
	Author    string      `xml:"author>name"`
	Link      atomLink    `xml:"link"`
	Generator string      `xml:"generator"`
	Entries   []atomEntry `xml:"entry"`
}

type atomEntry struct {
	ID        string    `xml:"id"`
	Title     *atomText `xml:"title"`
	Link      atomLink  `xml:"link"`
	Published string    `xml:"published"`
	Updated   string    `xml:"updated"`
	Summary   *atomText `xml:"summary"`
	Content   *atomText `xml:"content"`
}

type atomLink struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}

type atomText struct {
	Type  string `xml:"type,attr"`
	Value string `xml:",chardata"`
}

// Atom returns f as an Atom 1.0 document. The result depends only on f.
func (f *Feed) Atom() ([]byte, error) {
	doc := atomFeed{
		ID:        f.ID,
		Title:     f.Title,
		Author:    f.Title,
		Link:      alternate(f.Link),
		Generator: "any2rss",
		Entries:   make([]atomEntry, 0, len(f.Entries)),
	}

	updated := emptyUpdated
	for i := range f.Entries {
		e := &f.Entries[i]
		if i == 0 || e.Updated.After(updated) {
			updated = e.Updated
		}
		entry := atomEntry{
			ID:        e.ID,
			Title:     newText(e.Title),
			Link:      alternate(e.Link),
			Published: formatTime(e.Published),
			Updated:   formatTime(e.Updated),
		}
		if e.Summary.Value != "" {
			entry.Summary = newText(e.Summary)
		}
		if e.Content.Value != "" {
			entry.Content = newText(e.Content)
		}
		doc.Entries = append(doc.Entries, entry)
	}
	doc.Updated = formatTime(updated)

	body, err := xml.MarshalIndent(&doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("write atom: %w", err)
	}
	return append([]byte(xml.Header), append(body, '\n')...), nil
}

func alternate(href string) atomLink {
	return atomLink{Rel: "alternate", Href: href}
}

func newText(t Text) *atomText {
	typ := "text"
	if t.HTML {
		typ = "html"
	}
	return &atomText{Type: typ, Value: t.Value}
}

func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
