package funnelrollup_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/funnel"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/funnelrollup"
)

// TestRunOnceIdempotentPostgres needs a migrated database and is skipped when
// DATABASE_URL is unset. It uses its own tutorial id, so other rows are untouched.
func TestRunOnceIdempotentPostgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping Postgres integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	tutorial := "rollup-test-" + uuid.NewString()
	user := tutorial + "-u"
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM funnel_step_daily WHERE tutorial_id = $1`, tutorial)
		_, _ = pool.Exec(bg, `DELETE FROM funnel_dropoff WHERE tutorial_id = $1`, tutorial)
		_, _ = pool.Exec(bg, `DELETE FROM event_store WHERE user_id = $1`, user)
		_, _ = pool.Exec(bg, `DELETE FROM consent_current WHERE user_id = $1`, user)
	})

	// Run on the 5th of the current month so cohort day 2 is in the window
	// and in an existing event_store partition.
	now := time.Now().UTC()
	runAt := time.Date(now.Year(), now.Month(), 5, 3, 0, 0, 0, time.UTC)
	entry := time.Date(now.Year(), now.Month(), 2, 10, 0, 0, 0, time.UTC)

	if _, err := pool.Exec(ctx, `INSERT INTO consent_current (user_id, purpose, decision, consent_event_id, policy_version)
		VALUES ($1, 'analytics', 'granted', $2, 'v1')`, user, uuid.New()); err != nil {
		t.Fatal(err)
	}
	addEvent := func(target string, at time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `INSERT INTO event_store (event_id, event_ts, event_name, user_id, feature_target)
			VALUES ($1, $2, 'step_complete', $3, $4)`, uuid.New(), at, user, target); err != nil {
			t.Fatal(err)
		}
	}
	addEvent("3D_Setup_Layer1", entry)

	job := &funnelrollup.Job{
		Pool: pool,
		Now:  func() time.Time { return runAt },
		Definitions: []funnelrollup.Definition{{
			TutorialID: tutorial, Version: 1, StepVersion: 1,
			Steps: []funnel.Step{
				{EventName: "step_complete", FeatureTarget: "3D_Setup_Layer1"},
				{EventName: "step_complete", FeatureTarget: "3D_Setup_Layer2"},
			},
		}},
	}

	snapshot := func() (steps, drops string) {
		t.Helper()
		if err := pool.QueryRow(ctx, `SELECT
			COALESCE((SELECT string_agg(cohort_day || ':' || step_index || ':' || entered_users || ':' || completed_users, ',' ORDER BY cohort_day, step_index)
				FROM funnel_step_daily WHERE tutorial_id = $1), ''),
			COALESCE((SELECT string_agg(cohort_day || ':' || from_step_index || ':' || drop_off_users, ',' ORDER BY cohort_day, from_step_index)
				FROM funnel_dropoff WHERE tutorial_id = $1), '')`, tutorial).Scan(&steps, &drops); err != nil {
			t.Fatal(err)
		}
		return
	}

	if _, ran, err := job.RunOnce(ctx); err != nil || !ran {
		t.Fatalf("first run: ran=%v err=%v", ran, err)
	}
	steps1, drops1 := snapshot()
	day := entry.Format("2006-01-02")
	if want := day + ":1:1:0"; !strings.Contains(steps1, want) {
		t.Fatalf("step rows %q lack %q", steps1, want)
	}
	if want := day + ":0:1"; !strings.Contains(drops1, want) {
		t.Fatalf("drop-off rows %q lack %q", drops1, want)
	}

	if _, _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if steps2, drops2 := snapshot(); steps2 != steps1 || drops2 != drops1 {
		t.Fatalf("second run changed rows:\n%s | %s\n%s | %s", steps1, drops1, steps2, drops2)
	}

	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM rollup_run WHERE job_name = $1 AND run_day_utc = $2::date`,
		funnelrollup.JobName, runAt.Format("2006-01-02")).Scan(&status); err != nil || status != "succeeded" {
		t.Fatalf("rollup_run status=%q err=%v", status, err)
	}

	// A late step event inside the window changes the next run's counts.
	addEvent("3D_Setup_Layer2", entry.Add(time.Hour))
	if _, _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	steps3, drops3 := snapshot()
	if steps3 == steps1 || !strings.Contains(steps3, day+":1:1:1") || !strings.Contains(drops3, day+":0:0") {
		t.Fatalf("late event not picked up: %s | %s", steps3, drops3)
	}
}
