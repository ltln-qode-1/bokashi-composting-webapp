package recommendations

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Surface is the rec_slate.surface both the nightly job and the request path
// read and write.
const Surface = "home"

// SlateTTL is how long a stored slate is served before it is recomputed.
const SlateTTL = 24 * time.Hour

// SlateStore reads and persists slates. Latest returns only an unexpired slate
// and ok=false when there is none. Save stores a slate unless an unexpired one
// already exists for the user, so concurrent first requests store once.
type SlateStore interface {
	Latest(ctx context.Context, userID string, now time.Time) (slate Slate, ok bool, err error)
	Save(ctx context.Context, userID string, s Slate, now time.Time) error
}

// PgSlateStore is the Postgres SlateStore over rec_slate and rec_slate_item.
type PgSlateStore struct {
	DB *pgxpool.Pool
}

const latestSlateSQL = `
SELECT s.slate_id::text, s.basis, COALESCE(a.arm, 'none')
FROM rec_slate s LEFT JOIN rec_arm a ON a.user_id = s.user_id
WHERE s.user_id = $1 AND s.surface = $2 AND s.expires_at > $3
ORDER BY s.generated_at DESC LIMIT 1`

// Latest returns the newest unexpired slate for the user.
func (p PgSlateStore) Latest(ctx context.Context, userID string, now time.Time) (Slate, bool, error) {
	return latestSlate(ctx, p.DB, userID, now)
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func latestSlate(ctx context.Context, q querier, userID string, now time.Time) (Slate, bool, error) {
	var id string
	var out Slate
	err := q.QueryRow(ctx, latestSlateSQL, userID, Surface, now).Scan(&id, &out.Basis, &out.Arm)
	if errors.Is(err, pgx.ErrNoRows) {
		return Slate{}, false, nil
	}
	if err != nil {
		return Slate{}, false, err
	}
	rows, err := q.Query(ctx, `SELECT content_type, content_id, content_version, slot_rank, reason_code
FROM rec_slate_item WHERE slate_id = $1 ORDER BY slot_rank`, id)
	if err != nil {
		return Slate{}, false, err
	}
	defer rows.Close()
	out.Items = []Item{}
	for rows.Next() {
		var it Item
		var rank int16
		if err := rows.Scan(&it.ContentType, &it.ContentID, &it.ContentVersion, &rank, &it.ReasonCode); err != nil {
			return Slate{}, false, err
		}
		it.SlotRank = int(rank)
		out.Items = append(out.Items, it)
	}
	if err := rows.Err(); err != nil {
		return Slate{}, false, err
	}
	out.Consent = ConsentView{Personalisation: out.Basis != BasisNonPersonalised}
	out.ReasonCode = ReasonNonPersonalised
	if out.Basis == BasisPersonalised {
		out.ReasonCode = "personalised"
	}
	return out, true, nil
}

// Save stores the slate in one transaction; it does nothing when an unexpired
// slate is already stored.
func (p PgSlateStore) Save(ctx context.Context, userID string, s Slate, now time.Time) error {
	tx, err := p.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := storeSlate(ctx, tx, userID, s.Basis, s.Items, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// storeSlate is the one writer of rec_slate and rec_slate_item, used by the
// nightly job and the request path. Under a per-user advisory lock it writes
// the slate unless the user already holds an unexpired one, so concurrent
// writers cannot leave two live slates. Slot ranks are the item positions
// from 1, and every basis other than personalised carries the
// non-personalised reason code. written reports whether a slate was stored.
func storeSlate(ctx context.Context, tx pgx.Tx, userID, basis string, items []Item, now time.Time) (written bool, err error) {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "rec_slate:"+userID); err != nil {
		return false, err
	}
	if _, ok, err := latestSlate(ctx, tx, userID, now); err != nil || ok {
		return false, err
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO rec_slate (user_id, surface, basis, generated_at, expires_at)
VALUES ($1, $2, $3, $4, $5) RETURNING slate_id::text`, userID, Surface, basis, now, now.Add(SlateTTL)).Scan(&id); err != nil {
		return false, err
	}
	for i, it := range items {
		reason := it.ReasonCode
		if basis != BasisPersonalised {
			reason = ReasonNonPersonalised
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rec_slate_item (slate_id, user_id, content_type, content_id, content_version, slot_rank, reason_code)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7)`, id, userID, it.ContentType, it.ContentID, it.ContentVersion, i+1, reason); err != nil {
			return false, err
		}
	}
	return true, nil
}
