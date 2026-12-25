package rules

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/Wayfare-labs/wayfare/checks"
	"github.com/Wayfare-labs/wayfare/runstore"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// run is an invented record: a mid of 100 and one size sent at the given rate,
// graded the way the core grades it.
func run(seq int64, rate string, edits ...func(*runstore.Record)) *runstore.Record {
	verdict := band(decimal.RequireFromString(rate), decimal.NewFromInt(100))
	r := &runstore.Record{
		Seq: seq, Corridor: "TEST-A", Integrity: "DIRECT",
		RecordedAt: t0.Add(time.Duration(seq) * Cadence),
		Reference: runstore.Reference{
			Mid: "100", Source: "feed-a", AsOf: "2026-01-01", ScoredAgainst: "feed-a",
			SecondaryMid: "100", SecondarySource: "feed-b", SecondaryAsOf: "2026-01-01",
			DivergencePct: "0",
		},
		FloorSize:    "10",
		FloorLossPct: "0",
		Rungs: []runstore.Rung{{
			SendAmount: "10", Priced: true, EffectiveRate: rate, Verdict: verdict,
		}},
	}
	if verdict != "UNUSABLE" {
		r.Recommended = &r.Rungs[0]
	}
	for _, edit := range edits {
		edit(r)
	}
	return r
}

func mid(v string) func(*runstore.Record) {
	return func(r *runstore.Record) {
		r.Reference.Mid = v
		r.Rungs[0].Verdict = band(
			decimal.RequireFromString(r.Rungs[0].EffectiveRate), decimal.RequireFromString(v))
	}
}

func integrity(v string, on ...string) func(*runstore.Record) {
	return func(r *runstore.Record) { r.Integrity, r.DependsOn = v, on }
}

func unscored(r *runstore.Record) { r.Reference.ScoredAgainst = "" }

func diverged(pct string) func(*runstore.Record) {
	return func(r *runstore.Record) { r.Reference.DivergencePct = pct }
}

// largerSize puts a second, bigger size ahead of the smallest one.
func largerSize(verdict string) func(*runstore.Record) {
	return func(r *runstore.Record) {
		big := runstore.Rung{SendAmount: "1000", Priced: true, EffectiveRate: "99", Verdict: verdict}
		r.Rungs = append([]runstore.Rung{big}, r.Rungs...)
	}
}

func check(determined, passed bool, severity string) func(*runstore.Record) {
	return func(r *runstore.Record) {
		r.Checks = append(r.Checks, checks.CheckJSON{
			ID: "sep10", Subject: "anchor.example", Severity: severity,
			Determined: determined, Passed: passed,
		})
	}
}

func summary(events []Event) []string {
	out := []string{}
	for _, e := range events {
		s := string(e.Rule) + " " + e.Before + " > " + e.After
		if e.Cause != "" {
			s += " (" + e.Cause + ")"
		}
		out = append(out, s)
	}
	return out
}

