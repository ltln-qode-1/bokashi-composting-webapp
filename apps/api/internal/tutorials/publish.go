package tutorials

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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
	if err := tx.QueryRow(ctx, `SELECT published_version_no FROM tutorials WHERE id = $1 FOR UPDATE`, id).Scan(&live); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	if live == nil {
		return 0, ErrConflict
	}
	if _, err := tx.Exec(ctx,
		`UPDATE tutorial_versions SET status = 'draft' WHERE tutorial_id = $1 AND version_no = $2`, id, *live); err != nil {
		return 0, err
	}
	_, err := tx.Exec(ctx, `UPDATE tutorials SET published_version_no = NULL, updated_at = now() WHERE id = $1`, id)
	return *live, err
}

// LatestVersionNo returns the highest version number of id inside tx.
func LatestVersionNo(ctx context.Context, tx pgx.Tx, id string) (int, error) {
	var n int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version_no), 0) FROM tutorial_versions WHERE tutorial_id = $1`, id).Scan(&n); err != nil {
		return 0, err
	}
	if n == 0 {
		return 0, ErrNotFound
	}
	return n, nil
}

// ValidateForPublish re-validates the stored version and refuses a
// prerequisite cycle against the live tutorials. Failures wrap ErrInvalid.
func ValidateForPublish(ctx context.Context, tx pgx.Tx, id string, versionNo int) error {
	v, err := scanVersion(tx.QueryRow(ctx,
		`SELECT `+versionCols+` FROM tutorial_versions WHERE tutorial_id = $1 AND version_no = $2`, id, versionNo))
	if err != nil {
		return err
	}
	c, err := NormalizeFor(id, v.Content)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx,
		`SELECT t.id, v.prerequisite_tutorial_ids FROM tutorials t
		 JOIN tutorial_versions v ON v.tutorial_id = t.id AND v.version_no = t.published_version_no`)
	if err != nil {
		return err
	}
	defer rows.Close()
	live := map[string][]string{}
	for rows.Next() {
		var lid string
		var prereqs []string
		if err := rows.Scan(&lid, &prereqs); err != nil {
			return err
		}
		live[lid] = prereqs
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if cycle := PrerequisiteCycle(id, c.PrerequisiteTutorialIDs, live); cycle != nil {
		return fmt.Errorf("%w: prerequisite cycle %s", ErrInvalid, strings.Join(cycle, " -> "))
	}
	return nil
}

// PrerequisiteCycle reports the cycle publishing id with prereqs would close,
// as a path that starts and ends at id, or nil when there is none. live maps
// each live tutorial to its prerequisites; id's own entry is replaced by
// prereqs.
func PrerequisiteCycle(id string, prereqs []string, live map[string][]string) []string {
	edges := func(n string) []string {
		if n == id {
			return prereqs
		}
		return live[n]
	}
	visited := map[string]bool{}
	var walk func(n string, path []string) []string
	walk = func(n string, path []string) []string {
		for _, next := range edges(n) {
			if next == id {
				return append(append([]string{}, path...), next)
			}
			if visited[next] {
				continue
			}
			visited[next] = true
			if got := walk(next, append(path, next)); got != nil {
				return got
			}
		}
		return nil
	}
	return walk(id, []string{id})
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
		`SELECT `+versionCols+` FROM tutorial_versions WHERE tutorial_id = $1 AND version_no = $2`, id, versionNo))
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
	c, err := NormalizeFor(id, c)
	if err != nil {
		return err
	}
	steps, err := json.Marshal(c.Steps)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx,
		`UPDATE tutorial_versions SET title = $3, steps = $4, tag_ids = $5, prerequisite_tutorial_ids = $6
		 WHERE tutorial_id = $1 AND version_no = $2`, id, versionNo, c.Title, steps, c.TagIDs, c.PrerequisiteTutorialIDs)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
