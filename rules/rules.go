// Package rules decides whether a corridor changed between two recorded runs.
//
// The rules are the core's docs/spike-alerting-semantics.md. An alert compares
// two consecutive runs of one corridor. Something that could not be determined
// on either side is never an alert, and is reported as undetermined instead, so
// that silence is not mistaken for "nothing happened".
package rules

import (
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/Wayfare-labs/wayfare/checks"
	"github.com/Wayfare-labs/wayfare/refrate"
	"github.com/Wayfare-labs/wayfare/route"
	"github.com/Wayfare-labs/wayfare/runstore"
)

// Rule is an identifier from the core's catalogue.
type Rule string

const (
	Integrity      Rule = "C1" // the corridor's structure changed
	Verdict        Rule = "C2" // the cost of the smallest size crossed a band
	Recommendation Rule = "C3" // a route worth taking appeared or vanished
	Reference      Rule = "O1" // the two rate feeds stopped agreeing
	Check          Rule = "O2" // a critical counterparty check started failing
	Silence        Rule = "O3" // no new run was recorded
)

// Audience is who an alert is for.
func (r Rule) Audience() string {
	if strings.HasPrefix(string(r), "C") {
		return "consumer"
	}
	return "operator"
}

// Event is one change. From and To are runs, by sequence number.
type Event struct {
	Rule     Rule      `json:"rule"`
	Audience string    `json:"audience"`
	Corridor string    `json:"corridor"`
	FromSeq  int64     `json:"from_seq"`
	ToSeq    int64     `json:"to_seq"`
	FromAt   time.Time `json:"from_at"`
	ToAt     time.Time `json:"to_at"`
	Before   string    `json:"before"`
	After    string    `json:"after"`
	// Item is which thing changed, where a rule watches several: a check's id, or
	// "integrity" or "depends-on" for a corridor's structure.
	Item string `json:"item,omitempty"`
	// Subject is what a check is about. Empty for other rules.
	Subject string `json:"subject,omitempty"`
	// Cause says what moved a verdict: corridor, benchmark, both or unknown.
	Cause string `json:"cause,omitempty"`
}

// Gap is the time between the two runs, when it is more than two sweeps. The
// change happened somewhere inside it, and nothing recorded says when. It is zero
// for runs that followed on normally, and for Silence, which is about one run.
func (e Event) Gap() time.Duration {
	if gap := e.ToAt.Sub(e.FromAt); e.Rule != Silence && gap > 2*Cadence {
		return gap
	}
	return 0
}

// Undetermined is a rule that could not be applied to a pair of runs.
type Undetermined struct {
	Rule     Rule   `json:"rule"`
	Corridor string `json:"corridor"`
	ToSeq    int64  `json:"to_seq"`
	Reason   string `json:"reason"`
}

// Pairs applies every rule but Silence to each pair of consecutive runs, oldest
// first. Records are whole chains: corrections are applied to them first, so a
// figure that was later retracted raises nothing.
func Pairs(records []*runstore.Record) ([]Event, []Undetermined) {
	runs := runstore.EffectiveRecords(records)
	var events []Event
	var unknown []Undetermined
	for i := 1; i < len(runs); i++ {
		p := pair{prev: runs[i-1], curr: runs[i]}
		for _, rule := range []func(*pair){
			(*pair).integrity, (*pair).verdict, (*pair).recommendation,
			(*pair).reference, (*pair).checks,
		} {
			rule(&p)
		}
		events = append(events, p.events...)
		unknown = append(unknown, p.unknown...)
	}
	return events, unknown
}

type pair struct {
	prev, curr *runstore.Record
	events     []Event
	unknown    []Undetermined
}

func (p *pair) changed(rule Rule, before, after string) *Event {
	p.events = append(p.events, Event{
		Rule: rule, Audience: rule.Audience(), Corridor: p.curr.Corridor,
		FromSeq: p.prev.Seq, ToSeq: p.curr.Seq,
		FromAt: p.prev.RecordedAt, ToAt: p.curr.RecordedAt,
		Before: before, After: after,
	})
	return &p.events[len(p.events)-1]
}