func TestPairs(t *testing.T) {
	noMarket := func(r *runstore.Record) {
		r.Integrity, r.Recommended = "NO-MARKET", nil
		r.Rungs[0].Priced, r.Rungs[0].EffectiveRate, r.Rungs[0].Verdict = false, "", ""
	}
	tests := []struct {
		name    string
		runs    []*runstore.Record
		want    []string
		unknown []Rule
	}{
		{name: "one run is a measurement, not an event",
			runs: []*runstore.Record{run(1, "50")}},
		{name: "drift inside a band",
			runs: []*runstore.Record{run(1, "96"), run(2, "94")}},
		{name: "the corridor got dearer",
			runs: []*runstore.Record{run(1, "99"), run(2, "95")},
			want: []string{"C2 GOOD > FAIR (corridor)"}},
		{name: "only the benchmark moved",
			runs: []*runstore.Record{run(1, "99"), run(2, "99", mid("105"))},
			want: []string{"C2 GOOD > FAIR (benchmark)"}},
		{name: "neither alone would have crossed the band",
			runs: []*runstore.Record{run(1, "98"), run(2, "97.5", mid("101"))},
			want: []string{"C2 GOOD > FAIR (both)"}},
		{name: "either alone would have crossed the band",
			runs: []*runstore.Record{run(1, "99"), run(2, "95", mid("105"))},
			want: []string{"C2 GOOD > POOR (both)"}},
		{name: "only the smallest size is compared",
			runs: []*runstore.Record{run(1, "99", largerSize("GOOD")), run(2, "99", largerSize("POOR"))}},
		{name: "a verdict that cannot be reproduced has no known cause",
			runs: []*runstore.Record{run(1, "99"), run(2, "99", func(r *runstore.Record) {
				r.Rungs[0].Verdict = "POOR"
			})},
			want: []string{"C2 GOOD > POOR (unknown)"}},
		{name: "a state that persists fires once",
			runs: []*runstore.Record{run(1, "99"), run(2, "50"), run(3, "50"), run(4, "50")},
			want: []string{"C2 GOOD > UNUSABLE (corridor)",
				"C3 a route is recommended > no route is recommended"}},
		{name: "recovery is a change too",
			runs: []*runstore.Record{run(1, "50"), run(2, "99")},
			want: []string{"C2 UNUSABLE > GOOD (corridor)",
				"C3 no route is recommended > a route is recommended"}},
		{name: "the market vanished: structure and route changed, cost is unknown",
			runs: []*runstore.Record{run(1, "99"), run(2, "99", noMarket)},
			want: []string{"C1 DIRECT > NO-MARKET",
				"C3 a route is recommended > no route is recommended"},
			unknown: []Rule{Verdict}},
		{name: "a failed measurement says nothing",
			runs:    []*runstore.Record{run(1, "99"), run(2, "50", integrity("UNKNOWN"), unscored)},
			unknown: []Rule{Integrity, Verdict, Recommendation}},
		{name: "an unscored run has no verdict to compare",
			runs:    []*runstore.Record{run(1, "99"), run(2, "50", unscored)},
			unknown: []Rule{Verdict, Recommendation}},
		{name: "a dependency was swapped",
			runs: []*runstore.Record{
				run(1, "99", integrity("DERIVATIVE", "X", "Y")),
				run(2, "99", integrity("DERIVATIVE", "Y", "Z")),
			},
			want: []string{"C1 depends on X, Y > depends on Y, Z"}},
		{name: "a broken feed is a feed alert, never a corridor alert",
			runs:    []*runstore.Record{run(1, "99"), run(2, "50", diverged("11"))},
			want:    []string{"O1 AGREE > MALFUNCTION"},
			unknown: []Rule{Verdict, Recommendation}},
		{name: "equal rates agree, though no divergence is stored",
			runs: []*runstore.Record{run(1, "99", diverged("")), run(2, "99", diverged("11"))},
			want: []string{"O1 AGREE > MALFUNCTION"}, unknown: []Rule{Verdict, Recommendation}},
		{name: "a missing divergence between different rates is unknown",
			runs: []*runstore.Record{run(1, "99"), run(2, "99", diverged(""), func(r *runstore.Record) {
				r.Reference.SecondaryMid = "104"
			})},
			unknown: []Rule{Reference}},
		{name: "the agreement the run recorded wins over a rounded divergence",
			runs: []*runstore.Record{run(1, "99"), run(2, "99", diverged("10.0000"), func(r *runstore.Record) {
				r.Reference.Agreement, r.Reference.ScoredAgainst = "MALFUNCTION", ""
			})},
			want: []string{"O1 AGREE > MALFUNCTION"}, unknown: []Rule{Verdict, Recommendation}},
		{name: "a feed at exactly the limit is not broken",
			runs: []*runstore.Record{run(1, "99"), run(2, "99", diverged("10"))}},
		{name: "a feed fell behind",
			runs: []*runstore.Record{run(1, "99"), run(2, "99", func(r *runstore.Record) {
				r.Reference.SecondaryAsOf = "2025-12-29"
			})},
			want: []string{"O1 AGREE > STALE"}},
		{name: "a feed that stays broken fires once",
			runs:    []*runstore.Record{run(1, "99"), run(2, "99", diverged("11")), run(3, "99", diverged("12"))},
			want:    []string{"O1 AGREE > MALFUNCTION"},
			unknown: []Rule{Verdict, Recommendation, Verdict, Recommendation}},
		{name: "a broken feed that is now only late got better",
			runs: []*runstore.Record{run(1, "99", diverged("11")), run(2, "99", func(r *runstore.Record) {
				r.Reference.SecondaryAsOf = "2025-12-29"
			})},
			unknown: []Rule{Verdict, Recommendation}},
		{name: "a feed recovering is not an alert",
			runs:    []*runstore.Record{run(1, "99", diverged("11")), run(2, "99")},
			unknown: []Rule{Verdict, Recommendation}},
		{name: "one feed is nothing to compare",
			runs: []*runstore.Record{run(1, "99"), run(2, "99", func(r *runstore.Record) {
				r.Reference.SecondarySource, r.Reference.SecondaryMid = "", ""
				r.Reference.DivergencePct = ""
			})},
			unknown: []Rule{Reference}},
		{name: "a critical check started failing",
			runs: []*runstore.Record{
				run(1, "99", check(true, true, "critical")),
				run(2, "99", check(true, false, "critical")),
			},
			want: []string{"O2 sep10 passed > sep10 failed"}},
		{name: "a check that could not be run did not fail",
			runs: []*runstore.Record{
				run(1, "99", check(true, true, "critical")),
				run(2, "99", check(false, false, "critical")),
			},
			unknown: []Rule{Check}},
		{name: "a check that could not be run last time has nothing to compare with",
			runs: []*runstore.Record{
				run(1, "99", check(false, false, "critical")),
				run(2, "99", check(true, false, "critical")),
			},
			unknown: []Rule{Check}},
		{name: "a check seen failing for the first time did not change",
			runs: []*runstore.Record{run(1, "99"), run(2, "99", check(true, false, "critical"))}},
		{name: "a lesser check is not an alert",
			runs: []*runstore.Record{
				run(1, "99", check(true, true, "warning")),
				run(2, "99", check(true, false, "warning")),
			}},
		{name: "a figure that was retracted raises nothing",
			runs: []*runstore.Record{
				run(1, "99"), run(2, "50"), run(3, "99"),
				run(4, "99", func(r *runstore.Record) {
					r.Correction = &runstore.Correction{TargetSeq: 2, Reason: "invented"}
				}),
			}},
		{name: "a correction can reveal a change",
			runs: []*runstore.Record{
				run(1, "99"), run(2, "99"),
				run(3, "99", integrity("DERIVATIVE", "X"), func(r *runstore.Record) {
					r.Correction = &runstore.Correction{TargetSeq: 2, Reason: "invented"}
				}),
			},
			want: []string{"C1 DIRECT > DERIVATIVE"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			events, unknown := Pairs(tt.runs)
			if got := summary(events); strings.Join(got, "; ") != strings.Join(tt.want, "; ") {
				t.Errorf("events\n got %q\nwant %q", got, tt.want)
			}
			var rules []Rule
			for _, u := range unknown {
				if u.Reason == "" {
					t.Errorf("%s is undetermined without a reason", u.Rule)
				}
				rules = append(rules, u.Rule)
			}
			if !reflect.DeepEqual(rules, tt.unknown) {
				t.Errorf("undetermined %v, want %v", rules, tt.unknown)
			}
		})
	}
}

func TestQuiet(t *testing.T) {
	runs := []*runstore.Record{run(1, "99")}
	last := runs[0].RecordedAt
	if e := Quiet(runs, last.Add(2*Cadence)); e != nil {
		t.Errorf("fired at exactly two sweeps: %+v", e)
	}
	if e := Quiet(runs, last.Add(2*Cadence+time.Second)); e == nil || e.Rule != Silence {
		t.Errorf("got %+v, want a silence alert", e)
	}
	correction := run(2, "99", func(r *runstore.Record) {
		r.Correction = &runstore.Correction{TargetSeq: 1, Reason: "invented"}
	})
	if e := Quiet(append(runs, correction), last.Add(3*Cadence)); e == nil || e.FromSeq != 1 {
		t.Errorf("a correction was taken for a new run: %+v", e)
	}
	if e := Quiet(nil, last); e != nil {
		t.Errorf("a corridor that was never measured cannot go quiet: %+v", e)
	}
}
