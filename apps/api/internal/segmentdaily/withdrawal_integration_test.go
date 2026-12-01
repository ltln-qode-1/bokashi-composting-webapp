package segmentdaily_test

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consentjobs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/segmentdaily"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// TestWithdrawalDeletesSegmentsPostgres needs a migrated database and is
// skipped when DATABASE_URL is unset.
func TestWithdrawalDeletesSegmentsPostgres(t *testing.T) {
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
	repo := consent.NewPgRepo(pool, q)

	user := "seg-wd-" + uuid.NewString()
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = pool.Exec(bg, `DELETE FROM user_engagement_segment WHERE user_id = $1`, user)
		_, _ = pool.Exec(bg, `DELETE FROM consent_current WHERE user_id = $1`, user)
		_, _ = pool.Exec(bg, `DELETE FROM consent_side_effect_job WHERE user_id = $1`, user)
	})
	count := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM user_engagement_segment WHERE user_id = $1`, user).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Marketing push stays granted, so only the analytics withdrawal can
	// trigger the deletion.
	if _, err := repo.Apply(ctx, user, "api", "v1", map[string]string{"analytics": "granted", "marketing_push": "granted"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_engagement_segment (user_id, segment_rule_version, segment, day_basis, computed_day)
		VALUES ($1, $2, 'engaged', 'utc_fallback', current_date)`, user, segmentdaily.RuleVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Apply(ctx, user, "api", "v1", map[string]string{"analytics": "withdrawn"}); err != nil {
		t.Fatal(err)
	}

	w := &consentjobs.Worker{Pool: pool, Queries: q, Cleaner: segmentdaily.Cleaner{DB: pool, Gate: q}}
	for i := 0; i < 2; i++ { // the second run proves idempotence
		if _, err := w.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := count(); n != 0 {
		t.Fatalf("segment rows after withdrawal = %d; want 0", n)
	}
}
