package contentdelivery

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/faqs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
)

// ErrNotFound is returned when nothing published matches.
var ErrNotFound = errors.New("contentdelivery: not found")

// StoredBundle is the latest content_bundle row of a locale.
type StoredBundle struct {
	Checksum string
	Body     []byte
}

// Store reads what learners are served. Every query is already limited to
// published rows; the handlers filter again in code.
type Store interface {
	LatestBundle(ctx context.Context, locale string) (StoredBundle, error)
	Tutorials(ctx context.Context) ([]tutorials.Version, error)
	Tutorial(ctx context.Context, slug string) (tutorials.Version, error)
	FAQs(ctx context.Context) ([]faqs.Version, error)
	FAQ(ctx context.Context, slug string) (faqs.Version, error)
}

// PgStore implements Store on Postgres.
type PgStore struct{ DB *pgxpool.Pool }

const (
	tutorialCols = `tutorial_id, version_no, status, title, steps, tag_ids, prerequisite_tutorial_ids`
	faqCols      = `faq_id, version_no, status, title, body, tag_ids, related_tutorial_ids`
)

func (s PgStore) LatestBundle(ctx context.Context, locale string) (StoredBundle, error) {
	var b StoredBundle
	err := s.DB.QueryRow(ctx,
		`SELECT checksum, body FROM content_bundle WHERE locale = $1 ORDER BY bundle_version DESC LIMIT 1`,
		locale).Scan(&b.Checksum, &b.Body)
	if errors.Is(err, pgx.ErrNoRows) {
		return b, ErrNotFound
	}
	return b, err
}

func scanTutorial(row pgx.Row) (tutorials.Version, error) {
	var v tutorials.Version
	var steps []byte
	err := row.Scan(&v.TutorialID, &v.VersionNo, &v.Status, &v.Title, &steps, &v.TagIDs, &v.PrerequisiteTutorialIDs)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	if err != nil {
		return v, err
	}
	return v, json.Unmarshal(steps, &v.Steps)
}

func (s PgStore) Tutorials(ctx context.Context) ([]tutorials.Version, error) {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT ON (tutorial_id) `+tutorialCols+
		` FROM tutorial_versions WHERE status = 'published' ORDER BY tutorial_id, version_no DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []tutorials.Version
	for rows.Next() {
		v, err := scanTutorial(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgStore) Tutorial(ctx context.Context, slug string) (tutorials.Version, error) {
	return scanTutorial(s.DB.QueryRow(ctx, `SELECT `+tutorialCols+
		` FROM tutorial_versions WHERE tutorial_id = $1 AND status = 'published' ORDER BY version_no DESC LIMIT 1`, slug))
}

func scanFAQ(row pgx.Row) (faqs.Version, error) {
	var v faqs.Version
	err := row.Scan(&v.FAQID, &v.VersionNo, &v.Status, &v.Title, &v.Body, &v.TagIDs, &v.RelatedTutorialIDs)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

func (s PgStore) FAQs(ctx context.Context) ([]faqs.Version, error) {
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT ON (faq_id) `+faqCols+
		` FROM faq_versions WHERE status = 'published' ORDER BY faq_id, version_no DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []faqs.Version
	for rows.Next() {
		v, err := scanFAQ(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgStore) FAQ(ctx context.Context, slug string) (faqs.Version, error) {
	return scanFAQ(s.DB.QueryRow(ctx, `SELECT `+faqCols+
		` FROM faq_versions WHERE faq_id = $1 AND status = 'published' ORDER BY version_no DESC LIMIT 1`, slug))
}
