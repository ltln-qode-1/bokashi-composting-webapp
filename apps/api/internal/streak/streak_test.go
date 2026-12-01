package streak

import (
	"errors"
	"testing"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func evs(ts ...string) []gamification.Event {
	out := make([]gamification.Event, len(ts))
	for i, s := range ts {
		out[i] = gamification.Event{EventID: string(rune('a' + i)), Event: "checkin", OccurredAt: at(s)}
	}
	return out
}

var vn = []ZoneChange{{EffectiveFrom: "2026-01-01", Timezone: "Asia/Ho_Chi_Minh"}}

func TestDayOf(t *testing.T) {
	tests := []struct {
		name      string
		history   []ZoneChange
		t         string
		day, base string
	}{
		{"23:30 local counts for local day", vn, "2026-03-10T16:30:00Z", "2026-03-10", BasisAccountTZ},
		{"UTC day differs from local", vn, "2026-03-10T17:30:00Z", "2026-03-11", BasisAccountTZ},
		{"missing zone is UTC", nil, "2026-03-10T23:30:00Z", "2026-03-10", BasisUTCFallback},
		{"invalid zone is UTC", []ZoneChange{{"2026-01-01", "Mars/Base"}}, "2026-03-10T23:30:00Z", "2026-03-10", BasisUTCFallback},
		{"before first change is UTC", vn, "2025-12-31T10:00:00Z", "2025-12-31", BasisUTCFallback},
		{"DST zone", []ZoneChange{{"2026-01-01", "America/New_York"}}, "2026-07-01T03:30:00Z", "2026-06-30", BasisAccountTZ},
		{"half-hour zone", []ZoneChange{{"2026-01-01", "Asia/Kolkata"}}, "2026-03-10T19:00:00Z", "2026-03-11", BasisAccountTZ},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d, b := dayOf(tc.history, at(tc.t))
			if d != tc.day || b != tc.base {
				t.Fatalf("got %s %s, want %s %s", d, b, tc.day, tc.base)
			}
		})
	}
}

func TestZoneHistoryDoesNotRebucket(t *testing.T) {
	h := []ZoneChange{
		{"2026-01-01", "Asia/Ho_Chi_Minh"},
		{"2026-03-01", "America/Los_Angeles"},
	}
	// 2026-02-10 18:00Z is 01:00 Feb 11 in Ho Chi Minh, but Feb 10 in LA.
	if d, _ := dayOf(h, at("2026-02-10T18:00:00Z")); d != "2026-02-11" {
		t.Fatalf("pre-change day re-bucketed: %s", d)
	}
	if d, _ := dayOf(h, at("2026-03-10T18:00:00Z")); d != "2026-03-10" {
		t.Fatalf("post-change day: %s", d)
	}
	// Row order in the input must not matter.
	rev := []ZoneChange{h[1], h[0]}
	if d, _ := dayOf(rev, at("2026-02-10T18:00:00Z")); d != "2026-02-11" {
		t.Fatalf("history order changed the result: %s", d)
	}
}

