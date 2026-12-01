package rolluphealth

import (
	"testing"
	"time"
)

func TestEvaluate(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.UTC)
	p := Policy{Interval: 24 * time.Hour, Grace: 24 * time.Hour, Since: now.Add(-30 * 24 * time.Hour)}
	day := func(d time.Time) *time.Time { return &d }
	limit := p.Interval + p.Grace

	tests := []struct {
		name  string
		runs  JobRuns
		now   time.Time
		pol   Policy
		want  Status
		wantE string
	}{
		{"no runs, monitoring just began", JobRuns{Job: "j"}, now, Policy{Interval: p.Interval, Grace: p.Grace, Since: now.Add(-time.Hour)}, Healthy, ""},
		{"no runs, monitoring older than window", JobRuns{Job: "j"}, now, p, Stale, ""},
		{"recent success", JobRuns{Job: "j", LastSuccess: day(now.Add(-20 * time.Hour)), Latest: &Run{Status: "succeeded"}}, now, p, Healthy, ""},
		{"success exactly at the limit", JobRuns{Job: "j", LastSuccess: day(now.Add(-limit))}, now, p, Healthy, ""},
		{"success one nanosecond past the limit", JobRuns{Job: "j", LastSuccess: day(now.Add(-limit - time.Nanosecond))}, now, p, Stale, ""},
		{"old success, latest still running", JobRuns{Job: "j", LastSuccess: day(now.Add(-72 * time.Hour)), Latest: &Run{Status: "running"}}, now, p, Stale, ""},
		{"recent success, latest running", JobRuns{Job: "j", LastSuccess: day(now.Add(-10 * time.Hour)), Latest: &Run{Status: "running"}}, now, p, Healthy, ""},
		{"running, never succeeded, monitoring just began", JobRuns{Job: "j", Latest: &Run{Status: "running"}}, now, Policy{Interval: p.Interval, Grace: p.Grace, Since: now}, Healthy, ""},
		{"latest failed", JobRuns{Job: "j", LastSuccess: day(now.Add(-10 * time.Hour)), Latest: &Run{Status: "failed", Error: "boom"}}, now, p, Failing, "boom"},
		{"latest failed and success is old", JobRuns{Job: "j", LastSuccess: day(now.Add(-100 * time.Hour)), Latest: &Run{Status: "failed", Error: "boom"}}, now, p, Failing, "boom"},
		{"failed, never succeeded", JobRuns{Job: "j", Latest: &Run{Status: "failed", Error: "x"}}, now, p, Failing, "x"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Evaluate([]JobRuns{tc.runs}, tc.now, tc.pol)
			if len(got) != 1 || got[0].Status != tc.want || got[0].Error != tc.wantE {
				t.Fatalf("got %+v, want %s %q", got, tc.want, tc.wantE)
			}
		})
	}
}
