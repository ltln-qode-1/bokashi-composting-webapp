package segmentdaily_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/segmentdaily"
)

// TestRunOnceIdempotentPostgres needs a migrated database and is skipped when
// DATABASE_URL is unset.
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

	const granted, withdrawn, none = "seg-it-granted", "seg-it-withdrawn", "seg-it-none"
	now := time.Now().UTC()
	clean := func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM user_engagement_segment WHERE user_id LIKE 'seg-it-%'`)
		_, _ = pool.Exec(bg, `DELETE FROM consent_current WHERE user_id LIKE 'seg-it-%'`)
		_, _ = pool.Exec(bg, `DELETE FROM event_store WHERE user_id LIKE 'seg-it-%'`)
	}
	clean()
	t.Cleanup(clean)

	for _, c := range []struct{ user, decision string }{{granted, "granted"}, {withdrawn, "withdrawn"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO consent_current (user_id, purpose, decision, consent_event_id, policy_version)
			VALUES ($1, $2, $3, gen_random_uuid(), 'v1')`, c.user, segmentdaily.Purpose, c.decision); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO event_store (event_id, event_ts, event_name, user_id)
		VALUES (gen_random_uuid(), $1, 'page_view', $2)`, now.Add(-30*time.Hour), granted); err != nil {
		t.Skipf("no event_store partition for the test event: %v", err)
	}
	// A stale row for the withdrawn learner must go in the same run.
	if _, err := pool.Exec(ctx, `INSERT INTO user_engagement_segment (user_id, segment_rule_version, segment, day_basis, computed_day)
		VALUES ($1, $2, 'engaged', 'utc_fallback', current_date)`, withdrawn, segmentdaily.RuleVersion); err != nil {
		t.Fatal(err)
	}

	job := &segmentdaily.Job{Pool: pool, Hour: 3, Minute: 30, Now: func() time.Time { return now }}
	if _, err := job.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}

	segment := func(user string) string {
		t.Helper()
		var s, basis string
		err := pool.QueryRow(ctx, `SELECT COALESCE(max(segment), ''), COALESCE(max(day_basis), '')
			FROM user_engagement_segment WHERE user_id = $1`, user).Scan(&s, &basis)
		if err != nil {
			t.Fatal(err)
		}
		if s != "" && basis != "utc_fallback" {
			t.Fatalf("%s day_basis = %q, want utc_fallback", user, basis)
		}
		return s
	}
	if got := segment(granted); got != segmentdaily.SegmentEngaged {
		t.Fatalf("granted learner segment = %q, want engaged", got)
	}
	if got := segment(withdrawn); got != "" {
		t.Fatalf("withdrawn learner still has segment %q", got)
	}
	if got := segment(none); got != "" {
		t.Fatalf("learner without consent has segment %q", got)
	}

	res, err := job.RunOnce(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Written != 0 || res.Deleted != 0 {
		t.Fatalf("second run changed rows: %+v", res)
	}
	var status string
	if err := pool.QueryRow(ctx, `SELECT status FROM rollup_run WHERE job_name = $1 AND run_day_utc = $2::date`,
		segmentdaily.JobName, now.Format("2006-01-02")).Scan(&status); err != nil || status != "succeeded" {
		t.Fatalf("rollup_run status = %q, err %v", status, err)
	}
}
