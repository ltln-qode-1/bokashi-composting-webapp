package contentpublish

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
)

// Reviewer is the review workflow: submit a draft, approve or withdraw it, and
// edit it in place. ifMatch is the content hash the caller saw; empty skips
// the staleness check, a different hash fails with ErrStaleDraft.
type Reviewer interface {
	Submit(ctx context.Context, slug, id string, versionNo int, ifMatch, actorID string) (Result, error)
	Withdraw(ctx context.Context, slug, id string, versionNo int, ifMatch, actorID string) (Result, error)
	EditDraft(ctx context.Context, slug, id string, versionNo int, ifMatch string, body []byte, actorID string) (Result, error)
}

// SelfApprovalAllowed reads the four-eyes decision from CONTENT_FOUR_EYES.
// Four-eyes is on unless the variable is no, false or 0.
func SelfApprovalAllowed() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CONTENT_FOUR_EYES"))) {
	case "no", "false", "0", "off":
		return true
	}
	return false
}

type versionState struct {
	status, author, submitter string
}

func (k kind) state(ctx context.Context, tx pgx.Tx, id string, no int) (versionState, error) {
	var v versionState
	err := tx.QueryRow(ctx,
		`SELECT status, author_id, COALESCE(submitted_by, '') FROM `+k.table+` WHERE `+k.idCol+` = $1 AND version_no = $2`,
		id, no).Scan(&v.status, &v.author, &v.submitter)
	if errors.Is(err, pgx.ErrNoRows) {
		return v, ErrNotFound
	}
	return v, err
}

// current loads the version a review route acts on: the locked document, the
// resolved version number, its state and its content hash. A non-empty ifMatch
// that differs from the hash is ErrStaleDraft.
func (s PgService) current(ctx context.Context, k kind, tx pgx.Tx, id string, versionNo int, ifMatch string) (int, versionState, string, error) {
	no, err := resolve(ctx, k, tx, id, versionNo)
	if err != nil {
		return 0, versionState{}, "", err
	}
	st, err := k.state(ctx, tx, id, no)
	if err != nil {
		return 0, st, "", err
	}
	hash, err := k.hash(ctx, tx, id, no)
	if err != nil {
		return 0, st, "", mapErr(err)
	}
	if ifMatch != "" && ifMatch != hash {
		return 0, st, hash, ErrStaleDraft
	}
	return no, st, hash, nil
}

// clearApprovals marks every open approval of the version as no longer
// applying and returns how many it closed.
func clearApprovals(ctx context.Context, tx pgx.Tx, slug, id string, no int) (int64, error) {
	tag, err := tx.Exec(ctx,
		`UPDATE content_approval SET cleared_at = now()
		 WHERE slug = $1 AND content_id = $2 AND version_no = $3 AND cleared_at IS NULL`, slug, id, no)
	return tag.RowsAffected(), err
}

func writeAudit(ctx context.Context, tx pgx.Tx, slug, id, action, actorID string, detail map[string]any) error {
	return audit.WriteAudit(ctx, tx, audit.Entry{
		ActorID: actorID, Action: action, ResourceType: slug, ResourceID: id,
		Outcome: audit.OutcomeSuccess, Detail: detail,
	})
}

