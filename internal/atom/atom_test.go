package atom

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Wayfare-labs/wayfare-alerts/rules"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func event(rule rules.Rule, seq int64) rules.Event {
	return rules.Event{Rule: rule, Corridor: "TEST-A", FromSeq: seq - 1, ToSeq: seq,
		ToAt: t0.Add(time.Duration(seq) * time.Hour), Before: "GOOD", After: "POOR"}
}

func write(t *testing.T, events ...rules.Event) (string, feed) {
	t.Helper()
	var b bytes.Buffer
	if err := Write(&b, events, t0, func(e rules.Event) string { return "<b> & " + e.After }); err != nil {
		t.Fatal(err)
	}
	var parsed feed
	if err := xml.Unmarshal(b.Bytes(), &parsed); err != nil {
		t.Fatalf("not well formed: %v\n%s", err, b.String())
	}
	return b.String(), parsed
}

func TestAReaderCanTellEveryAlertApart(t *testing.T) {
	check := event(rules.Check, 4)
	check.Subject = "issuer:TEST"
	other := check
	other.Subject = "issuer:OTHER"
	// The structure and what it depends on can change in the same run.
	_, f := write(t, event(rules.Integrity, 4), event(rules.Integrity, 4), event(rules.Verdict, 4), check, other)
	ids := map[string]bool{}
	for _, e := range f.Entries {
		ids[e.ID] = true
	}
	if len(ids) != 5 {
		t.Fatalf("%d different ids for 5 alerts: %v", len(ids), ids)
	}
}

// A reader shows an entry again when its id changes, so an id must not depend on
// what came before or after.
func TestAnIDSurvivesMoreHistory(t *testing.T) {
	_, before := write(t, event(rules.Verdict, 4))
	_, after := write(t, event(rules.Verdict, 3), event(rules.Verdict, 4), event(rules.Verdict, 5))
	if want, got := before.Entries[0].ID, after.Entries[1].ID; got != want {
		t.Fatalf("id became %s, was %s", got, want)
	}
	if want := "tag:wayfare-labs.github.io,2026:alerts/TEST-A/C2/4"; before.Entries[0].ID != want {
		t.Fatalf("id is %s, want %s: changing it repeats every old alert", before.Entries[0].ID, want)
	}
}

func TestNewestFirstAndNoLongerThanTheLimit(t *testing.T) {
	var events []rules.Event
	for i := range int64(Limit + 20) {
		events = append(events, event(rules.Verdict, i+1))
	}
	_, f := write(t, events...)
	if len(f.Entries) != Limit || !strings.HasSuffix(f.Entries[0].ID, fmt.Sprint("/", Limit+20)) {
		t.Fatalf("%d entries, first %s", len(f.Entries), f.Entries[0].ID)
	}
	if f.Updated != f.Entries[0].Updated {
		t.Errorf("feed updated %s, newest entry %s", f.Updated, f.Entries[0].Updated)
	}
}

func TestTextIsEscapedAndAnEmptyFeedIsValid(t *testing.T) {
	raw, f := write(t, event(rules.Verdict, 1))
	if strings.Contains(raw, "<b>") || f.Entries[0].Content != "<b> & POOR" {
		t.Errorf("content was not escaped: %s", raw)
	}
	_, empty := write(t)
	if empty.ID == "" || empty.Title == "" || empty.Updated != "2026-01-01T00:00:00Z" || empty.Author == "" {
		t.Errorf("a feed needs an id, title, date and author even when empty: %+v", empty)
	}
}
