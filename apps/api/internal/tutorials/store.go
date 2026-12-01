package tutorials

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the persistence the handlers need.
type Store interface {
	Create(ctx context.Context, authorID string, c Content) (Version, error)
	NewVersion(ctx context.Context, id, authorID string, c Content) (Version, error)
	Get(ctx context.Context, id string, versionNo int) (Version, error)
	List(ctx context.Context, id string) ([]Version, error)
	Latest(ctx context.Context) ([]Version, error)
	Schedule(ctx context.Context, id string, versionNo int, at time.Time) error
	Publish(ctx context.Context, id string, versionNo int) error
	PublishDue(ctx context.Context, now time.Time) (int, error)
}

// PgStore implements Store on Postgres.
type PgStore struct{ DB *pgxpool.Pool }

const versionCols = `tutorial_id, version_no, status, title, steps, tag_ids, prerequisite_tutorial_ids, author_id, publish_at, published_at, created_at`

func scanVersion(row pgx.Row) (Version, error) {
	var v Version
	var steps []byte
	err := row.Scan(&v.TutorialID, &v.VersionNo, &v.Status, &v.Title, &steps, &v.TagIDs, &v.PrerequisiteTutorialIDs,
		&v.AuthorID, &v.PublishAt, &v.PublishedAt, &v.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err != nil {
		return v, err
	}
	if err := json.Unmarshal(steps, &v.Steps); err != nil {
		return v, err
	}
	if v.Steps == nil {
		v.Steps = []Step{}
	}
	return v, nil
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "tut_" + hex.EncodeToString(b), nil
}

func insertVersion(ctx context.Context, tx pgx.Tx, id string, no int, authorID string, c Content) (Version, error) {
	steps, err := json.Marshal(c.Steps)
	if err != nil {
		return Version{}, err
	}
	return scanVersion(tx.QueryRow(ctx,
		`INSERT INTO tutorial_versions (tutorial_id, version_no, status, title, steps, tag_ids, prerequisite_tutorial_ids, author_id)
		 VALUES ($1, $2, 'draft', $3, $4, $5, $6, $7) RETURNING `+versionCols,
		id, no, c.Title, steps, c.TagIDs, c.PrerequisiteTutorialIDs, authorID))
}

func (s PgStore) Create(ctx context.Context, authorID string, c Content) (Version, error) {
	id, err := newID()
	if err != nil {
		return Version{}, err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Version{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO tutorials (id, created_by) VALUES ($1, $2)`, id, authorID); err != nil {
		return Version{}, err
	}
	v, err := insertVersion(ctx, tx, id, 1, authorID, c)
	if err != nil {
		return Version{}, err
	}
	return v, tx.Commit(ctx)
}

func (s PgStore) NewVersion(ctx context.Context, id, authorID string, c Content) (Version, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Version{}, err
	}
	defer tx.Rollback(ctx)
	var locked string
	if err := tx.QueryRow(ctx, `SELECT id FROM tutorials WHERE id = $1 FOR UPDATE`, id).Scan(&locked); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Version{}, ErrNotFound
		}
		return Version{}, err
	}
	var max int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version_no), 0) FROM tutorial_versions WHERE tutorial_id = $1`, id).Scan(&max); err != nil {
		return Version{}, err
	}
	v, err := insertVersion(ctx, tx, id, max+1, authorID, c)
	if err != nil {
		return Version{}, err
	}
	return v, tx.Commit(ctx)
}

func (s PgStore) Get(ctx context.Context, id string, versionNo int) (Version, error) {
	return scanVersion(s.DB.QueryRow(ctx,
		`SELECT `+versionCols+` FROM tutorial_versions WHERE tutorial_id = $1 AND version_no = $2`, id, versionNo))
}

func (s PgStore) collect(ctx context.Context, q string, args ...any) ([]Version, error) {
	rows, err := s.DB.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		v, err := scanVersion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgStore) List(ctx context.Context, id string) ([]Version, error) {
	return s.collect(ctx, `SELECT `+versionCols+` FROM tutorial_versions WHERE tutorial_id = $1 ORDER BY version_no DESC`, id)
}

// Latest returns the newest version of every tutorial.
func (s PgStore) Latest(ctx context.Context) ([]Version, error) {
	return s.collect(ctx, `SELECT DISTINCT ON (tutorial_id) `+versionCols+`
		FROM tutorial_versions ORDER BY tutorial_id, version_no DESC`)
}

func (s PgStore) Schedule(ctx context.Context, id string, versionNo int, at time.Time) error {
	tag, err := s.DB.Exec(ctx,
		`UPDATE tutorial_versions SET status = 'scheduled', publish_at = $3
		 WHERE tutorial_id = $1 AND version_no = $2 AND status IN ('draft', 'scheduled')`, id, versionNo, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

func publishTx(ctx context.Context, tx pgx.Tx, id string, versionNo int) error {
	if _, err := tx.Exec(ctx,
		`UPDATE tutorial_versions SET status = 'archived' WHERE tutorial_id = $1 AND status = 'published'`, id); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`UPDATE tutorial_versions SET status = 'published', published_at = now()
		 WHERE tutorial_id = $1 AND version_no = $2 AND status IN ('draft', 'in_review', 'scheduled', 'archived')`, id, versionNo)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	_, err = tx.Exec(ctx, `UPDATE tutorials SET published_version_no = $2, updated_at = now() WHERE id = $1`, id, versionNo)
	return err
}

func (s PgStore) Publish(ctx context.Context, id string, versionNo int) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if err := publishTx(ctx, tx, id, versionNo); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PublishDue promotes every scheduled version whose publish_at has passed.
// A transaction-scoped advisory lock keeps concurrent API instances from
// racing; the loser sees the lock taken and does nothing.
func (s PgStore) PublishDue(ctx context.Context, now time.Time) (int, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var got bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock(hashtext('tutorials_publish_due'))`).Scan(&got); err != nil || !got {
		return 0, err
	}
	rows, err := tx.Query(ctx,
		`SELECT tutorial_id, version_no FROM tutorial_versions
		 WHERE status = 'scheduled' AND publish_at <= $1 ORDER BY publish_at`, now)
	if err != nil {
		return 0, err
	}
	type key struct {
		id string
		no int
	}
	var due []key
	for rows.Next() {
		var k key
		if err := rows.Scan(&k.id, &k.no); err != nil {
			rows.Close()
			return 0, err
		}
		due = append(due, k)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, k := range due {
		if err := publishTx(ctx, tx, k.id, k.no); err != nil {
			return 0, err
		}
	}
	return len(due), tx.Commit(ctx)
}