func (p *pair) cannotTell(rule Rule, reason string) {
	p.unknown = append(p.unknown, Undetermined{rule, p.curr.Corridor, p.curr.Seq, reason})
}

const unknownIntegrity = "UNKNOWN"

func (p *pair) structureKnown() bool {
	return p.prev.Integrity != unknownIntegrity && p.curr.Integrity != unknownIntegrity
}

func (p *pair) integrity() {
	if !p.structureKnown() {
		p.cannotTell(Integrity, "integrity is UNKNOWN in one of the runs")
		return
	}
	// The detector applies corrections itself, and would drop a run that has
	// already been corrected as if it were the correction.
	prev, curr := *p.prev, *p.curr
	prev.Correction, curr.Correction = nil, nil
	for _, t := range runstore.TransitionsFromRecords([]*runstore.Record{&prev, &curr}) {
		if t.TransitionType == runstore.TransitionDependsOnChanged {
			p.changed(Integrity, dependsOn(t.PreviousDependsOn), dependsOn(t.CurrentDependsOn)).Item = "depends-on"
			continue
		}
		p.changed(Integrity, t.PreviousIntegrity, t.CurrentIntegrity).Item = "integrity"
	}
}

func dependsOn(assets []string) string {
	return "depends on " + strings.Join(assets, ", ")
}

func (p *pair) verdict() {
	before, reason := floor(p.prev)
	if reason == "" {
		var after *runstore.Rung
		if after, reason = floor(p.curr); reason == "" {
			if before.Verdict != after.Verdict {
				p.changed(Verdict, before.Verdict, after.Verdict).Cause = p.cause(before, after)
			}
			return
		}
	}
	p.cannotTell(Verdict, reason)
}

// floor is the graded result for a run's smallest priced size.
func floor(r *runstore.Record) (*runstore.Rung, string) {
	switch {
	case !r.Reference.Scorable():
		return nil, fmt.Sprintf("run %d was not scored against a rate", r.Seq)
	case !runstore.Measurable(r):
		return nil, fmt.Sprintf("run %d priced nothing", r.Seq)
	}
	for i := range r.Rungs {
		rung := &r.Rungs[i]
		if rung.Priced && rung.SendAmount == r.FloorSize {
			if rung.Verdict == "" || rung.Verdict == "UNKNOWN" {
				break
			}
			return rung, ""
		}
	}
	return nil, fmt.Sprintf("run %d has no graded result for its floor size", r.Seq)
}

// cause separates a corridor that got dearer from a benchmark that moved under
// it: would the band have changed had the benchmark, or the corridor, stood
// still?
func (p *pair) cause(before, after *runstore.Rung) string {
	const unknown = "unknown"
	oldRate, err1 := decimal.NewFromString(before.EffectiveRate)
	newRate, err2 := decimal.NewFromString(after.EffectiveRate)
	oldMid, err3 := decimal.NewFromString(p.prev.Reference.Mid)
	newMid, err4 := decimal.NewFromString(p.curr.Reference.Mid)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil ||
		!oldMid.IsPositive() || !newMid.IsPositive() {
		return unknown
	}
	// If the stored verdicts cannot be reproduced, neither can the reason they
	// differ.
	if band(oldRate, oldMid) != before.Verdict || band(newRate, newMid) != after.Verdict {
		return unknown
	}
	corridorAlone := band(newRate, oldMid) != before.Verdict
	benchmarkAlone := band(oldRate, newMid) != before.Verdict
	switch {
	case corridorAlone && !benchmarkAlone:
		return "corridor"
	case benchmarkAlone && !corridorAlone:
		return "benchmark"
	default:
		return "both"
	}
}

// band grades a rate against a mid with the core's thresholds.
func band(rate, mid decimal.Decimal) string {
	loss := mid.Sub(rate).Div(mid).Mul(decimal.NewFromInt(100))
	switch {
	case loss.LessThanOrEqual(route.ThresholdGood):
		return route.VerdictGood.String()
	case loss.LessThanOrEqual(route.ThresholdFair):
		return route.VerdictFair.String()
	case loss.LessThanOrEqual(route.ThresholdPoor):
		return route.VerdictPoor.String()
	}
	return route.VerdictUnusable.String()
}