func (s PgService) Submit(ctx context.Context, slug, id string, versionNo int, ifMatch, actorID string) (Result, error) {
	k, tx, err := s.begin(ctx, slug, id)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	no, st, hash, err := s.current(ctx, k, tx, id, versionNo, ifMatch)
	if err != nil {
		return Result{}, err
	}
	if st.status != "draft" {
		return Result{}, ErrWrongState
	}
	if err := k.validate(ctx, tx, id, no); err != nil {
		return Result{}, mapErr(err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE `+k.table+` SET status = 'in_review', content_hash = $3, submitted_by = $4 WHERE `+k.idCol+` = $1 AND version_no = $2`,
		id, no, hash, actorID); err != nil {
		return Result{}, err
	}
	if err := writeAudit(ctx, tx, slug, id, "submit", actorID, map[string]any{"versionNo": no, "contentHash": hash}); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return Result{Slug: slug, ID: id, VersionNo: no, Status: "in_review", ContentHash: hash}, nil
}

func (s PgService) Approve(ctx context.Context, slug, id string, versionNo int, ifMatch, actorID string) (Result, error) {
	k, tx, err := s.begin(ctx, slug, id)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	no, st, hash, err := s.current(ctx, k, tx, id, versionNo, ifMatch)
	if err != nil {
		return Result{}, err
	}
	if st.status != "in_review" {
		return Result{}, ErrWrongState
	}
	if !s.AllowSelfApproval && (actorID == st.author || actorID == st.submitter) {
		return Result{}, ErrSelfApproval
	}
	if err := k.validate(ctx, tx, id, no); err != nil {
		return Result{}, mapErr(err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO content_approval (slug, content_id, version_no, approver_id, content_hash) VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (slug, content_id, version_no, approver_id, content_hash) DO UPDATE SET cleared_at = NULL`,
		slug, id, no, actorID, hash); err != nil {
		return Result{}, err
	}
	if err := writeAudit(ctx, tx, slug, id, "approve", actorID, map[string]any{"versionNo": no, "contentHash": hash}); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return Result{Slug: slug, ID: id, VersionNo: no, Status: "approved", ContentHash: hash}, nil
}

func (s PgService) Withdraw(ctx context.Context, slug, id string, versionNo int, ifMatch, actorID string) (Result, error) {
	k, tx, err := s.begin(ctx, slug, id)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	no, st, hash, err := s.current(ctx, k, tx, id, versionNo, ifMatch)
	if err != nil {
		return Result{}, err
	}
	if st.status != "in_review" {
		return Result{}, ErrWrongState
	}
	if _, err := tx.Exec(ctx,
		`UPDATE `+k.table+` SET status = 'draft', submitted_by = NULL WHERE `+k.idCol+` = $1 AND version_no = $2`, id, no); err != nil {
		return Result{}, err
	}
	cleared, err := clearApprovals(ctx, tx, slug, id, no)
	if err != nil {
		return Result{}, err
	}
	if err := writeAudit(ctx, tx, slug, id, "withdraw", actorID,
		map[string]any{"versionNo": no, "contentHash": hash, "clearedApprovals": cleared}); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return Result{Slug: slug, ID: id, VersionNo: no, Status: "draft", ContentHash: hash}, nil
}

func (s PgService) EditDraft(ctx context.Context, slug, id string, versionNo int, ifMatch string, body []byte, actorID string) (Result, error) {
	k, tx, err := s.begin(ctx, slug, id)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	no, st, oldHash, err := s.current(ctx, k, tx, id, versionNo, ifMatch)
	if err != nil {
		return Result{}, err
	}
	if st.status != "draft" && st.status != "in_review" {
		return Result{}, ErrWrongState
	}
	if err := k.updateBody(ctx, tx, id, no, body); err != nil {
		return Result{}, mapErr(err)
	}
	hash, err := k.hash(ctx, tx, id, no)
	if err != nil {
		return Result{}, mapErr(err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE `+k.table+` SET status = 'draft', content_hash = $3, submitted_by = NULL WHERE `+k.idCol+` = $1 AND version_no = $2`,
		id, no, hash); err != nil {
		return Result{}, err
	}
	var cleared int64
	if hash != oldHash || st.status == "in_review" {
		if cleared, err = clearApprovals(ctx, tx, slug, id, no); err != nil {
			return Result{}, err
		}
	}
	if err := writeAudit(ctx, tx, slug, id, "edit", actorID, map[string]any{
		"versionNo": no, "contentHash": hash, "previousHash": oldHash, "previousStatus": st.status, "clearedApprovals": cleared,
	}); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return Result{Slug: slug, ID: id, VersionNo: no, Status: "draft", ContentHash: hash}, nil
}
