package faqs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// PublishTx makes version versionNo the live one inside tx.
func PublishTx(ctx context.Context, tx pgx.Tx, id string, versionNo int) error {
	return publishTx(ctx, tx, id, versionNo)
}

// UnpublishTx takes the live version of id off the site inside tx: its status
// goes back to draft and every version is kept. It returns the version number
// that was live, or ErrConflict when nothing was live.
func UnpublishTx(ctx context.Context, tx pgx.Tx, id string) (int, error) {
	var live *int
	if err := tx.QueryRow(ctx, `SELECT published_version_no FROM faqs WHERE id = $1 FOR UPDATE`, id).Scan(&live); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	if live == nil {
		return 0, ErrConflict
	}
	if _, err := tx.Exec(ctx,
		`UPDATE faq_versions SET status = 'draft' WHERE faq_id = $1 AND version_no = $2`, id, *live); err != nil {
		return 0, err
	}
	_, err := tx.Exec(ctx, `UPDATE faqs SET published_version_no = NULL, updated_at = now() WHERE id = $1`, id)
	return *live, err
}

// LatestVersionNo returns the highest version number of id inside tx.
func LatestVersionNo(ctx context.Context, tx pgx.Tx, id string) (int, error) {
	var n int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version_no), 0) FROM faq_versions WHERE faq_id = $1`, id).Scan(&n); err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, ErrNotFound
	}
	return n, nil
}

// ValidateForPublish re-validates the stored version. Failures wrap ErrInvalid.
func ValidateForPublish(ctx context.Context, tx pgx.Tx, id string, versionNo int) error {
	v, err := scanVersion(tx.QueryRow(ctx,
		`SELECT `+versionCols+` FROM faq_versions WHERE faq_id = $1 AND version_no = $2`, id, versionNo))
	if err != nil {
		return err
	}
	_, err = Normalize(v.Content)
	return err
}

// HashContent is the sha256 (hex) of a version's normalized content as JSON.
// Approvals are bound to it, so any edit that changes the content changes it.
func HashContent(c Content) string {
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ContentHashTx returns the hash of the stored content of a version.
func ContentHashTx(ctx context.Context, tx pgx.Tx, id string, versionNo int) (string, error) {
	v, err := scanVersion(tx.QueryRow(ctx,
		`SELECT `+versionCols+` FROM faq_versions WHERE faq_id = $1 AND version_no = $2`, id, versionNo))
	if err != nil {
		return "", err
	}
	return HashContent(v.Content), nil
}

// UpdateContentTx replaces the content of a version in place inside tx from a
// JSON body. Failures to parse or validate wrap ErrInvalid. The caller owns the
// status and hash bookkeeping.
func UpdateContentTx(ctx context.Context, tx pgx.Tx, id string, versionNo int, raw []byte) error {
	var c Content
	if err := json.Unmarshal(raw, &c); err != nil {
		return fmt.Errorf("%w: body is not valid content", ErrInvalid)
	}
	c, err := Normalize(c)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`UPDATE faq_versions SET title = $3, body = $4, tag_ids = $5, related_tutorial_ids = $6
		 WHERE faq_id = $1 AND version_no = $2`, id, versionNo, c.Title, c.Body, c.TagIDs, c.RelatedTutorialIDs)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
