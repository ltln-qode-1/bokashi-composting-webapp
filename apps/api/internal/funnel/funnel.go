// Package funnel computes the per-cohort-day funnel counts that fill
// funnel_step_daily. The earliest-match chain and the day bucketing are pure;
// Compute only loads the rows (store.ListFunnelEvents) and the zone histories.
package funnel

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/streak"
)

const (
	dayLayout = "2006-01-02"

	// HorizonDays is how long after entry a later step still counts: entry +
	// 14 days plus one day, the upper bound being exclusive.
	HorizonDays = 15

	// maxZoneOffset pads the UTC query window so that local-day filtering in
	// Go never loses a user whose entry sits near the window edge.
	maxZoneOffset = 24 * time.Hour
)

// Step is one funnel step: an event name and a feature target. An empty
// FeatureTarget matches events without one.
type Step struct {
	EventName     string
	FeatureTarget string
}

// Event is one matching event of a user. StepIndex is the funnel step it
// matches (0-based).
type Event struct {
	UserID    string
	StepIndex int
	At        time.Time
}

// StepCount is the funnel_step_daily payload for one cohort day and step.
// Step 0 is the entry itself, so Entered equals Completed there; for k >= 1
// Entered is the users that reached step k-1 and Completed those reaching k.
type StepCount struct {
	CohortDay string
	StepIndex int
	Entered   int
	Completed int
}

// Reach returns, per step, the earliest time the user matched it, following
// the chain: step 0 is the earliest step-0 event, step k the earliest step-k
// event strictly after step k-1 and before entry + HorizonDays. The result is
// as long as the steps reached; it is empty when the user never entered.
func Reach(events []Event, nSteps int) []time.Time {
	byStep := make([][]time.Time, nSteps)
	for _, e := range events {
		if e.StepIndex >= 0 && e.StepIndex < nSteps {
			byStep[e.StepIndex] = append(byStep[e.StepIndex], e.At)
		}
	}
	var out []time.Time
	var entry time.Time
	for k := 0; k < nSteps; k++ {
		var best time.Time
		found := false
		for _, at := range byStep[k] {
			if k > 0 && (!at.After(out[k-1]) || !at.Before(entry.Add(HorizonDays*24*time.Hour))) {
				continue
			}
			if !found || at.Before(best) {
				best, found = at, true
			}
		}
		if !found {
			break
		}
		if k == 0 {
			entry = best
		}
		out = append(out, best)
	}
	return out
}

// Aggregate buckets every user's entry into its cohort day (account timezone,
// UTC fallback) and counts the steps reached. Only cohort days in
// [fromDay, toDay] (YYYY-MM-DD, inclusive) are returned, ordered by day then
// step. Anonymous (empty) user ids are skipped.
func Aggregate(events []Event, histories map[string][]streak.ZoneChange, nSteps int, fromDay, toDay string) []StepCount {
	perUser := map[string][]Event{}
	for _, e := range events {
		if e.UserID == "" {
			continue
		}
		perUser[e.UserID] = append(perUser[e.UserID], e)
	}
	reached := map[string][]int{}
	for uid, evs := range perUser {
		r := Reach(evs, nSteps)
		if len(r) == 0 {
			continue
		}
		day, _ := streak.LocalDay(histories[uid], r[0])
		if day < fromDay || day > toDay {
			continue
		}
		if reached[day] == nil {
			reached[day] = make([]int, nSteps)
		}
		for k := range r {
			reached[day][k]++
		}
	}
	days := make([]string, 0, len(reached))
	for d := range reached {
		days = append(days, d)
	}
	sort.Strings(days)
	var out []StepCount
	for _, d := range days {
		for k := 0; k < nSteps; k++ {
			c := StepCount{CohortDay: d, StepIndex: k, Entered: reached[d][k], Completed: reached[d][k]}
			if k > 0 {
				c.Entered = reached[d][k-1]
			}
			out = append(out, c)
		}
	}
	return out
}

// Compute runs the funnel for cohort days [fromDay, toDay] (inclusive).
func Compute(ctx context.Context, q *store.Queries, steps []Step, fromDay, toDay string) ([]StepCount, error) {
	if len(steps) == 0 {
		return nil, fmt.Errorf("funnel: no steps")
	}
	from, err := time.Parse(dayLayout, fromDay)
	if err != nil {
		return nil, fmt.Errorf("funnel: from day: %w", err)
	}
	to, err := time.Parse(dayLayout, toDay)
	if err != nil {
		return nil, fmt.Errorf("funnel: to day: %w", err)
	}
	if to.Before(from) {
		return nil, fmt.Errorf("funnel: to day before from day")
	}
	names := make([]string, len(steps))
	targets := make([]string, len(steps))
	for i, s := range steps {
		names[i], targets[i] = s.EventName, s.FeatureTarget
	}
	rows, err := q.ListFunnelEvents(ctx, store.ListFunnelEventsParams{
		StepNames:   names,
		StepTargets: targets,
		WindowStart: from.Add(-maxZoneOffset),
		WindowEnd:   to.Add(24*time.Hour + maxZoneOffset),
		HorizonDays: HorizonDays,
	})
	if err != nil {
		return nil, err
	}
	events := make([]Event, 0, len(rows))
	seen := map[string]bool{}
	var users []string
	for _, r := range rows {
		if !r.UserID.Valid {
			continue
		}
		events = append(events, Event{UserID: r.UserID.String, StepIndex: int(r.StepIndex), At: r.EventTs})
		if !seen[r.UserID.String] {
			seen[r.UserID.String] = true
			users = append(users, r.UserID.String)
		}
	}
	histories := map[string][]streak.ZoneChange{}
	if len(users) > 0 {
		tz, err := q.ListTimezoneChangesForUsers(ctx, users)
		if err != nil {
			return nil, err
		}
		for _, z := range tz {
			histories[z.AccountID] = append(histories[z.AccountID], streak.ZoneChange{EffectiveFrom: z.EffectiveFrom, Timezone: z.Timezone})
		}
	}
	return Aggregate(events, histories, len(steps), fromDay, toDay), nil
}
