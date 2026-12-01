package gamification

import (
	"bytes"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
	_ "time/tzdata"
)

var t0 = time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)

func at(sec int) time.Time { return t0.Add(time.Duration(sec) * time.Second) }

func evt(id, name string, when time.Time, fields map[string]any) Event {
	return Event{EventID: id, Event: name, OccurredAt: when, Fields: fields}
}

func badgeRule() Rule {
	return Rule{
		ID: "first-tutorial-badge", Version: 1, DSL: "1", Kind: KindBadge,
		Event:         "tutorial_completed",
		Condition:     Condition{Type: CondCount, Metric: MetricCount, Min: 1},
		Reward:        Reward{Type: RewardBadge, BadgeID: "first-tutorial"},
		Repeatability: RepeatOnce,
	}
}

func lifeboatRule(within int64) Rule {
	return Rule{
		ID: "lifeboat", Version: 2, DSL: "1", Kind: KindBadge,
		Condition: Condition{Type: CondSequence, WithinSeconds: within, Steps: []SequenceStep{
			{Event: "question_scored", Filter: &Filter{FieldPredicates: []FieldPredicate{{Field: "score", Op: "lte", Value: -3}}}},
			{Event: "answer_accepted", Filter: &Filter{FieldPredicates: []FieldPredicate{{Field: "score", Op: "gte", Value: 20}}}},
		}},
		Reward:        Reward{Type: RewardBadge, BadgeID: "lifeboat"},
		Repeatability: RepeatOnce,
	}
}

func streakRule(days int) Rule {
	return Rule{
		ID: "streak", Version: 3, DSL: "1", Kind: KindStreak, Event: "checkin",
		Condition:     Condition{Type: CondConsecutiveDays, Days: days},
		Streak:        &StreakCfg{GraceHours: 0, TZSource: "account"},
		Reward:        Reward{Type: RewardPoints, Points: 10},
		Repeatability: RepeatOncePerWindow,
	}
}

func windowedCount(min, within int64) Rule {
	r := badgeRule()
	r.Event = "faq_viewed"
	r.Condition = Condition{Type: CondCount, Metric: MetricCount, Min: min, WithinSeconds: within}
	return r
}

func run(t *testing.T, r Rule, evs []Event, opts Options) (State, []Award) {
	t.Helper()
	st := State{}
	var awards []Award
	for _, e := range evs {
		res, err := Step(r, st, e, opts)
		if err != nil {
			t.Fatalf("step %s: %v", e.EventID, err)
		}
		st = res.State
		awards = append(awards, res.Awards...)
	}
	return st, awards
}

func TestCountUnwindowedAndReplay(t *testing.T) {
	r := badgeRule()
	evs := []Event{evt("e1", "tutorial_completed", at(0), nil)}
	st1, a1 := run(t, r, evs, Options{})
	st2, a2 := run(t, r, evs, Options{})
	if len(a1) != 1 || a1[0].AwardKey != "once" || a1[0].Reward.BadgeID != "first-tutorial" || a1[0].RuleVersion != 1 {
		t.Fatalf("awards = %+v", a1)
	}
	if !reflect.DeepEqual(a1, a2) || !reflect.DeepEqual(st1, st2) {
		t.Fatalf("replay differs: %+v vs %+v", a1, a2)
	}
}

func TestNonMatchingEventLeavesStateUnchanged(t *testing.T) {
	r := badgeRule()
	in := State{N: 4}
	res, err := Step(r, in, evt("e1", "other_event", at(0), nil), Options{})
	if err != nil || !reflect.DeepEqual(res.State, in) || len(res.Awards) != 0 {
		t.Fatalf("res = %+v err = %v", res, err)
	}
	r.Filter = &Filter{Tags: []string{"vip"}}
	res, _ = Step(r, in, evt("e2", "tutorial_completed", at(0), nil), Options{})
	if !reflect.DeepEqual(res.State, in) || len(res.Awards) != 0 {
		t.Fatalf("filter mismatch changed state: %+v", res)
	}
}

func TestCountSum(t *testing.T) {
	r := badgeRule()
	r.Event = "pts"
	r.Condition = Condition{Type: CondCount, Metric: MetricSum, Field: "n", Min: 10}
	evs := []Event{evt("a", "pts", at(0), map[string]any{"n": 4}), evt("b", "pts", at(1), map[string]any{"n": 7.0})}
	_, awards := run(t, r, evs, Options{})
	if len(awards) != 1 || awards[0].SourceEventID != "b" {
		t.Fatalf("awards = %+v", awards)
	}
}

