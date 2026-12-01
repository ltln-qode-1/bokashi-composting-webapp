package funnel_test

import (
	"context"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/funnel"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// TestComputePostgres needs a migrated database (make migrate) and is skipped
// when DATABASE_URL is unset. Events sit at the start of the current month
// plus a few days so they fall into an existing event_store partition.
func TestComputePostgres(t *testing.T) {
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

	now := time.Now().UTC()
	day0 := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	// Entry at 10:00 UTC on the 2nd; far enough from midnight for any test zone.
	entry := day0.AddDate(0, 0, 1).Add(10 * time.Hour)
	cohort := entry.Format("2006-01-02")

	prefix := "fn-test-" + uuid.NewString() + "-"
	users := map[string]bool{}
	uid := func(n string) string { u := prefix + n; users[u] = true; return u }
	t.Cleanup(func() {
		for u := range users {
			_, _ = pool.Exec(context.Background(), "DELETE FROM event_store WHERE user_id = $1", u)
			_, _ = pool.Exec(context.Background(), "DELETE FROM consent_current WHERE user_id = $1", u)
		}
	})

	consent := func(u, decision string) {
		_, err := pool.Exec(ctx, `INSERT INTO consent_current (user_id, purpose, decision, consent_event_id, policy_version)
			VALUES ($1, 'analytics', $2, $3, 'v1')`, u, decision, uuid.New())
		if err != nil {
			t.Fatal(err)
		}
	}
	targets := []string{"3D_Setup_Layer1", "3D_Setup_Layer2", "3D_Setup_Layer3"}
	add := func(u *string, step int, at time.Time) {
		_, err := pool.Exec(ctx, `INSERT INTO event_store (event_id, event_ts, event_name, user_id, feature_target)
			VALUES ($1, $2, 'step_complete', $3, $4)`, uuid.New(), at, u, targets[step])
		if err != nil {
			t.Fatal(err)
		}
	}
	h := time.Hour

	done, drop, ooo, nocons, dup := uid("done"), uid("drop"), uid("ooo"), uid("nocons"), uid("dup")
	for _, u := range []string{done, drop, ooo, dup} {
		consent(u, "granted")
	}
	consent(nocons, "withdrawn")

	add(&done, 0, entry)
	add(&done, 1, entry.Add(h))
	add(&done, 2, entry.Add(2*h))

	add(&drop, 0, entry)
	add(&drop, 1, entry.Add(h))

	add(&ooo, 0, entry)
	add(&ooo, 1, entry.Add(3*h))
	add(&ooo, 2, entry.Add(h))

	add(&nocons, 0, entry)
	add(&nocons, 1, entry.Add(h))
	add(&nocons, 2, entry.Add(2*h))

	add(&dup, 0, entry)
	add(&dup, 0, entry.Add(h))
	add(&dup, 1, entry.Add(2*h))

	// Anonymous rows never count.
	add(nil, 0, entry)

	steps := []funnel.Step{
		{EventName: "step_complete", FeatureTarget: targets[0]},
		{EventName: "step_complete", FeatureTarget: targets[1]},
		{EventName: "step_complete", FeatureTarget: targets[2]},
	}
	got, err := funnel.Compute(ctx, store.New(pool), steps, cohort, cohort)
	if err != nil {
		t.Fatal(err)
	}
	// The test database may hold other consented learners with the same
	// targets on this day, so only a clean day gives exact counts; the
	// per-test users are the only ones seeded on the 2nd by this test.
	want := []funnel.StepCount{
		{CohortDay: cohort, StepIndex: 0, Entered: 4, Completed: 4},
		{CohortDay: cohort, StepIndex: 1, Entered: 4, Completed: 4},
		{CohortDay: cohort, StepIndex: 2, Entered: 4, Completed: 1},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
