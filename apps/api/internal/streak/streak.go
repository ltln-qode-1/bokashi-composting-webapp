// Package streak is the pure streak engine: account-timezone day buckets over
// an effective-dated zone history, a replay state machine, grace and platform
// outage cover. It does no I/O; store.go loads its inputs.
package streak

import (
	"fmt"
	"sort"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
)

const (
	dayLayout = "2006-01-02"

	// BasisAccountTZ and BasisUTCFallback are the day_basis values.
	BasisAccountTZ   = "account_tz"
	BasisUTCFallback = "utc_fallback"

	// MaxGraceHours bounds streak.graceHours.
	MaxGraceHours = 12

	// maxGapDays bounds the outage-cover scan for one gap.
	maxGapDays = gamification.MaxConsecutiveDays + 1
)

// ZoneChange is one row of account_timezone_change: Timezone applies from the
// start of the EffectiveFrom date (YYYY-MM-DD, in that zone) onwards.
type ZoneChange struct {
	EffectiveFrom string
	Timezone      string
}

// Config is the streak configuration of a rule.
type Config struct {
	GraceHours int
	// PreEquippedToken requests a pre-equipped freeze, which is deferred.
	PreEquippedToken bool
}

// Input is everything Replay needs for one (user, rule).
type Input struct {
	Events  []gamification.Event
	History []ZoneChange
	Outages []gamification.Outage
	Config  Config
	// Initial is the state to continue from; the zero value starts fresh.
	Initial gamification.State
}

// Result is the streak outcome. DayBasis is always set.
type Result struct {
	State    gamification.State
	DayBasis string
}

// ErrPreEquippedToken is returned for the deferred pre_equipped_token freeze.
var ErrPreEquippedToken = fmt.Errorf("streak: pre_equipped_token freezes are not supported")

// zoneInForce returns the location and day basis in force at instant t. The
// latest change whose effective date has begun (midnight of EffectiveFrom in
// its own zone) wins. With no usable change, or an invalid zone name, the
// answer is UTC with the utc_fallback basis.
func zoneInForce(history []ZoneChange, t time.Time) (*time.Location, string) {
	var in *ZoneChange
	var inStart time.Time
	for i := range history {
		h := &history[i]
		loc, err := time.LoadLocation(h.Timezone)
		if err != nil || h.Timezone == "" {
			loc = time.UTC
		}
		d, err := time.Parse(dayLayout, h.EffectiveFrom)
		if err != nil {
			continue
		}
		start := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
		if start.After(t) {
			continue
		}
		if in == nil || start.After(inStart) || (start.Equal(inStart) && h.EffectiveFrom > in.EffectiveFrom) {
			in, inStart = h, start
		}
	}
	if in == nil || in.Timezone == "" {
		return time.UTC, BasisUTCFallback
	}
	loc, err := time.LoadLocation(in.Timezone)
	if err != nil {
		return time.UTC, BasisUTCFallback
	}
	return loc, BasisAccountTZ
}

// zoneOnDate is the zone in force for a whole calendar date: the latest
// change with EffectiveFrom <= date, UTC when none.
func zoneOnDate(history []ZoneChange, date string) *time.Location {
	best := ""
	loc := time.UTC
	for _, h := range history {
		if h.EffectiveFrom > date || h.EffectiveFrom < best {
			continue
		}
		l, err := time.LoadLocation(h.Timezone)
		if err != nil {
			l = time.UTC
		}
		best, loc = h.EffectiveFrom, l
	}
	return loc
}

// dayOf is the local calendar day (YYYY-MM-DD) of t in the zone in force at t,
// with the basis used.
func dayOf(history []ZoneChange, t time.Time) (string, string) {
	loc, basis := zoneInForce(history, t)
	return t.In(loc).Format(dayLayout), basis
}

func parseDay(s string) time.Time {
	d, _ := time.Parse(dayLayout, s)
	return d
}

// dayCovered reports whether the local calendar day overlaps an outage window.
func dayCovered(history []ZoneChange, outages []gamification.Outage, day string) bool {
	if len(outages) == 0 {
		return false
	}
	loc := zoneOnDate(history, day)
	d := parseDay(day)
	start := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
	end := time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, loc)
	for _, o := range outages {
		if o.Start.Before(end) && o.End.After(start) {
			return true
		}
	}
	return false
}

// Replay folds the events into the streak state. Events are ordered by
// (occurred_at, event_id) first, so the result does not depend on input order.
func Replay(in Input) (Result, error) {
	if in.Config.PreEquippedToken {
		return Result{}, ErrPreEquippedToken
	}
	if in.Config.GraceHours < 0 || in.Config.GraceHours > MaxGraceHours {
		return Result{}, fmt.Errorf("streak: graceHours must be 0..%d", MaxGraceHours)
	}
	events := append([]gamification.Event(nil), in.Events...)
	sort.SliceStable(events, func(i, j int) bool {
		if !events[i].OccurredAt.Equal(events[j].OccurredAt) {
			return events[i].OccurredAt.Before(events[j].OccurredAt)
		}
		return events[i].EventID < events[j].EventID
	})

	st := in.Initial
	basis := BasisUTCFallback
	if len(in.History) > 0 {
		basis = BasisAccountTZ
	}
	for _, ev := range events {
		var b string
		st, b = apply(st, ev.OccurredAt, in)
		if b != "" {
			basis = b
		}
	}
	return Result{State: st, DayBasis: basis}, nil
}

// apply advances the state by one event. The returned basis is empty when the
// event changed nothing.
func apply(st gamification.State, at time.Time, in Input) (gamification.State, string) {
	day, basis := dayOf(in.History, at)

	// Grace: an event in the first graceHours of a local day may still close
	// the day before, but only when that day is exactly the one after lastDay.
	if g := in.Config.GraceHours; g > 0 && st.LastDay != "" {
		gday, gbasis := dayOf(in.History, at.Add(-time.Duration(g)*time.Hour))
		if gday != day && parseDay(gday).Sub(parseDay(st.LastDay)) == 24*time.Hour {
			day, basis = gday, gbasis
		}
	}

	if dayCovered(in.History, in.Outages, day) {
		return st, ""
	}
	if st.LastDay == "" {
		st.Run, st.RunStart, st.LastDay = 1, day, day
		return st, basis
	}
	last := parseDay(st.LastDay)
	cur := parseDay(day)
	gap := int(cur.Sub(last).Hours() / 24)
	switch {
	case gap <= 0:
		return st, ""
	case gap == 1 || (gap <= maxGapDays && gapCovered(in, last, gap)):
		st.Run++
	default:
		st.Run, st.RunStart = 1, day
	}
	st.LastDay = day
	return st, basis
}

// gapCovered reports whether every missed day strictly between last and the
// event day overlaps an outage.
func gapCovered(in Input, last time.Time, gap int) bool {
	for i := 1; i < gap; i++ {
		if !dayCovered(in.History, in.Outages, last.AddDate(0, 0, i).Format(dayLayout)) {
			return false
		}
	}
	return true
}

// LocalDay is the local calendar day (YYYY-MM-DD) of t under an account's zone
// history, and the day basis used (account_tz or utc_fallback).
func LocalDay(history []ZoneChange, t time.Time) (string, string) {
	return dayOf(history, t)
}