func TestCountWindowedExpiry(t *testing.T) {
	r := windowedCount(3, 60)
	var evs []Event
	for i, s := range []int{0, 30, 100, 110} {
		evs = append(evs, evt(string(rune('a'+i)), "faq_viewed", at(s), nil))
	}
	st, awards := run(t, r, evs, Options{})
	if len(awards) != 0 {
		t.Fatalf("expired entries must not count: %+v", awards)
	}
	if len(st.Entries) != 2 {
		t.Fatalf("entries = %d, want 2 after pruning", len(st.Entries))
	}
	res, err := Step(r, st, evt("e", "faq_viewed", at(120), nil), Options{})
	if err != nil || len(res.Awards) != 1 {
		t.Fatalf("res = %+v err = %v", res, err)
	}
}

func TestCountWindowedBufferNeverTruncates(t *testing.T) {
	r := windowedCount(MaxBufferEntries, 3600)
	full := make([]Entry, MaxBufferEntries)
	for i := range full {
		full[i] = Entry{TS: at(0).UnixMilli(), Value: 1}
	}
	in := State{Entries: full}
	res, err := Step(r, in, evt("x", "faq_viewed", at(1), nil), Options{})
	if !errors.Is(err, ErrBufferFull) {
		t.Fatalf("err = %v, want ErrBufferFull", err)
	}
	if len(res.State.Entries) != MaxBufferEntries || len(res.Awards) != 0 {
		t.Fatalf("state must be unchanged: %d entries", len(res.State.Entries))
	}
}

func TestSequence(t *testing.T) {
	q := func(id string, s int, score int) Event {
		return evt(id, "question_scored", at(s), map[string]any{"score": score})
	}
	a := func(id string, s int, score int) Event {
		return evt(id, "answer_accepted", at(s), map[string]any{"score": score})
	}
	tests := []struct {
		name      string
		within    int64
		evs       []Event
		wantAward int
		wantNext  int
	}{
		{"completes", 60, []Event{q("1", 0, -4), a("2", 10, 25)}, 1, 0},
		{"wrong order ignored", 60, []Event{a("1", 0, 25), q("2", 5, -4)}, 0, 1},
		{"step filter rejects", 60, []Event{q("1", 0, 5)}, 0, 0},
		{"timeout resets", 60, []Event{q("1", 0, -4), a("2", 120, 25)}, 0, 0},
		{"timeout retests step 0", 60, []Event{q("1", 0, -4), q("2", 120, -5), a("3", 130, 25)}, 1, 0},
		{"retest leaves step 1 pending", 60, []Event{q("1", 0, -4), q("2", 120, -5)}, 0, 1},
		{"no window never times out", 0, []Event{q("1", 0, -4), a("2", 100000, 25)}, 1, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, awards := run(t, lifeboatRule(tc.within), tc.evs, Options{})
			if len(awards) != tc.wantAward || st.Next != tc.wantNext {
				t.Fatalf("awards = %d next = %d, want %d / %d", len(awards), st.Next, tc.wantAward, tc.wantNext)
			}
		})
	}
}

func day(d, hour int) time.Time { return time.Date(2026, 1, d, hour, 0, 0, 0, time.UTC) }

func TestConsecutiveDays(t *testing.T) {
	tests := []struct {
		name      string
		days      []time.Time
		opts      Options
		wantRun   int
		wantStart string
		wantAward int
	}{
		{"same day does not change run", []time.Time{day(5, 8), day(5, 20)}, Options{}, 1, "2026-01-05", 0},
		{"consecutive days count", []time.Time{day(5, 8), day(6, 9), day(7, 9)}, Options{}, 3, "2026-01-05", 1},
		{"gap resets run to 1", []time.Time{day(5, 8), day(6, 8), day(8, 8)}, Options{}, 1, "2026-01-08", 0},
		{
			"gap covered by outage keeps run",
			[]time.Time{day(5, 8), day(7, 8), day(8, 8)},
			Options{Outages: []Outage{{Start: day(6, 0), End: day(6, 23)}}},
			3, "2026-01-05", 1,
		},
		{
			"account timezone shifts the local day",
			[]time.Time{day(5, 20), day(6, 20)},
			Options{Timezone: "Asia/Ho_Chi_Minh"},
			2, "2026-01-06", 0,
		},
		{"invalid timezone falls back to UTC", []time.Time{day(5, 23), day(6, 1)}, Options{Timezone: "Nope/Zone"}, 2, "2026-01-05", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var evs []Event
			for i, d := range tc.days {
				evs = append(evs, evt(string(rune('a'+i)), "checkin", d, nil))
			}
			st, awards := run(t, streakRule(3), evs, tc.opts)
			if st.Run != tc.wantRun || st.RunStart != tc.wantStart || len(awards) != tc.wantAward {
				t.Fatalf("run = %d start = %s awards = %d, want %d %s %d", st.Run, st.RunStart, len(awards), tc.wantRun, tc.wantStart, tc.wantAward)
			}
			if tc.wantAward == 1 && awards[0].AwardKey != "streak:2026-01-05:3" {
				t.Fatalf("award key = %s", awards[0].AwardKey)
			}
		})
	}
}

