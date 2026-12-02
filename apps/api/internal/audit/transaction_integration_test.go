package audit_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
)

var errForced = errors.New("forced failure")

// TestAuditSharesContentTransaction pins BCW-153 (probe P4): when the audit
// insert runs on the same pgx.Tx as the content write, both commit or both
// roll back. It needs a migrated database and is skipped when DATABASE_URL is
// unset. audit_log is append-only, so rows are told apart by a unique id.
func TestAuditSharesContentTransaction(t *testing.T) {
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

	if _, err := pool.Exec(ctx, `CREATE TABLE IF NOT EXISTS probe_p4_content (id TEXT PRIMARY KEY, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DROP TABLE IF EXISTS probe_p4_content`) })

	contentWrite := func(tx pgx.Tx, id string) error {
		_, err := tx.Exec(ctx, `INSERT INTO probe_p4_content (id, body) VALUES ($1, 'x')`, id)
		return err
	}
	auditWrite := func(tx pgx.Tx, id string) error {
		return audit.WriteAudit(ctx, tx, audit.Entry{
			ActorID: "probe-p4", Action: "probe_p4", ResourceType: "probe_p4_content", ResourceID: id,
			Outcome: audit.OutcomeSuccess,
		})
	}
	// brokenAudit passes Entry validation but violates the table's CHECK on
	// reason length, so the database itself rejects the insert.
	brokenAudit := func(tx pgx.Tx, id string) error {
		long := make([]byte, 201)
		for i := range long {
			long[i] = 'r'
		}
		return audit.WriteAudit(ctx, tx, audit.Entry{
			Action: "probe_p4", ResourceType: "probe_p4_content", ResourceID: id,
			Outcome: audit.OutcomeError, Reason: string(long),
		})
	}

	cases := []struct {
		name        string
		steps       []func(pgx.Tx, string) error
		wantContent bool
		wantAudit   bool
	}{
		{"failure after content write and audit insert", []func(pgx.Tx, string) error{contentWrite, auditWrite, func(pgx.Tx, string) error { return errForced }}, false, false},
		{"content write fails, no audit row", []func(pgx.Tx, string) error{func(pgx.Tx, string) error { return errForced }, auditWrite}, false, false},
		{"audit insert fails, content rolled back", []func(pgx.Tx, string) error{contentWrite, brokenAudit}, false, false},
		{"no failure, both commit", []func(pgx.Tx, string) error{contentWrite, auditWrite}, true, true},
	}
	for i, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id := fmt.Sprintf("p4-%d-%d", time.Now().UnixNano(), i)
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var runErr error
			for _, step := range c.steps {
				if runErr = step(tx, id); runErr != nil {
					break
				}
			}
			if runErr != nil {
				_ = tx.Rollback(ctx)
			} else if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if c.wantContent == (runErr != nil) {
				t.Fatalf("run error = %v, want failure=%v", runErr, !c.wantContent)
			}

			var content, audits int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM probe_p4_content WHERE id = $1`, id).Scan(&content); err != nil {
				t.Fatal(err)
			}
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE resource_type = 'probe_p4_content' AND resource_id = $1`, id).Scan(&audits); err != nil {
				t.Fatal(err)
			}
			if (content == 1) != c.wantContent || (audits == 1) != c.wantAudit {
				t.Fatalf("content rows = %d, audit rows = %d; want present %v / %v", content, audits, c.wantContent, c.wantAudit)
			}
		})
	}
}
