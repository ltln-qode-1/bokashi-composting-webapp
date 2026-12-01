package store_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// TestLearnerCompletedSetPostgres needs a migrated database and is skipped
// when DATABASE_URL is unset.
func TestLearnerCompletedSetPostgres(t *testing.T) {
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
	q := store.New(pool)

	user := "cs-test-" + uuid.NewString()
	other := "cs-test-" + uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM learner_completions WHERE user_id = ANY($1)", []string{user, other})
	})

	empty, err := q.LearnerCompletedSet(ctx, user)
	if err != nil || len(empty.TutorialIDs) != 0 || len(empty.Steps) != 0 {
		t.Fatalf("empty learner: %+v err=%v", empty, err)
	}

	const insert = `INSERT INTO learner_completions (user_id, kind, tutorial_id, step_id, completed_at, source_event_id)
		VALUES ($1, $2, $3, $4, $5, $6)`
	now := time.Now()
	for _, r := range [][4]string{
		{user, "tutorial_completed", "tut_abcd1234", ""},
		{user, "step_completed", "tut_abcd1234", "stp_abcd1234"},
		{user, "step_completed", "tut_efgh5678", "stp_efgh5678"},
		{other, "tutorial_completed", "tut_zzzz9999", ""},
	} {
		if _, err := pool.Exec(ctx, insert, r[0], r[1], r[2], r[3], now, uuid.New()); err != nil {
			t.Fatal(err)
		}
	}

	got, err := q.LearnerCompletedSet(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.TutorialIDs) != 1 || got.TutorialIDs[0] != "tut_abcd1234" {
		t.Fatalf("tutorial ids = %v", got.TutorialIDs)
	}
	if len(got.Steps) != 2 || got.Steps[0] != (store.StepRef{TutorialID: "tut_abcd1234", StepID: "stp_abcd1234"}) {
		t.Fatalf("steps = %v", got.Steps)
	}
}
