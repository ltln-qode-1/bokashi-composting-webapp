package store_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestGamificationTablesPostgres needs a migrated database (make migrate) and
// is skipped when DATABASE_URL is unset. Applying and rolling the migration
// back is covered by `goose up` / `goose down` in make migrate.
func TestGamificationTablesPostgres(t *testing.T) {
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

	user := "gam-test-" + uuid.NewString()
	acct := "tz-test-" + uuid.NewString()
	ruleID, versionID := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO gam_rules (id, kind, key) VALUES ($1, 'badge', $2)`, ruleID, "t-"+ruleID.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO gam_rule_versions (id, rule_id, version, status, body, schema_version) VALUES ($1, $2, 1, 'published', '{"a":1}', '1')`, versionID, ruleID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, "DELETE FROM gam_awards WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM gam_rule_state WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM gam_rule_versions WHERE id = $1", versionID)
		_, _ = pool.Exec(c, "DELETE FROM gam_rules WHERE id = $1", ruleID)
	})

	award := func(key, uid string) error {
		_, err := pool.Exec(ctx, `INSERT INTO gam_awards (id, user_id, rule_id, rule_version_id, award_key, reward_snapshot, awarded_at) VALUES ($1, $2, $3, $4, $5, '{"type":"badge"}', now())`, uuid.New(), uid, ruleID, versionID, key)
		return err
	}
	if err := award("k1", user); err != nil {
		t.Fatalf("first award: %v", err)
	}
	if err := award("k1", user); err == nil {
		t.Fatal("duplicate (user_id, rule_id, award_key) should be rejected")
	}
	if err := award("k2", user); err != nil {
		t.Fatalf("different award_key should be accepted: %v", err)
	}
	if err := award("k3", strings.Repeat("a", 201)); err == nil {
		t.Fatal("user_id over 200 chars should be rejected")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO gam_rule_state (user_id, rule_id, rule_version_id, evaluated_through) VALUES ($1, $2, $3, now())`, user, ruleID, versionID); err != nil {
		t.Fatalf("rule state: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO gam_rule_state (user_id, rule_id, rule_version_id, evaluated_through) VALUES ($1, $2, $3, now())`, user, ruleID, versionID); err == nil {
		t.Fatal("gam_rule_state primary key (user_id, rule_id) should reject a duplicate")
	}
	if _, err := pool.Exec(ctx, `UPDATE gam_rule_versions SET body = '{"a":2}' WHERE id = $1`, versionID); err == nil {
		t.Fatal("body of a published rule version must be immutable")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM gam_rules WHERE id = $1`, ruleID); err == nil {
		t.Fatal("hard delete of a rule with awards must be refused (ON DELETE NO ACTION)")
	}

	const tz = `INSERT INTO account_timezone_change (account_id, timezone, effective_from) VALUES ($1, 'Asia/Ho_Chi_Minh', '2026-01-01')`
	if _, err := pool.Exec(ctx, tz, acct); err != nil {
		t.Fatalf("timezone change: %v", err)
	}
	if _, err := pool.Exec(ctx, tz, acct); err == nil {
		t.Fatal("duplicate (account_id, effective_from) should be rejected")
	}
	if _, err := pool.Exec(ctx, `UPDATE account_timezone_change SET timezone = 'UTC' WHERE account_id = $1`, acct); err == nil {
		t.Fatal("account_timezone_change must be append-only (update)")
	}
	if _, err := pool.Exec(ctx, `DELETE FROM account_timezone_change WHERE account_id = $1`, acct); err == nil {
		t.Fatal("account_timezone_change must be append-only (delete)")
	}
}
