// Command wfalerts reports what changed in a Wayfare run history.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/Wayfare-labs/wayfare-alerts/internal/atom"
	"github.com/Wayfare-labs/wayfare-alerts/internal/cursor"
	"github.com/Wayfare-labs/wayfare-alerts/rules"
	"github.com/Wayfare-labs/wayfare/runstore"
)

const usage = `usage:
  wfalerts replay -data DIR [-json]              every alert in the history
  wfalerts run    -data DIR -state FILE [-json]  only what is new since last time
  wfalerts feed   -data DIR                      the newest changes as an Atom feed
`

func main() {
	if err := cli(os.Args[1:], os.Stdout, os.Stderr, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, "wfalerts:", err)
		os.Exit(1)
	}
}

func cli(args []string, stdout, stderr io.Writer, now time.Time) error {
	if len(args) == 0 || !slices.Contains([]string{"replay", "run", "feed"}, args[0]) {
		return fmt.Errorf("expected replay, run or feed\n%s", usage)
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(stderr)
	data := flags.String("data", "", "directory of run-history files")
	state := flags.String("state", "", "file that remembers what was reported")
	asJSON := flags.Bool("json", false, "one JSON object per line")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	switch {
	case flags.NArg() > 0:
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	case *data == "":
		return fmt.Errorf("-data is required")
	case args[0] == "run" && *state == "":
		return fmt.Errorf("run needs -state")
	case args[0] != "run" && *state != "":
		return fmt.Errorf("%s does not use -state", args[0])
	case args[0] == "feed" && *asJSON:
		return fmt.Errorf("feed is always Atom; use replay for JSON")
	}

	histories, err := load(*data)
	if err != nil {
		return err
	}
	if args[0] == "feed" {
		return writeFeed(histories, stdout)
	}
	out := &printer{w: stdout, json: *asJSON}
	if args[0] == "replay" {
		for _, h := range histories {
			events, unknown := rules.Pairs(h)
			out.events(events)
			out.undetermined(unknown)
		}
		return out.err
	}
	return runNew(histories, *state, out, stderr, now)
}

// load reads and verifies every corridor. The store would create a missing
// directory, and a mistyped path would then look like a quiet day.
func load(dir string) ([][]*runstore.Record, error) {
	if info, err := os.Stat(dir); err != nil {
		return nil, err
	} else if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", dir)
	}
	store, err := runstore.Open(dir) // verifies every hash chain
	if err != nil {
		return nil, err
	}
	ctx := context.Background()
	corridors, err := store.Corridors(ctx)
	if err != nil {
		return nil, err
	}
	if len(corridors) == 0 {
		return nil, fmt.Errorf("%s holds no run history", dir)
	}
	var out [][]*runstore.Record
	for _, c := range corridors {
		records, err := store.All(ctx, c)
		if err != nil {
			return nil, err
		}
		out = append(out, records)
	}
	return out, nil
}

// writeFeed leaves Silence out: it depends on when it is asked, and the feed must
// not.
func writeFeed(histories [][]*runstore.Record, w io.Writer) error {
	var events []rules.Event
	started := histories[0][0].RecordedAt
	for _, h := range histories {
		if h[0].RecordedAt.Before(started) {
			started = h[0].RecordedAt
		}
		changes, _ := rules.Pairs(h)
		events = append(events, changes...)
	}
	return atom.Write(w, events, started, detail)
}

// runNew reports what happened after each corridor's mark. Marks are saved only
// after everything was written, so a crash repeats an alert and never loses one.
func runNew(histories [][]*runstore.Record, path string, out *printer, stderr io.Writer, now time.Time) error {
	marks, err := cursor.Load(path)
	if err != nil {
		return err
	}
	// Every history is checked before anything is printed, since a line that was
	// already read cannot be taken back.
	if err := usable(histories, marks); err != nil {
		return err
	}
	for _, h := range histories {
		runs := runstore.EffectiveRecords(h)
		tip := runs[len(runs)-1]
		mark, seen := marks[tip.Corridor]
		if seen {
			events, unknown := rules.Pairs(h)
			out.events(after(events, mark.Seq, func(e rules.Event) int64 { return e.ToSeq }))
			out.undetermined(after(unknown, mark.Seq, func(u rules.Undetermined) int64 { return u.ToSeq }))
		} else {
			fmt.Fprintf(stderr, "wfalerts: %s: starting from run %d; earlier runs are not reported (see replay)\n",
				tip.Corridor, tip.Seq)
		}
		quiet := rules.Quiet(h, now)
		if quiet != nil && !(seen && mark.Quiet && mark.Seq == tip.Seq) {
			out.events([]rules.Event{*quiet})
		}
		marks[tip.Corridor] = cursor.Mark{Seq: tip.Seq, RecordedAt: tip.RecordedAt, Quiet: quiet != nil}
	}
	if out.err != nil {
		return out.err
	}
	return cursor.Save(path, marks)
}

