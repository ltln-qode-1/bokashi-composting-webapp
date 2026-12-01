// Package ruleworker is the in-process rule worker: it turns events into
// per-user rule evaluations on Postgres only (no Redis). Work lives in
// gam_eval_jobs, split over 8 shards by a stable hash of user_id. Each shard
// has one consumer at concurrency 1, held by a Postgres advisory lock, so a
// user's events are evaluated in event time order.
//
// Event time is the envelope field event_ts; the rule docs call the same
// value occurred_at, and gamification.Event.OccurredAt is filled from it.
package ruleworker

import (
	"fmt"
	"hash/fnv"
	"sort"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
)

// Shards is the number of job shards.
const Shards = 8

// ShardOf returns the shard of a user: FNV-1a 32 of user_id, mod Shards. The
// hash is fixed, so a user always maps to the same shard across restarts.
func ShardOf(userID string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(userID))
	return int(h.Sum32() % Shards)
}

// DedupKey is the deterministic intake key of an event.
func DedupKey(userID, eventID string) string {
	return fmt.Sprintf("eval:%s:%s", userID, eventID)
}

// Lookback returns how far before an event a rule still depends on earlier
// events: the largest count withinSeconds, or days for consecutive_days. The
// bool is false when some leaf has no bound (an unwindowed count or a
// sequence), in which case history back to the rule's window start (or the
// beginning) matters.
func Lookback(rule gamification.Rule) (time.Duration, bool) {
	var max time.Duration
	bounded := true
	var walk func(c gamification.Condition)
	walk = func(c gamification.Condition) {
		switch c.Type {
		case gamification.CondAll, gamification.CondAny:
			for _, ch := range c.Children {
				walk(ch)
			}
		case gamification.CondCount:
			if c.WithinSeconds <= 0 {
				bounded = false
				return
			}
			if d := time.Duration(c.WithinSeconds) * time.Second; d > max {
				max = d
			}
		case gamification.CondConsecutiveDays:
			// One extra day covers the partial day the event falls in.
			if d := time.Duration(c.Days+1) * 24 * time.Hour; d > max {
				max = d
			}
		default:
			bounded = false
		}
	}
	walk(rule.Condition)
	return max, bounded
}

// ReplayFrom is where a late event re-evaluates from: event time minus the
// rule's largest lookback. An unbounded rule replays from its challenge
// window start, or from the zero time when it has none.
func ReplayFrom(rule gamification.Rule, eventTS time.Time) time.Time {
	d, bounded := Lookback(rule)
	if bounded {
		return eventTS.Add(-d)
	}
	if rule.Window != nil {
		return rule.Window.StartsAt
	}
	return time.Time{}
}

// SortEvents orders events by (OccurredAt, EventID), the order the evaluator
// requires.
func SortEvents(evs []gamification.Event) {
	sort.SliceStable(evs, func(i, j int) bool {
		if !evs[i].OccurredAt.Equal(evs[j].OccurredAt) {
			return evs[i].OccurredAt.Before(evs[j].OccurredAt)
		}
		return evs[i].EventID < evs[j].EventID
	})
}

// Replay feeds events through Step from an empty state, in event time order,
// and returns the final state and every award candidate. The sum of Step time
// is held to opts.Budget; on a Step budget overrun or an exhausted total it
// reports exceeded and the caller must write nothing.
func Replay(rule gamification.Rule, events []gamification.Event, opts gamification.Options) (gamification.State, []gamification.Award, bool, error) {
	SortEvents(events)
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	budget := opts.Budget
	if budget <= 0 {
		budget = gamification.DefaultBudget
	}
	var spent time.Duration
	var state gamification.State
	var awards []gamification.Award
	for _, ev := range events {
		start := now()
		res, err := gamification.Step(rule, state, ev, opts)
		spent += now().Sub(start)
		if err != nil {
			return gamification.State{}, nil, false, err
		}
		if res.BudgetExceeded || spent > budget {
			return gamification.State{}, nil, true, nil
		}
		state = res.State
		awards = append(awards, res.Awards...)
	}
	return state, awards, false, nil
}
