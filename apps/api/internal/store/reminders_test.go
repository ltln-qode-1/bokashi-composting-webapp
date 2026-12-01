package store_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestRemindersPostgres needs a migrated database (make migrate) and is
// skipped when DATABASE_URL is unset.
func TestRemindersPostgres(t *testing.T) {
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

	rule := "rr-test-" + uuid.NewString()
	user := "rem-test-" + uuid.NewString()
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, "DELETE FROM reminder_delivery WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM pending_reminder WHERE rule_id = $1", rule)
		_, _ = pool.Exec(c, "DELETE FROM reminder_sequence WHERE rule_id = $1", rule)
		_, _ = pool.Exec(c, "DELETE FROM reminder_rule_version WHERE rule_id = $1", rule)
		_, _ = pool.Exec(c, "DELETE FROM reminder_rule WHERE rule_id = $1", rule)
	})

	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	mustExec(`INSERT INTO reminder_rule (rule_id, name, category, created_by) VALUES ($1, 'n', 'c', 'admin')`, rule)
	mustExec(`INSERT INTO reminder_rule_version (rule_id, version, definition, created_by) VALUES ($1, 1, '{}', 'admin')`, rule)
	mustExec(`INSERT INTO reminder_sequence (rule_id, version, seq_no, delay_seconds, channel, template_key) VALUES ($1, 1, 1, 60, 'email', 't')`, rule)

	const insert = `INSERT INTO pending_reminder (user_id, rule_id, rule_version, seq_no, category, dedup_key, status, cancel_reason, due_at)
		VALUES ($1, $2, 1, 1, 'c', $3, $4, $5, $6)`
	now := time.Now()
	add := func(key, status string, reason any) (string, error) {
		var id string
		err := pool.QueryRow(ctx, insert+" RETURNING reminder_id", user, rule, key, status, reason, now).Scan(&id)
		return id, err
	}

	id, err := add("k1", "pending", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := add("k1", "pending", nil); err == nil {
		t.Fatal("duplicate dedup_key should be rejected")
	}
	for _, s := range []string{"deferred", "sending", "sent", "dropped_cap", "dropped_quiet", "send_failed", "exhausted"} {
		if _, err := add("s-"+s, s, nil); err != nil {
			t.Fatalf("status %s: %v", s, err)
		}
	}
	if _, err := add("bad-status", "queued", nil); err == nil {
		t.Fatal("unknown status should be rejected")
	}
	for _, r := range []string{"step_completed", "tutorial_completed", "category_silenced", "no_consent", "rule_disabled", "rule_superseded", "tutorial_unpublished", "manual"} {
		if _, err := add("c-"+r, "cancelled", r); err != nil {
			t.Fatalf("cancel_reason %s: %v", r, err)
		}
	}
	if _, err := add("bad-reason", "cancelled", "preference_disabled"); err == nil {
		t.Fatal("preference_disabled should be rejected")
	}

	mustExec(`INSERT INTO reminder_delivery (reminder_id, user_id, attempt_no, outcome) VALUES ($1, $2, 1, 'sent')`, id, user)
	if _, err := pool.Exec(ctx, `INSERT INTO reminder_delivery (reminder_id, user_id, attempt_no, outcome) VALUES ($1, $2, 1, 'failed')`, id, user); err == nil {
		t.Fatal("duplicate (reminder_id, attempt_no) should be rejected")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO reminder_delivery (reminder_id, user_id, attempt_no, outcome) VALUES ($1, '', 2, 'sent')`, id); err == nil {
		t.Fatal("empty user_id should be rejected")
	}

	var n int
	err = pool.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE indexname IN ('ix_pr_due','ix_pr_cancel_step','ix_pr_cancel_tutorial','ix_rd_cap')`).Scan(&n)
	if err != nil || n != 4 {
		t.Fatalf("partial indexes = %d err=%v", n, err)
	}
}