func TestReplay(t *testing.T) {
	outage := func(s, e string) gamification.Outage { return gamification.Outage{Start: at(s), End: at(e)} }
	tests := []struct {
		name    string
		in      Input
		lastDay string
		run     int
		start   string
		basis   string
	}{
		{"first event starts run", Input{Events: evs("2026-03-10T05:00:00Z")}, "2026-03-10", 1, "2026-03-10", BasisUTCFallback},
		{"same day changes nothing", Input{Events: evs("2026-03-10T01:00:00Z", "2026-03-10T20:00:00Z")}, "2026-03-10", 1, "2026-03-10", BasisUTCFallback},
		{"next day adds one", Input{Events: evs("2026-03-10T05:00:00Z", "2026-03-11T05:00:00Z", "2026-03-12T05:00:00Z")}, "2026-03-12", 3, "2026-03-10", BasisUTCFallback},
		{"gap resets to 1", Input{Events: evs("2026-03-10T05:00:00Z", "2026-03-11T05:00:00Z", "2026-03-13T05:00:00Z")}, "2026-03-13", 1, "2026-03-13", BasisUTCFallback},
		{"23:30 local is local day", Input{History: vn, Events: evs("2026-03-10T16:30:00Z", "2026-03-11T16:30:00Z")}, "2026-03-11", 2, "2026-03-10", BasisAccountTZ},
		{"fully covered gap keeps run", Input{
			Events:  evs("2026-03-10T05:00:00Z", "2026-03-13T05:00:00Z"),
			Outages: []gamification.Outage{outage("2026-03-11T00:00:00Z", "2026-03-13T00:00:00Z")},
		}, "2026-03-13", 2, "2026-03-10", BasisUTCFallback},
		{"partly covered gap resets", Input{
			Events:  evs("2026-03-10T05:00:00Z", "2026-03-13T05:00:00Z"),
			Outages: []gamification.Outage{outage("2026-03-11T00:00:00Z", "2026-03-11T12:00:00Z")},
		}, "2026-03-13", 1, "2026-03-13", BasisUTCFallback},
		{"event on covered day not counted", Input{
			Events:  evs("2026-03-10T05:00:00Z", "2026-03-11T05:00:00Z"),
			Outages: []gamification.Outage{outage("2026-03-11T00:00:00Z", "2026-03-12T00:00:00Z")},
		}, "2026-03-10", 1, "2026-03-10", BasisUTCFallback},
		{"outage window in account zone", Input{
			History: vn,
			Events:  evs("2026-03-10T05:00:00Z", "2026-03-12T05:00:00Z"),
			// 2026-03-11 00:00..24:00 in Ho Chi Minh
			Outages: []gamification.Outage{outage("2026-03-10T17:00:00Z", "2026-03-11T17:00:00Z")},
		}, "2026-03-12", 2, "2026-03-10", BasisAccountTZ},
		{"grace holds streak for early event", Input{
			Config: Config{GraceHours: 2},
			Events: evs("2026-03-10T05:00:00Z", "2026-03-12T01:00:00Z"),
		}, "2026-03-11", 2, "2026-03-10", BasisUTCFallback},
		{"grace 0 resets for early event", Input{
			Events: evs("2026-03-10T05:00:00Z", "2026-03-12T01:00:00Z"),
		}, "2026-03-12", 1, "2026-03-12", BasisUTCFallback},
		{"event after grace window resets", Input{
			Config: Config{GraceHours: 2},
			Events: evs("2026-03-10T05:00:00Z", "2026-03-12T03:00:00Z"),
		}, "2026-03-12", 1, "2026-03-12", BasisUTCFallback},
		{"grace does not steal a real day", Input{
			Config: Config{GraceHours: 2},
			Events: evs("2026-03-10T05:00:00Z", "2026-03-11T05:00:00Z", "2026-03-12T01:00:00Z"),
		}, "2026-03-12", 3, "2026-03-10", BasisUTCFallback},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, err := Replay(tc.in)
			if err != nil {
				t.Fatal(err)
			}
			s := r.State
			if s.LastDay != tc.lastDay || s.Run != tc.run || s.RunStart != tc.start || r.DayBasis != tc.basis {
				t.Fatalf("got %+v basis %s", s, r.DayBasis)
			}
		})
	}
}

func TestReplayOrderIndependent(t *testing.T) {
	ts := []string{"2026-03-10T05:00:00Z", "2026-03-11T05:00:00Z", "2026-03-13T05:00:00Z", "2026-03-14T05:00:00Z"}
	fwd, _ := Replay(Input{Events: evs(ts...)})
	e := evs(ts...)
	e[0], e[3], e[1], e[2] = e[3], e[0], e[2], e[1]
	rev, _ := Replay(Input{Events: e})
	if fwd.State.Run != 2 || fwd.State != rev.State {
		t.Fatalf("fwd %+v rev %+v", fwd.State, rev.State)
	}
}

func TestReplayRefusals(t *testing.T) {
	if _, err := Replay(Input{Config: Config{PreEquippedToken: true}}); !errors.Is(err, ErrPreEquippedToken) {
		t.Fatalf("pre_equipped_token: %v", err)
	}
	for _, g := range []int{-1, 13} {
		if _, err := Replay(Input{Config: Config{GraceHours: g}}); err == nil {
			t.Fatalf("graceHours %d accepted", g)
		}
	}
	if _, err := Replay(Input{Config: Config{GraceHours: 12}}); err != nil {
		t.Fatal(err)
	}
}
