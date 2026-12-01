package contentbundle

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/faqs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
)

// Source reads the published content a bundle is built from.
type Source interface {
	Published(ctx context.Context) (Content, error)
}

// Store keeps built bundles.
type Store interface {
	// Save writes the bundle as the next bundle_version of locale unless its
	// checksum equals the latest row's. It reports the version that is latest
	// afterwards and whether a row was inserted.
	Save(ctx context.Context, locale string, b Built) (version int, inserted bool, err error)
}

// PgSource reads published versions straight from the tutorials and FAQs
// tables; it does not go through their stores, which are owned elsewhere.
type PgSource struct{ DB *pgxpool.Pool }

const publishedTutorialsSQL = `SELECT tutorial_id, version_no, status, title, steps, tag_ids, prerequisite_tutorial_ids
FROM tutorial_versions WHERE status = 'published' ORDER BY tutorial_id`

const publishedFAQsSQL = `SELECT faq_id, version_no, status, title, body, tag_ids, related_tutorial_ids
FROM faq_versions WHERE status = 'published' ORDER BY faq_id`

// Published returns the content of every published tutorial and FAQ.
func (s PgSource) Published(ctx context.Context) (Content, error) {
	// One snapshot, so a publish between the two reads cannot split a bundle.
	tx, err := s.DB.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return Content{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var ts []tutorials.Version
	rows, err := tx.Query(ctx, publishedTutorialsSQL)
	if err != nil {
		return Content{}, err
	}
	for rows.Next() {
		var v tutorials.Version
		var steps []byte
		if err := rows.Scan(&v.TutorialID, &v.VersionNo, &v.Status, &v.Title, &steps, &v.TagIDs, &v.PrerequisiteTutorialIDs); err != nil {
			rows.Close()
			return Content{}, err
		}
		if err := json.Unmarshal(steps, &v.Steps); err != nil {
			rows.Close()
			return Content{}, err
		}
		ts = append(ts, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Content{}, err
	}

	var fs []faqs.Version
	rows, err = tx.Query(ctx, publishedFAQsSQL)
	if err != nil {
		return Content{}, err
	}
	for rows.Next() {
		var v faqs.Version
		if err := rows.Scan(&v.FAQID, &v.VersionNo, &v.Status, &v.Title, &v.Body, &v.TagIDs, &v.RelatedTutorialIDs); err != nil {
			rows.Close()
			return Content{}, err
		}
		fs = append(fs, v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return Content{}, err
	}
	return FromVersions(ts, fs), nil
}

// PgStore implements Store on Postgres.
type PgStore struct{ DB *pgxpool.Pool }

// Save serialises writers per locale with a transaction-scoped advisory lock,
// so two rebuilds can neither both pass the checksum gate nor both claim the
// same bundle_version.
func (s PgStore) Save(ctx context.Context, locale string, b Built) (int, bool, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('content_bundle:' || $1))`, locale); err != nil {
		return 0, false, err
	}
	var (
		version  int
		checksum string
	)
	err = tx.QueryRow(ctx,
		`SELECT bundle_version, checksum FROM content_bundle WHERE locale = $1 ORDER BY bundle_version DESC LIMIT 1`,
		locale).Scan(&version, &checksum)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		version = 0
	case err != nil:
		return 0, false, err
	case checksum == b.Checksum:
		return version, false, nil
	}
	version++
	if _, err := tx.Exec(ctx,
		`INSERT INTO content_bundle (locale, bundle_version, checksum, body) VALUES ($1, $2, $3, $4)`,
		locale, version, b.Checksum, b.Body); err != nil {
		return 0, false, err
	}
	return version, true, tx.Commit(ctx)
}
