package store_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestEventStoreOnConflictDedupPostgres probes that INSERT ... ON CONFLICT
// (event_id, event_ts) DO NOTHING works on the partitioned event_store parent
// (BCW-218). It needs a migrated database and is skipped when DATABASE_URL is
// unset.
func TestEventStoreOnConflictDedupPostgres(t *testing.T) {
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

	user := "es-dedup-" + uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM event_store WHERE user_id = $1", user)
	})

	const insert = `INSERT INTO event_store (event_id, event_ts, event_name, user_id)
		VALUES ($1, $2, 'page_view', $3)
		ON CONFLICT (event_id, event_ts) DO NOTHING
		RETURNING event_id`
	// add reports whether the insert returned a row.
	add := func(id uuid.UUID, ts time.Time) (bool, error) {
		var got uuid.UUID
		err := pool.QueryRow(ctx, insert, id, ts, user).Scan(&got)
		if errors.Is(err, pgx.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}

	now := time.Now().UTC()
	nextMonth := time.Date(now.Year(), now.Month()+1, 1, 12, 0, 0, 0, time.UTC)
	id := uuid.New()

	if ok, err := add(id, now); err != nil || !ok {
		t.Fatalf("first insert: returned=%v err=%v", ok, err)
	}
	if ok, err := add(id, now); err != nil || ok {
		t.Fatalf("retry with same event_id and event_ts must return no row: returned=%v err=%v", ok, err)
	}
	if ok, err := add(id, now.Add(time.Millisecond)); err != nil || !ok {
		t.Fatalf("same event_id with a different event_ts in the same partition must not collapse: returned=%v err=%v", ok, err)
	}

	other := uuid.New()
	if ok, err := add(other, nextMonth); err != nil || !ok {
		t.Fatalf("next-month partition insert: returned=%v err=%v", ok, err)
	}
	if ok, err := add(other, nextMonth); err != nil || ok {
		t.Fatalf("retry in the next-month partition must return no row: returned=%v err=%v", ok, err)
	}
	if ok, err := add(other, now); err != nil || !ok {
		t.Fatalf("same event_id across partitions must not collapse: returned=%v err=%v", ok, err)
	}

	var n int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM event_store WHERE user_id = $1", user).Scan(&n); err != nil || n != 5 {
		t.Fatalf("rows = %d err=%v, want 5", n, err)
	}

	// ON CONFLICT does not swallow a missing partition: the error must name it.
	far := time.Date(now.Year()+5, 1, 1, 0, 0, 0, 0, time.UTC)
	_, err = add(uuid.New(), far)
	if err == nil {
		t.Fatal("insert outside every partition should error")
	}
	if !strings.Contains(err.Error(), "no partition of relation") {
		t.Fatalf("unclear error for missing partition: %v", err)
	}
}
