package gamification

import (
	"context"
	"log/slog"
	"slices"
	"strconv"
	"time"
)

const (
	dayLayout       = "2006-01-02"
	isoLayout       = "2006-01-02T15:04:05Z"
	maxOutageGapDay = MaxConsecutiveDays + 1
)

type budgetGuard struct {
	now      func() time.Time
	deadline time.Time
}

func (b budgetGuard) exceeded() bool { return b.now().After(b.deadline) }

type evaluator struct {
	opts   Options
	budget budgetGuard
	loc    *time.Location
}

// budgetError is internal: Step turns it into Result.BudgetExceeded.
type budgetError struct{}

func (budgetError) Error() string { return "EVAL_BUDGET" }

// Step applies one event to a rule's state and returns the new state and any
// award candidates. It is pure: the input state is never mutated, and an event
// that does not match the rule yields the state unchanged. Events must be fed
// in occurred_at order per (user, rule). On a budget overrun it logs EVAL_BUDGET
// and hands back the input state together with an empty award list.
func Step(rule Rule, state State, ev Event, opts Options) (Result, error) {
	if err := Validate(rule); err != nil {
		return Result{State: state}, err
	}
	unchanged := Result{State: state}

	if rule.Kind == KindChallenge && rule.Window != nil {
		if ev.OccurredAt.Before(rule.Window.StartsAt) || !ev.OccurredAt.Before(rule.Window.EndsAt) {
			return unchanged, nil
		}
	}
	if !filterMatches(rule.Filter, ev) || !anyLeafAccepts(rule, ev) {
		return unchanged, nil
	}

	now := opts.Now
	if now == nil {
		now = time.Now
	}
	budget := opts.Budget
	if budget <= 0 {
		budget = DefaultBudget
	}
	loc := time.UTC
	if opts.Timezone != "" {
		if l, err := time.LoadLocation(opts.Timezone); err == nil {
			loc = l
		}
	}
	e := &evaluator{opts: opts, budget: budgetGuard{now: now, deadline: now().Add(budget)}, loc: loc}

	next := cloneState(state)
	matched, err := e.condition(rule, rule.Condition, &next, ev)
	if err == nil && e.budget.exceeded() {
		err = budgetError{}
	}
	if err != nil {
		if _, ok := err.(budgetError); ok {
			logger := opts.Logger
			if logger == nil {
				logger = slog.Default()
			}
			logger.LogAttrs(context.Background(), slog.LevelWarn, "EVAL_BUDGET",
				slog.String("rule_id", rule.ID),
				slog.Int("rule_version", rule.Version),
				slog.String("event_id", ev.EventID),
				slog.Duration("budget", budget),
			)
			return Result{State: state, BudgetExceeded: true}, nil
		}
		return unchanged, err
	}

	res := Result{State: next}
	if matched {
		res.Awards = []Award{{
			RuleID:        rule.ID,
			RuleVersion:   rule.Version,
			AwardKey:      awardKey(rule, next, ev),
			Reward:        rule.Reward,
			SourceEventID: ev.EventID,
			OccurredAt:    ev.OccurredAt,
		}}
		if rule.Repeatability == RepeatUnlimited && rule.Condition.Type != CondConsecutiveDays {
			res.State = State{}
		}
	}
	return res, nil
}

func awardKey(rule Rule, st State, ev Event) string {
	switch rule.Repeatability {
	case RepeatOnce:
		return "once"
	case RepeatOncePerWindow:
		if rule.Kind == KindStreak {
			return "streak:" + st.RunStart + ":" + strconv.Itoa(rule.Condition.Days)
		}
		return "window:" + rule.Window.StartsAt.UTC().Format(isoLayout)
	default:
		return "event:" + ev.EventID
	}
}

func cloneState(s State) State {
	out := s
	out.Entries = slices.Clone(s.Entries)
	out.Satisfied = slices.Clone(s.Satisfied)
	if s.Children != nil {
		out.Children = make([]State, len(s.Children))
		for i, c := range s.Children {
			out.Children[i] = cloneState(c)
		}
	}
	return out
}

func anyLeafAccepts(rule Rule, ev Event) bool {
	for _, c := range leaves(rule.Condition) {
		if leafAccepts(rule, c, ev) {
			return true
		}
	}
	return false
}

func leaves(c Condition) []Condition {
	if c.Type == CondAll || c.Type == CondAny {
		return c.Children
	}
	return []Condition{c}
}

// leafAccepts reports whether the event is one this leaf looks at. A sequence
// carries its own event names per step; every other leaf uses the rule event.
func leafAccepts(rule Rule, c Condition, ev Event) bool {
	if c.Type == CondSequence {
		return true
	}
	return ev.Event == rule.Event
}

func (e *evaluator) condition(rule Rule, c Condition, st *State, ev Event) (bool, error) {
	if c.Type != CondAll && c.Type != CondAny {
		if !leafAccepts(rule, c, ev) {
			return false, nil
		}
		return e.leaf(c, st, ev)
	}
	if len(st.Children) != len(c.Children) || len(st.Satisfied) != len(c.Children) {
		st.Children = make([]State, len(c.Children))
		st.Satisfied = make([]bool, len(c.Children))
	}
	for i, ch := range c.Children {
		if !leafAccepts(rule, ch, ev) {
			continue
		}
		ok, err := e.leaf(ch, &st.Children[i], ev)
		if err != nil {
			return false, err
		}
		if ok {
			st.Satisfied[i] = true
		}
	}
	if c.Type == CondAny {
		return slices.Contains(st.Satisfied, true), nil
	}
	return !slices.Contains(st.Satisfied, false), nil
}

