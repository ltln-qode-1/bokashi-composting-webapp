package store_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestEventStorePostgres needs a migrated database (make migrate) and is
// skipped when DATABASE_URL is unset.
func TestEventStorePostgres(t *testing.T) {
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

	user := "es-test-" + uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM event_store WHERE user_id = $1", user)
	})

	const insert = `INSERT INTO event_store (event_id, event_ts, event_name, user_id) VALUES ($1, $2, $3, $4)`
	add := func(ts time.Time, name, uid string) error {
		_, err := pool.Exec(ctx, insert, uuid.New(), ts, name, uid)
		return err
	}
	now := time.Now().UTC()
	nextMonth := time.Date(now.Year(), now.Month()+1, 1, 12, 0, 0, 0, time.UTC)

	if err := add(now, "recommendation_shown", user); err != nil {
		t.Fatalf("current month insert: %v", err)
	}
	if err := add(nextMonth, "recommendation_clicked", user); err != nil {
		t.Fatalf("next month insert: %v", err)
	}
	if err := add(now, "not_an_event", user); err == nil {
		t.Fatal("unknown event_name should be rejected")
	}
	if err := add(now, "page_view", longString(201)); err == nil {
		t.Fatal("user_id over 200 chars should be rejected")
	}
	if err := add(time.Date(now.Year()+5, 1, 1, 0, 0, 0, 0, time.UTC), "page_view", user); err == nil {
		t.Fatal("insert with no matching partition should error (no DEFAULT partition)")
	}

	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM pg_inherits WHERE inhparent = 'event_store'::regclass").Scan(&n); err != nil || n < 2 {
		t.Fatalf("partitions = %d err=%v", n, err)
	}
	var udt string
	if err := pool.QueryRow(ctx, "SELECT udt_name FROM information_schema.columns WHERE table_name = 'event_store' AND column_name = 'user_id'").Scan(&udt); err != nil || udt != "text" {
		t.Fatalf("user_id type = %q err=%v", udt, err)
	}
}

func longString(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'a'
	}
	return string(b)
}
