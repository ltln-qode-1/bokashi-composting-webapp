package funnel

import (
	"reflect"
	"testing"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/streak"
)

var base = time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)

func ev(u string, k int, d time.Duration) Event {
	return Event{UserID: u, StepIndex: k, At: base.Add(d)}
}

func TestReachChain(t *testing.T) {
	h := time.Hour
	day := 24 * h
	cases := []struct {
		name string
		in   []Event
		want int
	}{
		{"complete", []Event{ev("u", 0, 0), ev("u", 1, h), ev("u", 2, 2*h)}, 3},
		{"drop at 2", []Event{ev("u", 0, 0), ev("u", 1, h)}, 2},
		{"out of order", []Event{ev("u", 0, 0), ev("u", 1, 3*h), ev("u", 2, h)}, 2},
		{"same instant is not after", []Event{ev("u", 0, 0), ev("u", 1, 0)}, 1},
		{"duplicate step 0", []Event{ev("u", 0, 0), ev("u", 0, h), ev("u", 1, 2*h)}, 2},
		{"later duplicate step 1 rescues chain", []Event{ev("u", 0, h), ev("u", 1, 0), ev("u", 1, 2*h)}, 2},
		{"step 3 at +15 days", []Event{ev("u", 0, 0), ev("u", 1, h), ev("u", 2, 15*day)}, 2},
		{"step 3 just inside", []Event{ev("u", 0, 0), ev("u", 1, h), ev("u", 2, 15*day-time.Second)}, 3},
		{"no entry", []Event{ev("u", 1, h)}, 0},
	}
	for _, c := range cases {
		if got := len(Reach(c.in, 3)); got != c.want {
			t.Errorf("%s: reached %d, want %d", c.name, got, c.want)
		}
	}
}

func TestAggregateCountsAndTimezone(t *testing.T) {
	h := time.Hour
	events := []Event{
		ev("a", 0, 0), ev("a", 1, h), ev("a", 2, 2*h),
		ev("b", 0, 0), ev("b", 1, h),
		ev("c", 0, 0), ev("c", 0, 5*h),
		{UserID: "", StepIndex: 0, At: base},
		// vn enters 2026-03-10 20:00 UTC = 03:00 on 03-11 in Asia/Ho_Chi_Minh.
		{UserID: "vn", StepIndex: 0, At: time.Date(2026, 3, 10, 20, 0, 0, 0, time.UTC)},
	}
	hist := map[string][]streak.ZoneChange{"vn": {{EffectiveFrom: "2026-01-01", Timezone: "Asia/Ho_Chi_Minh"}}}
	got := Aggregate(events, hist, 3, "2026-03-10", "2026-03-11")
	want := []StepCount{
		{"2026-03-10", 0, 3, 3}, {"2026-03-10", 1, 3, 2}, {"2026-03-10", 2, 2, 1},
		{"2026-03-11", 0, 1, 1}, {"2026-03-11", 1, 1, 0}, {"2026-03-11", 2, 0, 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if only := Aggregate(events, hist, 3, "2026-03-11", "2026-03-11"); len(only) != 3 {
		t.Fatalf("window filter: %+v", only)
	}
}
