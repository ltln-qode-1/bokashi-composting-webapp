package consent

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// TestPgRepoPostgres needs a migrated database (make migrate) and is skipped
// when DATABASE_URL is unset. consent_event is append-only, so its rows for
// the throwaway user stay behind; consent_current is cleaned up.
func TestPgRepoPostgres(t *testing.T) {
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
	repo := NewPgRepo(pool, q)

	user := "consent-api-test-" + uuid.NewString()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM consent_current WHERE user_id = $1", user)
	})
	events := func() int {
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM consent_event WHERE user_id = $1", user).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	allowed, err := Allowed(ctx, q, user, "analytics")
	if err != nil || allowed {
		t.Fatalf("Allowed with no row = %v, %v; want false", allowed, err)
	}

	all := map[string]string{}
	for _, p := range Purposes {
		all[p] = Granted
	}
	n, err := repo.Apply(ctx, user, "api", "v1", all)
	if err != nil || n != len(Purposes) || events() != len(Purposes) {
		t.Fatalf("accept all: changed=%d events=%d err=%v", n, events(), err)
	}
	allowed, err = Allowed(ctx, q, user, "analytics")
	if err != nil || !allowed {
		t.Fatalf("Allowed after grant = %v, %v; want true", allowed, err)
	}

	n, err = repo.Apply(ctx, user, "api", "v1", all)
	if err != nil || n != 0 || events() != len(Purposes) {
		t.Fatalf("repeat: changed=%d events=%d err=%v", n, events(), err)
	}

	n, err = repo.Apply(ctx, user, "settings", "v1", map[string]string{"analytics": Withdrawn, "marketing_push": Granted})
	if err != nil || n != 1 || events() != len(Purposes)+1 {
		t.Fatalf("partial: changed=%d events=%d err=%v", n, events(), err)
	}
	allowed, err = Allowed(ctx, q, user, "analytics")
	if err != nil || allowed {
		t.Fatalf("Allowed after withdrawal = %v, %v; want false", allowed, err)
	}

	cur, err := repo.List(ctx, user)
	if err != nil || len(cur) != len(Purposes) {
		t.Fatalf("list = %+v err=%v", cur, err)
	}
}
