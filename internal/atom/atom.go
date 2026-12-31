// Package atom writes alerts as an Atom feed (RFC 4287).
//
// The feed depends only on the alerts it is given. It holds no clock reading, so
// anyone with the same run history gets the same bytes.
package atom

import (
	"cmp"
	"encoding/xml"
	"fmt"
	"io"
	"net/url"
	"slices"
	"time"

	"github.com/Wayfare-labs/wayfare-alerts/rules"
)

const (
	home = "https://github.com/Wayfare-labs/wayfare-alerts"
	// Tag URIs (RFC 4151) are names, not addresses. They must never change once
	// published, or readers show every old alert again as new.
	tag = "tag:wayfare-labs.github.io,2026:alerts/"
	// Limit keeps the file small. Readers keep what they already fetched.
	Limit = 100
)

type feed struct {
	XMLName  xml.Name `xml:"http://www.w3.org/2005/Atom feed"`
	ID       string   `xml:"id"`
	Title    string   `xml:"title"`
	Subtitle string   `xml:"subtitle"`
	Updated  string   `xml:"updated"`
	Author   string   `xml:"author>name"`
	Link     link     `xml:"link"`
	Entries  []entry  `xml:"entry"`
}

type link struct {
	Rel  string `xml:"rel,attr"`
	Href string `xml:"href,attr"`
}

type entry struct {
	ID       string   `xml:"id"`
	Title    string   `xml:"title"`
	Updated  string   `xml:"updated"`
	Category category `xml:"category"`
	Content  string   `xml:"content"`
}

type category struct {
	Term string `xml:"term,attr"`
}

// Write writes the newest alerts, newest first. started is when the history
// begins, and dates the feed until there is a first alert.
func Write(w io.Writer, events []rules.Event, started time.Time, detail func(rules.Event) string) error {
	out := feed{
		ID:       tag + "feed",
		Title:    "Wayfare corridor alerts",
		Subtitle: "Changes in measured Stellar payment corridors. Past observations, not advice or a price feed.",
		Updated:  stamp(started),
		Author:   "wayfare-alerts",
		Link:     link{Rel: "alternate", Href: home},
	}
	for _, e := range events {
		id := fmt.Sprintf("%s%s/%s/%d", tag, e.Corridor, e.Rule, e.ToSeq)
		// Built from the alert alone. A number for repeats would move to another
		// alert if a correction removed the first.
		for _, part := range []string{e.Item, e.Subject} {
			if part != "" {
				id += "/" + url.PathEscape(part)
			}
		}
		out.Entries = append(out.Entries, entry{
			ID:       id,
			Title:    title(e),
			Updated:  stamp(e.ToAt),
			Category: category{Term: string(e.Rule)},
			Content:  detail(e),
		})
	}
	slices.SortStableFunc(out.Entries, func(a, b entry) int {
		// UTC stamps of one length sort as text.
		return cmp.Or(cmp.Compare(b.Updated, a.Updated), cmp.Compare(a.ID, b.ID))
	})
	if len(out.Entries) > Limit {
		out.Entries = out.Entries[:Limit]
	}
	if len(out.Entries) > 0 {
		out.Updated = out.Entries[0].Updated
	}
	if _, err := io.WriteString(w, xml.Header); err != nil {
		return err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(out); err != nil {
		return err
	}
	_, err := io.WriteString(w, "\n")
	return err
}

func title(e rules.Event) string {
	text := fmt.Sprintf("%s: %s -> %s", e.Corridor, e.Before, e.After)
	if e.Subject != "" {
		text += " for " + e.Subject
	}
	return text
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }
