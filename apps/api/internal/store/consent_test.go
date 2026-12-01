package store_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestConsentTablesPostgres needs a migrated database (make migrate) and is
// skipped when DATABASE_URL is unset.
func TestConsentTablesPostgres(t *testing.T) {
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

	user := "consent-test-" + uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM consent_current WHERE user_id = $1", user)
		_, _ = pool.Exec(context.Background(), "DELETE FROM marketing_objection WHERE user_id = $1", user)
	})

	const insertEvent = `INSERT INTO consent_event (consent_event_id, user_id, purpose, decision, source, policy_version)
		VALUES ($1, $2, $3, $4, $5, 'v1')`
	eventID := uuid.New()
	if _, err := pool.Exec(ctx, insertEvent, eventID, user, "marketing_email", "rejected", "settings"); err != nil {
		t.Fatalf("valid consent_event: %v", err)
	}
	if _, err := pool.Exec(ctx, insertEvent, uuid.New(), user, "bogus", "rejected", "settings"); err == nil {
		t.Fatal("unknown purpose should be rejected")
	}
	if _, err := pool.Exec(ctx, insertEvent, uuid.New(), user, "analytics", "maybe", "settings"); err == nil {
		t.Fatal("unknown decision should be rejected")
	}
	if _, err := pool.Exec(ctx, insertEvent, uuid.New(), "", "analytics", "granted", "settings"); err == nil {
		t.Fatal("empty user_id should be rejected")
	}
	if _, err := pool.Exec(ctx, insertEvent, uuid.New(), strings.Repeat("u", 201), "analytics", "granted", "settings"); err == nil {
		t.Fatal("201-char user_id should be rejected")
	}

	if _, err := pool.Exec(ctx, "UPDATE consent_event SET decision = 'granted' WHERE consent_event_id = $1", eventID); err == nil {
		t.Fatal("consent_event UPDATE should be rejected")
	}
	if _, err := pool.Exec(ctx, "DELETE FROM consent_event WHERE consent_event_id = $1", eventID); err == nil {
		t.Fatal("consent_event DELETE should be rejected")
	}

	const upsert = `INSERT INTO consent_current (user_id, purpose, decision, consent_event_id, policy_version)
		VALUES ($1, $2, $3, $4, 'v1')
		ON CONFLICT (user_id, purpose) DO UPDATE SET decision = EXCLUDED.decision, consent_event_id = EXCLUDED.consent_event_id`
	if _, err := pool.Exec(ctx, upsert, user, "marketing_email", "rejected", eventID); err != nil {
		t.Fatalf("consent_current upsert: %v", err)
	}
	if _, err := pool.Exec(ctx, upsert, user, "marketing_email", "granted", uuid.New()); err != nil {
		t.Fatalf("consent_current second upsert: %v", err)
	}
	var count int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM consent_current WHERE user_id = $1", user).Scan(&count); err != nil || count != 1 {
		t.Fatalf("consent_current count = %d err=%v", count, err)
	}

	const objection = `INSERT INTO marketing_objection (user_id, source) VALUES ($1, 'settings')`
	if _, err := pool.Exec(ctx, objection, user); err != nil {
		t.Fatalf("marketing_objection: %v", err)
	}
	if _, err := pool.Exec(ctx, objection, user); err == nil {
		t.Fatal("duplicate marketing_objection should be rejected")
	}
	if _, err := pool.Exec(ctx, objection, strings.Repeat("u", 201)); err == nil {
		t.Fatal("201-char user_id should be rejected")
	}
}
