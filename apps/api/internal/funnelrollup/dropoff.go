// Package funnelrollup is the in-process funnel-rollup job: once a day it
// recomputes the last cohort days of every funnel definition (late events can
// arrive) and upserts funnel_step_daily and funnel_dropoff, one transaction
// per tutorial and day, under a Postgres advisory lock, and logs the run in
// rollup_run.
package funnelrollup

import (
	"sort"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/funnel"
)

const dayLayout = "2006-01-02"

// DropOff is one funnel_dropoff row: users that entered FromStep and did not
// reach ToStep.
type DropOff struct {
	CohortDay string
	FromStep  int
	ToStep    int
	Users     int
}

// Window returns the cohort days [runDay-days, runDay-1] as YYYY-MM-DD, in
// ascending order. runDay is truncated to its UTC date.
func Window(runDay time.Time, days int) []string {
	d := runDay.UTC()
	today := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
	out := make([]string, 0, days)
	for i := days; i >= 1; i-- {
		out = append(out, today.AddDate(0, 0, -i).Format(dayLayout))
	}
	return out
}

// FillDays returns counts with a full nSteps row set for every day in days,
// zero for days (or steps) the input lacks, ordered by day then step. Input
// rows outside days are dropped. A day with no entries is written as zeros so
// a rerun overwrites what an earlier run counted for it.
func FillDays(counts []funnel.StepCount, nSteps int, days []string) []funnel.StepCount {
	in := map[string]map[int]funnel.StepCount{}
	for _, c := range counts {
		if in[c.CohortDay] == nil {
			in[c.CohortDay] = map[int]funnel.StepCount{}
		}
		in[c.CohortDay][c.StepIndex] = c
	}
	sorted := append([]string(nil), days...)
	sort.Strings(sorted)
	out := make([]funnel.StepCount, 0, len(sorted)*nSteps)
	for _, d := range sorted {
		for k := 0; k < nSteps; k++ {
			c, ok := in[d][k]
			if !ok {
				c = funnel.StepCount{CohortDay: d, StepIndex: k}
			}
			out = append(out, c)
		}
	}
	return out
}

// DropOffs derives the drop-off rows of one cohort day from its per-step
// counts: for each step k with a next step, the users that reached k and did
// not reach k+1. The last step has no next step and gets no row. Rows are
// never negative.
func DropOffs(day string, steps []funnel.StepCount) []DropOff {
	reached := map[int]int{}
	maxStep := -1
	for _, s := range steps {
		reached[s.StepIndex] = s.Completed
		if s.StepIndex > maxStep {
			maxStep = s.StepIndex
		}
	}
	var out []DropOff
	for k := 0; k < maxStep; k++ {
		n := reached[k] - reached[k+1]
		if n < 0 {
			n = 0
		}
		out = append(out, DropOff{CohortDay: day, FromStep: k, ToStep: k + 1, Users: n})
	}
	return out
}
