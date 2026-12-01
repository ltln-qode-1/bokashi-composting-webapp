package funnelrollup

import (
	"reflect"
	"testing"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/funnel"
)

func TestWindow(t *testing.T) {
	run := time.Date(2026, 3, 3, 3, 0, 0, 0, time.UTC)
	got := Window(run, 3)
	want := []string{"2026-02-28", "2026-03-01", "2026-03-02"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if w := Window(run, 14); len(w) != 14 || w[0] != "2026-02-17" || w[13] != "2026-03-02" {
		t.Fatalf("14-day window wrong: %v", w)
	}
}

func TestNextRun(t *testing.T) {
	at := func(h, m int) time.Time { return time.Date(2026, 3, 3, h, m, 0, 0, time.UTC) }
	cases := []struct{ now, want time.Time }{
		{at(1, 0), at(3, 0)},
		{at(3, 0), at(3, 0).AddDate(0, 0, 1)},
		{at(12, 0), at(3, 0).AddDate(0, 0, 1)},
	}
	for _, c := range cases {
		if got := NextRun(c.now, 3, 0); !got.Equal(c.want) {
			t.Errorf("now %v: got %v want %v", c.now, got, c.want)
		}
	}
}

func TestDropOffs(t *testing.T) {
	sc := func(k, e, c int) funnel.StepCount { return funnel.StepCount{StepIndex: k, Entered: e, Completed: c} }
	cases := []struct {
		name  string
		steps []funnel.StepCount
		want  []DropOff
	}{
		{"empty", nil, nil},
		{"single step has no next", []funnel.StepCount{sc(0, 5, 5)}, nil},
		{"three steps", []funnel.StepCount{sc(0, 10, 10), sc(1, 10, 6), sc(2, 6, 4)}, []DropOff{
			{"d", 0, 1, 4}, {"d", 1, 2, 2},
		}},
		{"no drop", []funnel.StepCount{sc(0, 3, 3), sc(1, 3, 3)}, []DropOff{{"d", 0, 1, 0}}},
		{"all zero", []funnel.StepCount{sc(0, 0, 0), sc(1, 0, 0)}, []DropOff{{"d", 0, 1, 0}}},
		{"never negative", []funnel.StepCount{sc(0, 2, 2), sc(1, 2, 3)}, []DropOff{{"d", 0, 1, 0}}},
	}
	for _, c := range cases {
		if got := DropOffs("d", c.steps); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}

func TestFillDays(t *testing.T) {
	in := []funnel.StepCount{
		{CohortDay: "2026-03-02", StepIndex: 0, Entered: 2, Completed: 2},
		{CohortDay: "2026-03-02", StepIndex: 1, Entered: 2, Completed: 1},
		{CohortDay: "2025-01-01", StepIndex: 0, Entered: 9, Completed: 9},
	}
	got := FillDays(in, 2, []string{"2026-03-02", "2026-03-01"})
	want := []funnel.StepCount{
		{CohortDay: "2026-03-01", StepIndex: 0},
		{CohortDay: "2026-03-01", StepIndex: 1},
		{CohortDay: "2026-03-02", StepIndex: 0, Entered: 2, Completed: 2},
		{CohortDay: "2026-03-02", StepIndex: 1, Entered: 2, Completed: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}
