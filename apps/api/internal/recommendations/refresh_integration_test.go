package recommendations

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestScoreRankerPostgres needs a migrated database and is skipped when
// DATABASE_URL is unset. It runs inside a transaction that is rolled back.
func TestScoreRankerPostgres(t *testing.T) {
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
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	suffix := uuid.NewString()
	one, two := "rk-one-"+suffix, "rk-two-"+suffix
	const tutA, tutB = "tut_aaaaaaaa", "tut_bbbbbbbb"
	now := time.Now().UTC()

	event := func(user, name, tut, step string, ago time.Duration) {
		t.Helper()
		if _, err := tx.Exec(ctx, `INSERT INTO event_store (event_id, event_ts, event_name, user_id, properties)
			VALUES ($1, $2, $3, $4, jsonb_build_object('tutorialId', $5::text, 'stepId', $6::text))`,
			uuid.NewString(), now.Add(-ago), name, user, tut, step); err != nil {
			t.Fatal(err)
		}
	}
	event(one, "view_3d_step", tutA, "stpA1", time.Hour)
	event(two, "view_3d_step", tutB, "stpB1", time.Hour)
	// user two also finished tutorial A: it must not be offered to them.
	event(two, "view_3d_step", tutA, "stpA1", 2*time.Hour)
	if _, err := tx.Exec(ctx, `INSERT INTO learner_completions (user_id, kind, tutorial_id, completed_at, source_event_id)
		VALUES ($1, 'tutorial_completed', $2, $3, $4)`, two, tutA, now.Add(-time.Hour), uuid.NewString()); err != nil {
		t.Fatal(err)
	}

	cands := []Item{
		{ContentType: "tutorial", ContentID: tutA, ContentVersion: 1},
		{ContentType: "tutorial", ContentID: tutB, ContentVersion: 1},
	}
	got, err := ScoreRanker(ctx, tx, now, []string{one, two}, cands)
	if err != nil {
		t.Fatal(err)
	}
	if len(got[one]) == 0 || got[one][0].ContentID != tutA {
		t.Errorf("user one slate %v", ids(got[one]))
	}
	if len(got[two]) == 0 || got[two][0].ContentID != tutB {
		t.Errorf("user two slate %v", ids(got[two]))
	}
	for _, it := range got[two] {
		if it.ContentID == tutA {
			t.Errorf("completed tutorial offered to user two: %v", ids(got[two]))
		}
	}
}
