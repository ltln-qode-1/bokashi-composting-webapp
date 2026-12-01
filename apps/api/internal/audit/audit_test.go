package audit

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/partitions"
)

type fakeDB struct {
	args [][]any
}

func (f *fakeDB) Exec(_ context.Context, _ string, args ...any) (pgconn.CommandTag, error) {
	f.args = append(f.args, args)
	return pgconn.CommandTag{}, nil
}

func TestWriteAuditValidates(t *testing.T) {
	db := &fakeDB{}
	bad := []Entry{
		{Action: "a", ResourceType: "r", Outcome: "ok"},
		{Action: "", ResourceType: "r", Outcome: OutcomeSuccess},
		{Action: "a", ResourceType: "", Outcome: OutcomeError},
	}
	for _, e := range bad {
		if err := WriteAudit(context.Background(), db, e); err == nil {
			t.Errorf("entry %+v accepted, want error", e)
		}
	}
	if len(db.args) != 0 {
		t.Fatalf("invalid entries reached the database: %v", db.args)
	}
	ok := Entry{Action: "page.publish", ResourceType: "page", Outcome: OutcomeSuccess}
	if err := WriteAudit(context.Background(), db, ok); err != nil || len(db.args) != 1 {
		t.Fatalf("valid entry: err=%v rows=%d", err, len(db.args))
	}
}

func TestDeniedOnForbidden(t *testing.T) {
	describe := func(r *http.Request) Entry {
		return Entry{ActorID: "u1", Action: "page.publish", ResourceType: "page", ResourceID: r.URL.Path}
	}
	run := func(status int) *fakeDB {
		db := &fakeDB{}
		h := DeniedOnForbidden(db, describe, nil)(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/p1", nil))
		if rec.Code != status {
			t.Fatalf("status %d, want %d", rec.Code, status)
		}
		return db
	}
	if db := run(http.StatusForbidden); len(db.args) != 1 || db.args[0][4] != OutcomeDenied || db.args[0][5] != ReasonForbiddenRole {
		t.Errorf("403 rows = %v, want one denied/forbidden_role row", db.args)
	}
	if db := run(http.StatusOK); len(db.args) != 0 {
		t.Errorf("200 wrote %d rows, want none", len(db.args))
	}
	if db := run(http.StatusUnauthorized); len(db.args) != 0 {
		t.Errorf("401 wrote %d rows, want none", len(db.args))
	}
}

func TestPartitionName(t *testing.T) {
	m := partitions.MonthOf(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if got := PartitionName(m); got != "audit_log_y2026m12" {
		t.Errorf("got %s", got)
	}
}
