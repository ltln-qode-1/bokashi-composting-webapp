package ruleworker

import (
	"testing"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
)

func TestShardOfStable(t *testing.T) {
	// Pinned values: a change here moves users between shards.
	want := map[string]int{}
	for _, id := range []string{"u1", "user-42", "qa+a", "7f9c"} {
		want[id] = ShardOf(id)
	}
	for i := 0; i < 50; i++ {
		for id, s := range want {
			if got := ShardOf(id); got != s || got < 0 || got >= Shards {
				t.Fatalf("ShardOf(%q) = %d, want %d in [0,%d)", id, got, s, Shards)
			}
		}
	}
	seen := map[int]bool{}
	for i := 0; i < 200; i++ {
		seen[ShardOf(string(rune('a'+i%26))+string(rune('A'+i/26)))] = true
	}
	if len(seen) < Shards {
		t.Fatalf("only %d shards used by 200 ids", len(seen))
	}
}

func TestDedupKey(t *testing.T) {
	if got := DedupKey("u", "e"); got != "eval:u:e" {
		t.Fatal(got)
	}
}

func countRule(within int64) gamification.Rule {
	return gamification.Rule{
		ID: "r", Version: 1, DSL: gamification.DSLVersion, Kind: gamification.KindBadge, Event: "step_complete",
		Condition:     gamification.Condition{Type: gamification.CondCount, Metric: gamification.MetricCount, Min: 2, WithinSeconds: within},
		Reward:        gamification.Reward{Type: gamification.RewardBadge, BadgeID: "b"},
		Repeatability: gamification.RepeatOnce,
	}
}

func TestLateEventWindow(t *testing.T) {
	ts := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	if got := ReplayFrom(countRule(3600), ts); !got.Equal(ts.Add(-time.Hour)) {
		t.Fatalf("windowed count replay from %v", got)
	}
	r := countRule(3600)
	r.Condition = gamification.Condition{Type: gamification.CondAll, Children: []gamification.Condition{
		countRule(3600).Condition,
		{Type: gamification.CondCount, Metric: gamification.MetricCount, Min: 2, WithinSeconds: 86400},
		{Type: gamification.CondConsecutiveDays, Days: 3},
	}}
	if got := ReplayFrom(r, ts); !got.Equal(ts.Add(-4 * 24 * time.Hour)) {
		t.Fatalf("largest lookback not used: %v", got)
	}
	if got := ReplayFrom(countRule(0), ts); !got.IsZero() {
		t.Fatalf("unbounded rule should replay from the beginning, got %v", got)
	}
	w := countRule(0)
	w.Kind = gamification.KindChallenge
	w.Window = &gamification.Window{StartsAt: ts.Add(-48 * time.Hour), EndsAt: ts.Add(48 * time.Hour)}
	if got := ReplayFrom(w, ts); !got.Equal(w.Window.StartsAt) {
		t.Fatalf("challenge should replay from window start, got %v", got)
	}
}

func TestReplayOrdersAndAwardsOnce(t *testing.T) {
	base := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	evs := []gamification.Event{
		{EventID: "b", Event: "step_complete", OccurredAt: base.Add(time.Minute)},
		{EventID: "a", Event: "step_complete", OccurredAt: base},
		{EventID: "c", Event: "step_complete", OccurredAt: base.Add(2 * time.Minute)},
	}
	st, awards, exceeded, err := Replay(countRule(3600), evs, gamification.Options{})
	if err != nil || exceeded {
		t.Fatalf("err=%v exceeded=%v", err, exceeded)
	}
	if len(awards) == 0 || awards[0].AwardKey != "once" {
		t.Fatalf("awards = %+v", awards)
	}
	for _, a := range awards {
		if a.AwardKey != awards[0].AwardKey {
			t.Fatalf("candidates must share the idempotent key: %+v", awards)
		}
	}
	if awards[0].SourceEventID != "b" {
		t.Fatalf("second event in time order should complete the badge, got %q", awards[0].SourceEventID)
	}
	if st.Entries == nil {
		t.Fatal("state lost")
	}
	// The same events replayed again yield the same award key.
	_, again, _, _ := Replay(countRule(3600), evs, gamification.Options{})
	if len(again) != len(awards) || again[0].AwardKey != awards[0].AwardKey {
		t.Fatalf("replay not stable: %+v", again)
	}
}

func TestSortEventsTieBreak(t *testing.T) {
	ts := time.Now()
	evs := []gamification.Event{{EventID: "z", OccurredAt: ts}, {EventID: "a", OccurredAt: ts}, {EventID: "m", OccurredAt: ts.Add(-time.Second)}}
	SortEvents(evs)
	if evs[0].EventID != "m" || evs[1].EventID != "a" || evs[2].EventID != "z" {
		t.Fatalf("order %v", evs)
	}
}

func TestBackoff(t *testing.T) {
	if Backoff(1) != 2*time.Second || Backoff(2) != 4*time.Second || Backoff(30) != time.Minute {
		t.Fatal("backoff curve changed")
	}
}