// usable reports the first reason these histories cannot follow on from marks.
func usable(histories [][]*runstore.Record, marks cursor.Marks) error {
	present := map[string]bool{}
	for _, h := range histories {
		corridor := h[0].Corridor
		present[corridor] = true
		runs := runstore.EffectiveRecords(h)
		if len(runs) == 0 {
			return fmt.Errorf("%s holds corrections and no runs", corridor)
		}
		if mark, seen := marks[corridor]; seen {
			if err := sameHistory(runs, mark); err != nil {
				return err
			}
		}
	}
	for _, corridor := range slices.Sorted(maps.Keys(marks)) {
		if !present[corridor] {
			return fmt.Errorf("%s was being watched and its history is gone. If that is intended, "+
				"remove %s from the state file", corridor, corridor)
		}
	}
	return nil
}

// sameHistory refuses a history that does not contain the run the mark was made
// at. Without it, whatever happened next cannot be reported.
func sameHistory(runs []*runstore.Record, mark cursor.Mark) error {
	corridor := runs[0].Corridor
	for _, r := range runs {
		if r.Seq != mark.Seq {
			continue
		}
		if !r.RecordedAt.Equal(mark.RecordedAt) {
			return fmt.Errorf("%s run %d is not the run that was reported before; is this the same history?",
				corridor, mark.Seq)
		}
		return nil
	}
	if runs[0].Seq > mark.Seq {
		return fmt.Errorf("%s now starts at run %d, but reporting stopped at run %d. The runs between were "+
			"removed before they were looked at. Use replay to see what is left, then remove %s from the state file",
			corridor, runs[0].Seq, mark.Seq, corridor)
	}
	return fmt.Errorf("%s has no run %d, which was already reported; is this the same history?", corridor, mark.Seq)
}

func after[T any](items []T, seq int64, at func(T) int64) []T {
	var out []T
	for _, item := range items {
		if at(item) > seq {
			out = append(out, item)
		}
	}
	return out
}

type printer struct {
	w    io.Writer
	json bool
	err  error
}

func (p *printer) line(kind string, value any, text string) {
	if p.err != nil {
		return
	}
	if !p.json {
		_, p.err = fmt.Fprintln(p.w, text)
		return
	}
	var raw []byte
	if raw, p.err = json.Marshal(map[string]any{"kind": kind, kind: value}); p.err == nil {
		_, p.err = fmt.Fprintln(p.w, string(raw))
	}
}

func (p *printer) events(events []rules.Event) {
	for _, e := range events {
		p.line("alert", e, describe(e))
	}
}

func (p *printer) undetermined(items []rules.Undetermined) {
	for _, u := range items {
		p.line("undetermined", u, fmt.Sprintf("%-10s %s %s run %d: %s", "UNKNOWN", u.Rule, u.Corridor, u.ToSeq, u.Reason))
	}
}

func describe(e rules.Event) string {
	stamp := func(t time.Time) string { return t.UTC().Format("2006-01-02 15:04") }
	if e.Rule == rules.Silence {
		return fmt.Sprintf("%-10s %s %s: no new run since run %d at %s; the reason is not known",
			"ALERT", e.Rule, e.Corridor, e.FromSeq, stamp(e.FromAt))
	}
	text := fmt.Sprintf("%-10s %s %s %s: %s -> %s", "ALERT", e.Rule, e.Corridor, stamp(e.ToAt), e.Before, e.After)
	if e.Subject != "" {
		text += " for " + e.Subject
	}
	if cause := causes[e.Cause]; cause != "" {
		text += " (" + cause + ")"
	}
	if gap := e.Gap(); gap > 0 {
		text += fmt.Sprintf(". It happened at some point in the %s between two runs", span(gap))
	}
	return text
}

var causes = map[string]string{
	"corridor":  "the corridor's own move was enough to cause this",
	"benchmark": "the benchmark's move alone was enough to cause this",
	"both":      "both the corridor and the benchmark moved",
	"unknown":   "what moved is not known",
}

var meanings = map[rules.Rule]string{
	rules.Integrity:      "The structure of the corridor changed.",
	rules.Verdict:        "The cost of the smallest size measured moved to another band.",
	rules.Recommendation: "A route worth taking appeared or disappeared.",
	rules.Reference:      "The two exchange-rate feeds stopped agreeing.",
	rules.Check:          "A critical check of the asset's issuer started failing.",
}

// detail is the body of a feed entry. The title already says what changed.
func detail(e rules.Event) string {
	text := meanings[e.Rule]
	if cause := causes[e.Cause]; cause != "" {
		text += " " + strings.ToUpper(cause[:1]) + cause[1:] + "."
	}
	text += fmt.Sprintf(" Seen between run %d and run %d", e.FromSeq, e.ToSeq)
	if gap := e.Gap(); gap > 0 {
		text += fmt.Sprintf(", which are %s apart. When it happened in between is not known", span(gap))
	}
	return text + "."
}

// span is a rough length of time, for people.
func span(d time.Duration) string {
	if hours := d.Hours(); hours < 48 {
		return fmt.Sprintf("%.0f hours", hours)
	}
	return fmt.Sprintf("%.0f days", d.Hours()/24)
}