func (e *evaluator) leaf(c Condition, st *State, ev Event) (bool, error) {
	if e.budget.exceeded() {
		return false, budgetError{}
	}
	switch c.Type {
	case CondCount:
		return e.count(c, st, ev)
	case CondSequence:
		return e.sequence(c, st, ev), nil
	default:
		return e.consecutiveDays(c, st, ev)
	}
}

func (e *evaluator) count(c Condition, st *State, ev Event) (bool, error) {
	v := 1.0
	if c.Metric == MetricSum {
		f, ok := numeric(ev.Fields[c.Field])
		if !ok {
			return false, nil
		}
		v = f
	}
	if c.WithinSeconds == 0 {
		st.N++
		st.Sum += v
		if c.Metric == MetricSum {
			return st.Sum >= float64(c.Min), nil
		}
		return st.N >= c.Min, nil
	}

	nowMs := ev.OccurredAt.UnixMilli()
	cutoff := nowMs - c.WithinSeconds*1000
	kept := make([]Entry, 0, len(st.Entries)+1)
	for i, en := range st.Entries {
		if i%budgetCheckEveryLoopOp == 0 && e.budget.exceeded() {
			return false, budgetError{}
		}
		if en.TS >= cutoff {
			kept = append(kept, en)
		}
	}
	if len(kept) >= MaxBufferEntries {
		return false, ErrBufferFull
	}
	kept = append(kept, Entry{TS: nowMs, Value: v})
	st.Entries = kept
	if c.Metric == MetricSum {
		total := 0.0
		for _, en := range kept {
			total += en.Value
		}
		return total >= float64(c.Min), nil
	}
	return int64(len(kept)) >= c.Min, nil
}

func (e *evaluator) sequence(c Condition, st *State, ev Event) bool {
	nowMs := ev.OccurredAt.UnixMilli()
	if st.Next >= len(c.Steps) {
		st.Next, st.StartedAt = 0, 0
	}
	if st.Next > 0 && c.WithinSeconds > 0 && nowMs-st.StartedAt > c.WithinSeconds*1000 {
		st.Next, st.StartedAt = 0, 0
	}
	step := c.Steps[st.Next]
	if ev.Event != step.Event || !filterMatches(step.Filter, ev) {
		return false
	}
	if st.Next == 0 {
		st.StartedAt = nowMs
	}
	st.Next++
	if st.Next == len(c.Steps) {
		st.Next, st.StartedAt = 0, 0
		return true
	}
	return false
}

func (e *evaluator) consecutiveDays(c Condition, st *State, ev Event) (bool, error) {
	local := ev.OccurredAt.In(e.loc)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	dayStr := day.Format(dayLayout)

	switch {
	case st.LastDay == "":
		st.Run, st.RunStart = 1, dayStr
	case st.LastDay == dayStr:
		return st.Run >= c.Days, nil
	default:
		last, err := time.Parse(dayLayout, st.LastDay)
		if err != nil || !day.After(last) {
			return false, nil
		}
		gap := int(day.Sub(last).Hours() / 24)
		if gap == 1 || (gap <= maxOutageGapDay && e.gapCovered(last, gap)) {
			st.Run++
		} else {
			st.Run, st.RunStart = 1, dayStr
		}
	}
	st.LastDay = dayStr
	return st.Run >= c.Days, nil
}

// gapCovered reports whether every missed day between last and the event day
// overlaps a platform outage window.
func (e *evaluator) gapCovered(last time.Time, gap int) bool {
	if len(e.opts.Outages) == 0 {
		return false
	}
	for i := 1; i < gap; i++ {
		d := last.AddDate(0, 0, i)
		start := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, e.loc)
		end := time.Date(d.Year(), d.Month(), d.Day()+1, 0, 0, 0, 0, e.loc)
		covered := slices.ContainsFunc(e.opts.Outages, func(o Outage) bool {
			return o.Start.Before(end) && o.End.After(start)
		})
		if !covered {
			return false
		}
	}
	return true
}

func filterMatches(f *Filter, ev Event) bool {
	if f == nil {
		return true
	}
	if len(f.Tags) > 0 && !slices.ContainsFunc(f.Tags, func(t string) bool { return slices.Contains(ev.Tags, t) }) {
		return false
	}
	if len(f.Categories) > 0 && !slices.ContainsFunc(f.Categories, func(t string) bool { return slices.Contains(ev.Categories, t) }) {
		return false
	}
	for _, p := range f.FieldPredicates {
		if !predicateHolds(p, ev.Fields[p.Field]) {
			return false
		}
	}
	return true
}

func predicateHolds(p FieldPredicate, got any) bool {
	g, gok := numeric(got)
	w, wok := numeric(p.Value)
	if gok && wok {
		switch p.Op {
		case "lte":
			return g <= w
		case "gte":
			return g >= w
		case "lt":
			return g < w
		case "gt":
			return g > w
		case "eq":
			return g == w
		case "neq":
			return g != w
		}
		return false
	}
	if got == nil {
		return false
	}
	switch p.Op {
	case "eq":
		return got == p.Value
	case "neq":
		return got != p.Value
	}
	return false
}

func numeric(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	}
	return 0, false
}