func TestComposite(t *testing.T) {
	build := func(typ string) Rule {
		r := badgeRule()
		r.Event = "faq_viewed"
		r.Condition = Condition{Type: typ, Children: []Condition{
			{Type: CondCount, Metric: MetricCount, Min: 2},
			{Type: CondCount, Metric: MetricCount, Min: 3},
		}}
		return r
	}
	evs := []Event{
		evt("a", "faq_viewed", at(0), nil),
		evt("b", "faq_viewed", at(1), nil),
		evt("c", "faq_viewed", at(2), nil),
	}
	_, anyAwards := run(t, build(CondAny), evs[:2], Options{})
	if len(anyAwards) != 1 || anyAwards[0].SourceEventID != "b" {
		t.Fatalf("any awards = %+v", anyAwards)
	}
	_, allEarly := run(t, build(CondAll), evs[:2], Options{})
	if len(allEarly) != 0 {
		t.Fatalf("all matched too early: %+v", allEarly)
	}
	st, allAwards := run(t, build(CondAll), evs, Options{})
	if len(allAwards) != 1 || allAwards[0].SourceEventID != "c" || !reflect.DeepEqual(st.Satisfied, []bool{true, true}) {
		t.Fatalf("all awards = %+v state = %+v", allAwards, st)
	}
}

func TestAwardKeys(t *testing.T) {
	week := &Window{StartsAt: time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC), EndsAt: time.Date(2026, 1, 12, 0, 0, 0, 0, time.UTC)}
	challenge := windowedCount(2, 7*24*3600)
	challenge.Kind = KindChallenge
	challenge.Window = week
	challenge.Reward = Reward{Type: RewardPoints, Points: 50}
	challenge.Repeatability = RepeatOncePerWindow
	_, awards := run(t, challenge, []Event{evt("a", "faq_viewed", at(0), nil), evt("b", "faq_viewed", at(5), nil)}, Options{})
	if len(awards) != 1 || awards[0].AwardKey != "window:2026-01-05T00:00:00Z" || awards[0].Reward.Points != 50 {
		t.Fatalf("awards = %+v", awards)
	}
	res, _ := Step(challenge, State{}, evt("late", "faq_viewed", time.Date(2026, 1, 13, 0, 0, 0, 0, time.UTC), nil), Options{})
	if len(res.State.Entries) != 0 || len(res.Awards) != 0 {
		t.Fatalf("event outside the window must be ignored")
	}

	unlimited := badgeRule()
	unlimited.Repeatability = RepeatUnlimited
	_, awards = run(t, unlimited, []Event{evt("a", "tutorial_completed", at(0), nil), evt("b", "tutorial_completed", at(1), nil)}, Options{})
	if len(awards) != 2 || awards[0].AwardKey != "event:a" || awards[1].AwardKey != "event:b" {
		t.Fatalf("awards = %+v", awards)
	}
}

func TestValidateRejects(t *testing.T) {
	grace := streakRule(3)
	grace.Condition.Grace = &Grace{Mode: GracePreEquipped}
	badDSL := badgeRule()
	badDSL.DSL = "2"
	nested := badgeRule()
	nested.Condition = Condition{Type: CondAll, Children: []Condition{{Type: CondAny, Children: []Condition{{Type: CondCount, Metric: MetricCount, Min: 1}}}}}
	bigWindowed := windowedCount(MaxBufferEntries+1, 60)
	shortSeq := lifeboatRule(0)
	shortSeq.Condition.Steps = shortSeq.Condition.Steps[:1]
	points := badgeRule()
	points.Reward = Reward{Type: RewardPoints, Points: MaxPoints + 1}

	tests := []struct {
		name string
		rule Rule
		want string
	}{
		{"unsupported dsl", badDSL, "unsupported dsl"},
		{"pre_equipped_token", grace, "freezes deferred"},
		{"nested composite", nested, "nested"},
		{"windowed min over cap", bigWindowed, "min"},
		{"sequence too short", shortSeq, "steps"},
		{"points out of range", points, "points"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Step(tc.rule, State{}, evt("e", "tutorial_completed", at(0), nil), Options{})
			if !errors.Is(err, ErrInvalidRule) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestBudgetOverrunLogsAndWritesNoState(t *testing.T) {
	clock := t0
	opts := Options{
		Budget: 50 * time.Millisecond,
		Now: func() time.Time {
			clock = clock.Add(100 * time.Millisecond)
			return clock
		},
	}
	var buf bytes.Buffer
	opts.Logger = slog.New(slog.NewTextHandler(&buf, nil))
	in := State{N: 2}
	res, err := Step(badgeRule(), in, evt("e", "tutorial_completed", at(0), nil), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !res.BudgetExceeded || !reflect.DeepEqual(res.State, in) || len(res.Awards) != 0 {
		t.Fatalf("res = %+v", res)
	}
	if !strings.Contains(buf.String(), "EVAL_BUDGET") {
		t.Fatalf("log = %q", buf.String())
	}
}
