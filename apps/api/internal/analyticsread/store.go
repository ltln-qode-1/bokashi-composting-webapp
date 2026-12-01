package analyticsread

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Pool is the read subset of *pgxpool.Pool the store uses.
type Pool interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}


// PgStore reads the rollup tables. It only issues SELECTs.
type PgStore struct{ DB Pool }

// latestDefinition is the newest definition_version with funnel rows in range.
const latestDefinition = `SELECT max(definition_version) FROM funnel_step_daily
	WHERE tutorial_id = $1 AND cohort_day BETWEEN $2::date AND $3::date`

func (s PgStore) definition(ctx context.Context, tutorialID, from, to string) (*int, error) {
	var v *int
	if err := s.DB.QueryRow(ctx, latestDefinition, tutorialID, from, to).Scan(&v); err != nil {
		return nil, err
	}
	return v, nil
}

// stepTotals sums entered and completed per step over the range, for one
// definition version only (mixing versions would double count a user).
func (s PgStore) stepTotals(ctx context.Context, tutorialID string, ver int, from, to string) (map[int][2]int, []int, error) {
	rows, err := s.DB.Query(ctx, `SELECT step_index, sum(entered_users)::int, sum(completed_users)::int
		FROM funnel_step_daily
		WHERE tutorial_id = $1 AND definition_version = $2 AND cohort_day BETWEEN $3::date AND $4::date
		GROUP BY step_index ORDER BY step_index`, tutorialID, ver, from, to)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	totals := map[int][2]int{}
	var order []int
	for rows.Next() {
		var idx, ent, comp int
		if err := rows.Scan(&idx, &ent, &comp); err != nil {
			return nil, nil, err
		}
		totals[idx] = [2]int{ent, comp}
		order = append(order, idx)
	}
	return totals, order, rows.Err()
}

// FunnelSteps implements Store.
func (s PgStore) FunnelSteps(ctx context.Context, tutorialID, from, to string) (*int, []StepRow, error) {
	ver, err := s.definition(ctx, tutorialID, from, to)
	if err != nil || ver == nil {
		return nil, nil, err
	}
	totals, order, err := s.stepTotals(ctx, tutorialID, *ver, from, to)
	if err != nil {
		return nil, nil, err
	}
	out := make([]StepRow, 0, len(order))
	for _, idx := range order {
		t := totals[idx]
		out = append(out, StepRow{StepIndex: idx, Entered: t[0], Completed: t[1], Conversion: ratio(t[1], t[0])})
	}
	return ver, out, nil
}

// DropOffs implements Store. FromUsers is the users that completed the from
// step (what the rollup job counts as reached); the stored funnel_dropoff
// sum gives DropOffUsers, and ToUsers is the remainder.
func (s PgStore) DropOffs(ctx context.Context, tutorialID, from, to string) (*int, []DropOffRow, error) {
	ver, err := s.definition(ctx, tutorialID, from, to)
	if err != nil || ver == nil {
		return nil, nil, err
	}
	totals, _, err := s.stepTotals(ctx, tutorialID, *ver, from, to)
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT from_step_index, max(to_step_index), sum(drop_off_users)::int
		FROM funnel_dropoff
		WHERE tutorial_id = $1 AND definition_version = $2 AND cohort_day BETWEEN $3::date AND $4::date
		GROUP BY from_step_index ORDER BY from_step_index`, tutorialID, *ver, from, to)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []DropOffRow
	for rows.Next() {
		var fromIdx, drop int
		var toIdx *int
		if err := rows.Scan(&fromIdx, &toIdx, &drop); err != nil {
			return nil, nil, err
		}
		if toIdx == nil {
			continue
		}
		out = append(out, BuildDropOff(fromIdx, *toIdx, totals[fromIdx][1], drop))
	}
	return ver, out, rows.Err()
}

// BuildDropOff derives one row from the users that reached the from step and
// the stored drop count: drop_off_users = from - to, never negative, and the
// rate is null when nobody reached the from step.
func BuildDropOff(fromStep, toStep, fromUsers, dropped int) DropOffRow {
	if dropped > fromUsers {
		dropped = fromUsers
	}
	to := fromUsers - dropped
	return DropOffRow{FromStep: fromStep, ToStep: toStep, FromUsers: fromUsers, ToUsers: to,
		DropOffUsers: dropped, ConversionRate: ratio(to, fromUsers)}
}

// SegmentCounts implements Store: head counts of the newest segment rule
// version on the day (the latest computed day when day is empty).
func (s PgStore) SegmentCounts(ctx context.Context, day string) (SegmentCounts, error) {
	res := SegmentCounts{Counts: zeroed(Segments), DayBasisCounts: zeroed(DayBases)}
	var d time.Time
	var ver int
	var err error
	if day == "" {
		err = s.DB.QueryRow(ctx, `SELECT computed_day, segment_rule_version FROM user_engagement_segment
			ORDER BY computed_day DESC, segment_rule_version DESC LIMIT 1`).Scan(&d, &ver)
	} else {
		err = s.DB.QueryRow(ctx, `SELECT computed_day, segment_rule_version FROM user_engagement_segment
			WHERE computed_day = $1::date ORDER BY segment_rule_version DESC LIMIT 1`, day).Scan(&d, &ver)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		res.Day = day
		return res, nil
	}
	if err != nil {
		return res, err
	}
	res.Day, res.SegmentRuleVersion = d.Format(dayLayout), &ver
	rows, err := s.DB.Query(ctx, `SELECT segment, day_basis, count(*)::int, max(computed_at)
		FROM user_engagement_segment WHERE computed_day = $1::date AND segment_rule_version = $2
		GROUP BY segment, day_basis`, res.Day, ver)
	if err != nil {
		return res, err
	}
	defer rows.Close()
	for rows.Next() {
		var seg, basis string
		var n int
		var at time.Time
		if err := rows.Scan(&seg, &basis, &n, &at); err != nil {
			return res, err
		}
		res.Counts[seg] += n
		res.DayBasisCounts[basis] += n
		if res.ComputedAt == nil || at.After(*res.ComputedAt) {
			a := at
			res.ComputedAt = &a
		}
	}
	return res, rows.Err()
}

func zeroed(keys []string) map[string]int {
	m := make(map[string]int, len(keys))
	for _, k := range keys {
		m[k] = 0
	}
	return m
}

// LatestRuns implements Store: the most recent run of each job.
func (s PgStore) LatestRuns(ctx context.Context) ([]JobRun, error) {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT ON (job_name) job_name, run_day_utc, status, started_at, finished_at
		FROM rollup_run ORDER BY job_name, run_day_utc DESC, started_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []JobRun
	for rows.Next() {
		var j JobRun
		var day time.Time
		if err := rows.Scan(&j.JobName, &day, &j.Status, &j.StartedAt, &j.FinishedAt); err != nil {
			return nil, err
		}
		j.RunDayUTC = day.Format(dayLayout)
		out = append(out, j)
	}
	return out, rows.Err()
}