func (p *pair) recommendation() {
	if !p.structureKnown() {
		p.cannotTell(Recommendation, "integrity is UNKNOWN in one of the runs")
		return
	}
	for _, r := range []*runstore.Record{p.prev, p.curr} {
		if !r.Reference.Scorable() {
			p.cannotTell(Recommendation, fmt.Sprintf("run %d was not scored against a rate", r.Seq))
			return
		}
	}
	before, after := p.prev.Recommended != nil, p.curr.Recommended != nil
	if before != after {
		p.changed(Recommendation, recommended(before), recommended(after))
	}
}

func recommended(yes bool) string {
	if yes {
		return "a route is recommended"
	}
	return "no route is recommended"
}

func (p *pair) reference() {
	before, after := agreement(p.prev.Reference), agreement(p.curr.Reference)
	if before == "" || after == "" {
		p.cannotTell(Reference, "a run does not record two comparable rates")
		return
	}
	if before != after && (after == malfunction || after == stale && before != malfunction) {
		p.changed(Reference, before, after)
	}
}

const (
	malfunction = "MALFUNCTION"
	stale       = "STALE"
)

// agreement is how the two feeds related. "" means that is not known, for
// example because only one answered.
//
// Runs that did not record it have it worked out from what they stored, in the
// order the core's reconcile uses.
func agreement(ref runstore.Reference) string {
	if ref.SecondarySource == "" {
		return ""
	}
	switch ref.Agreement {
	case "AGREE", "DISAGREE", stale, malfunction:
		return ref.Agreement
	case "":
	default:
		return ""
	}
	divergence, err := decimal.NewFromString(ref.DivergencePct)
	if err != nil {
		// The core stores no divergence for equal rates.
		mid, err1 := decimal.NewFromString(ref.Mid)
		other, err2 := decimal.NewFromString(ref.SecondaryMid)
		if ref.DivergencePct != "" || err1 != nil || err2 != nil || !mid.Equal(other) || !mid.IsPositive() {
			return ""
		}
	}
	if divergence.GreaterThan(refrate.DivergenceMalfunction) {
		return malfunction
	}
	a, okA := asOf(ref.AsOf)
	b, okB := asOf(ref.SecondaryAsOf)
	if okA && okB && a.Sub(b).Abs() > refrate.StaleGap {
		return stale
	}
	if divergence.GreaterThan(refrate.DivergenceAgree) {
		return "DISAGREE"
	}
	return "AGREE"
}

func asOf(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339, time.DateOnly} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func (p *pair) checks() {
	type key struct{ id, subject string }
	before := map[key]checks.CheckJSON{}
	for _, c := range p.prev.Checks {
		before[key{c.ID, c.Subject}] = c
	}
	for _, c := range p.curr.Checks {
		if c.Severity != "critical" {
			continue
		}
		old, seen := before[key{c.ID, c.Subject}]
		switch {
		case !seen:
			// Nothing to compare with, so nothing changed.
		case !old.Determined || !c.Determined:
			p.cannotTell(Check, fmt.Sprintf("%s for %s could not be determined in one of the runs", c.ID, c.Subject))
		case old.Passed && !c.Passed:
			e := p.changed(Check, c.ID+" passed", c.ID+" failed")
			e.Item, e.Subject = c.ID, c.Subject
		}
	}
}

// Cadence is how often the core means to measure each corridor.
const Cadence = 6 * time.Hour

// Quiet reports a corridor whose newest run is more than two sweeps old. It says
// only that nothing new was recorded, never why, and never that the corridor has
// no market.
func Quiet(records []*runstore.Record, now time.Time) *Event {
	runs := runstore.EffectiveRecords(records) // a correction is not a new run
	if len(runs) == 0 {
		return nil
	}
	last := runs[len(runs)-1]
	if now.Sub(last.RecordedAt) <= 2*Cadence {
		return nil
	}
	return &Event{
		Rule: Silence, Audience: Silence.Audience(), Corridor: last.Corridor,
		FromSeq: last.Seq, ToSeq: last.Seq, FromAt: last.RecordedAt, ToAt: now.UTC(),
		Before: "runs were being recorded", After: "no new run",
	}
}
