package consentjobs

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

type fakeState struct {
	objection bool
	decision  string
	pending   int64
}

func (f *fakeState) GetConsentCurrentDecision(_ context.Context, arg store.GetConsentCurrentDecisionParams) (string, error) {
	if f.decision == "" || arg.Purpose != "marketing_push" {
		return "", pgx.ErrNoRows
	}
	return f.decision, nil
}

func (f *fakeState) GetMarketingObjection(context.Context, string) (store.GetMarketingObjectionRow, error) {
	if f.objection {
		return store.GetMarketingObjectionRow{}, nil
	}
	return store.GetMarketingObjectionRow{}, pgx.ErrNoRows
}

func (f *fakeState) CancelPromotionalReminders(context.Context, string) (int64, error) {
	n := f.pending
	f.pending = 0
	return n, nil
}

type countingCleaner struct{ calls int }

func (c *countingCleaner) DeleteAudienceRows(context.Context, string) error {
	c.calls++
	return nil
}

func TestApplyCancelsWhenNotPromotable(t *testing.T) {
	cases := map[string]fakeState{
		"objection beats grant": {objection: true, decision: "granted", pending: 2},
		"no decision":           {pending: 2},
		"withdrawn":             {decision: "withdrawn", pending: 2},
	}
	for name, st := range cases {
		t.Run(name, func(t *testing.T) {
			st := st
			cl := &countingCleaner{}
			res, err := Apply(context.Background(), &st, cl, "u")
			if err != nil || res.Promotable || res.Cancelled != 2 || cl.calls != 1 {
				t.Fatalf("Apply = %+v calls=%d err=%v", res, cl.calls, err)
			}
			res, err = Apply(context.Background(), &st, cl, "u")
			if err != nil || res.Cancelled != 0 {
				t.Fatalf("replay = %+v err=%v; want harmless", res, err)
			}
		})
	}
}

func TestApplyKeepsRemindersWhenGranted(t *testing.T) {
	st := &fakeState{decision: "granted", pending: 2}
	cl := &countingCleaner{}
	res, err := Apply(context.Background(), st, cl, "u")
	if err != nil || !res.Promotable || res.Cancelled != 0 || st.pending != 2 || cl.calls != 0 {
		t.Fatalf("Apply = %+v pending=%d calls=%d err=%v", res, st.pending, cl.calls, err)
	}
}

// TestWorkerPostgres needs a migrated database (make migrate) and is skipped
// when DATABASE_URL is unset.
func TestWorkerPostgres(t *testing.T) {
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

	rule := "cj-test-" + uuid.NewString()
	user := "cj-test-" + uuid.NewString()
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, "DELETE FROM pending_reminder WHERE rule_id = $1", rule)
		_, _ = pool.Exec(c, "DELETE FROM reminder_sequence WHERE rule_id = $1", rule)
		_, _ = pool.Exec(c, "DELETE FROM reminder_rule_version WHERE rule_id = $1", rule)
		_, _ = pool.Exec(c, "DELETE FROM reminder_rule WHERE rule_id = $1", rule)
		_, _ = pool.Exec(c, "DELETE FROM consent_side_effect_job WHERE user_id = $1", user)
	})
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	mustExec("INSERT INTO reminder_rule (rule_id, name, category, created_by) VALUES ($1, 'n', 'inactivity', 'test')", rule)
	mustExec("INSERT INTO reminder_rule_version (rule_id, version, definition, created_by) VALUES ($1, 1, '{}', 'test')", rule)
	mustExec("INSERT INTO reminder_sequence (rule_id, version, seq_no, delay_seconds, channel, template_key) VALUES ($1, 1, 1, 0, 'push', 't')", rule)
	mustExec(`INSERT INTO pending_reminder (user_id, rule_id, rule_version, seq_no, category, dedup_key, due_at)
		VALUES ($1, $2, 1, 1, 'inactivity', $3, now())`, user, rule, "dedup-"+rule)

	const key = "replay-key"
	enqueue := func() {
		if err := q.EnqueueConsentJob(ctx, store.EnqueueConsentJobParams{DedupKey: user + key, UserID: user}); err != nil {
			t.Fatal(err)
		}
	}
	enqueue()
	enqueue()

	w := &Worker{Pool: pool, Queries: q}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	var status, reason string
	if err := pool.QueryRow(ctx, "SELECT status, coalesce(cancel_reason, '') FROM pending_reminder WHERE rule_id = $1", rule).Scan(&status, &reason); err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" || reason != "no_consent" {
		t.Fatalf("reminder = %s/%s; want cancelled/no_consent", status, reason)
	}
	var jobStatus string
	if err := pool.QueryRow(ctx, "SELECT status FROM consent_side_effect_job WHERE dedup_key = $1", user+key).Scan(&jobStatus); err != nil || jobStatus != "done" {
		t.Fatalf("job = %s err=%v; want done", jobStatus, err)
	}
	if n, err := w.RunOnce(ctx); err != nil || n != 0 {
		t.Fatalf("replay completed %d err=%v; want 0", n, err)
	}
}
