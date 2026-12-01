package awards

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAwardKey(t *testing.T) {
	ev := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	zone := time.FixedZone("x", 7*3600)
	tests := []struct {
		name string
		in   KeyInput
		want string
		err  bool
	}{
		{"once badge", KeyInput{Kind: KindBadge, Repeatability: RepeatOnce}, "once", false},
		{"challenge window utc", KeyInput{Kind: KindChallenge, Repeatability: RepeatOncePerWindow,
			WindowStart: time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)}, "window:2026-03-02T00:00:00Z", false},
		{"challenge window converted to utc", KeyInput{Kind: KindChallenge, Repeatability: RepeatOncePerWindow,
			WindowStart: time.Date(2026, 3, 2, 7, 0, 0, 0, zone)}, "window:2026-03-02T00:00:00Z", false},
		{"streak", KeyInput{Kind: KindStreak, Repeatability: RepeatOncePerWindow,
			RunStartDay: "2026-02-20", Days: 7}, "streak:2026-02-20:7", false},
		{"unlimited", KeyInput{Kind: KindBadge, Repeatability: RepeatUnlimited, SourceEventID: ev},
			"event:11111111-2222-3333-4444-555555555555", false},
		{"unlimited without event", KeyInput{Kind: KindBadge, Repeatability: RepeatUnlimited}, "", true},
		{"window without start", KeyInput{Kind: KindChallenge, Repeatability: RepeatOncePerWindow}, "", true},
		{"streak bad day", KeyInput{Kind: KindStreak, Repeatability: RepeatOncePerWindow, RunStartDay: "x", Days: 3}, "", true},
		{"badge once_per_window", KeyInput{Kind: KindBadge, Repeatability: RepeatOncePerWindow}, "", true},
		{"unknown repeatability", KeyInput{Kind: KindBadge, Repeatability: "weekly"}, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := AwardKey(tc.in)
			if (err != nil) != tc.err {
				t.Fatalf("err = %v, want error %v", err, tc.err)
			}
			if got != tc.want {
				t.Fatalf("key = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRewardValidate(t *testing.T) {
	bad := []Reward{{Type: "badge"}, {Type: "points", Points: 0}, {Type: "gem"}}
	for _, r := range bad {
		if r.validate() == nil {
			t.Errorf("%+v should be rejected", r)
		}
	}
	for _, r := range []Reward{{Type: "badge", BadgeID: "b"}, {Type: "points", Points: 1}} {
		if err := r.validate(); err != nil {
			t.Errorf("%+v: %v", r, err)
		}
	}
}

// TestWriteIdempotentPostgres needs a migrated database and is skipped when
// DATABASE_URL is unset.
func TestWriteIdempotentPostgres(t *testing.T) {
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

	user := "award-test-" + uuid.NewString()
	ruleID, versionID := uuid.New(), uuid.New()
	if _, err := pool.Exec(ctx, `INSERT INTO gam_rules (id, kind, key) VALUES ($1, 'badge', $2)`, ruleID, "t-"+ruleID.String()); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO gam_rule_versions (id, rule_id, version, status, body, schema_version) VALUES ($1, $2, 1, 'published', '{}', '1')`, versionID, ruleID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, "DELETE FROM gam_awards WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM gam_user_totals WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM gam_rule_versions WHERE id = $1", versionID)
		_, _ = pool.Exec(c, "DELETE FROM gam_rules WHERE id = $1", ruleID)
	})

	w := Writer{DB: pool}
	a := Award{UserID: user, RuleID: ruleID, RuleVersionID: versionID, Kind: KindBadge, AwardKey: "once",
		Reward: Reward{Type: RewardBadge, BadgeID: "first"}, AwardedAt: time.Now()}

	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := w.Write(ctx, a)
			if err != nil {
				t.Error(err)
				return
			}
			if ok {
				mu.Lock()
				created++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if created != 1 {
		t.Fatalf("created = %d, want 1", created)
	}
	if ok, err := w.Write(ctx, a); err != nil || ok {
		t.Fatalf("third write = %v, %v; want false, nil", ok, err)
	}
	var rows, badges int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM gam_awards WHERE user_id = $1 AND rule_id = $2`, user, ruleID).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT badges_earned FROM gam_user_totals WHERE user_id = $1`, user).Scan(&badges); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || badges != 1 {
		t.Fatalf("rows = %d, badges_earned = %d; want 1, 1", rows, badges)
	}
}
