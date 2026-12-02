package recommendations

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type insertRecord struct {
	sql  string
	args []any
}

// scriptTx answers the latest-slate lookup with no row or one live slate and
// records the writes storeSlate makes.
type scriptTx struct {
	pgx.Tx
	live    bool
	inserts []insertRecord
	locks   int
}

type scriptRow struct {
	err  error
	vals []any
}

func (r scriptRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*(dest[0].(*string)) = r.vals[0].(string)
	return nil
}

func (t *scriptTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if len(args) == 1 {
		t.locks++
	} else {
		t.inserts = append(t.inserts, insertRecord{sql, args})
	}
	return pgconn.CommandTag{}, nil
}

func (t *scriptTx) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if len(args) == 5 {
		t.inserts = append(t.inserts, insertRecord{sql, args})
		return scriptRow{vals: []any{"slate-1"}}
	}
	return scriptRow{err: pgx.ErrNoRows}
}

func TestStoreSlateRanksFromOneAndMasksReasonOutsidePersonalised(t *testing.T) {
	now := time.Date(2026, 1, 1, 4, 0, 0, 0, time.UTC)
	items := []Item{
		{ContentType: "tutorial", ContentID: "a", ContentVersion: 1, SlotRank: 9, ReasonCode: "x"},
		{ContentType: "faq", ContentID: "b", ContentVersion: 2, SlotRank: 9, ReasonCode: "y"},
	}
	for basis, wantReason := range map[string]string{
		BasisPersonalised:    "x",
		BasisNonPersonalised: ReasonNonPersonalised,
		BasisHoldout:         ReasonNonPersonalised,
	} {
		tx := &scriptTx{}
		written, err := storeSlate(context.Background(), tx, "u1", basis, items, now)
		if err != nil || !written {
			t.Fatalf("%s: written=%v err=%v", basis, written, err)
		}
		if tx.locks != 1 {
			t.Fatalf("%s: locks = %d", basis, tx.locks)
		}
		head := tx.inserts[0].args
		if head[1] != Surface || head[2] != basis || !head[4].(time.Time).Equal(now.Add(SlateTTL)) {
			t.Fatalf("%s: slate args %v", basis, head)
		}
		first := tx.inserts[1].args
		if first[5] != 1 || first[6] != wantReason {
			t.Fatalf("%s: first item args %v", basis, first)
		}
		if second := tx.inserts[2].args; second[5] != 2 {
			t.Fatalf("%s: second rank %v", basis, second[5])
		}
	}
}
