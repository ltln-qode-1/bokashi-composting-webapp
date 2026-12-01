// Package contentpublish serves POST /content-admin/{slug}/{id}/publish,
// /unpublish and /approve for tutorials and FAQs. A publish needs an approval
// of the exact version, re-validates the draft, and in one transaction swaps
// the live version, writes content_publication and audit_log rows and
// enqueues a content bundle rebuild on the Postgres queue.
package contentpublish

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentbundle"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/faqs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
)

const (
	SlugTutorials = "tutorials"
	SlugFAQs      = "faqs"
)

var (
	ErrNotFound         = errors.New("contentpublish: not found")
	ErrApprovalRequired = errors.New("contentpublish: approval required")
	ErrInvalid          = errors.New("contentpublish: invalid content")
	ErrConflict         = errors.New("contentpublish: conflict")
	ErrStaleDraft       = errors.New("contentpublish: stale draft")
	ErrSelfApproval     = errors.New("contentpublish: self approval")
	ErrWrongState       = errors.New("contentpublish: wrong state")
)

// Result is the body of a successful publish, unpublish or approve.
type Result struct {
	Slug      string `json:"slug"`
	ID        string `json:"id"`
	VersionNo int    `json:"versionId"`
	Status    string `json:"status"`
	// ContentHash is set by the review routes: the sha256 the state applies to.
	ContentHash string `json:"contentHash,omitempty"`
}

// Service is what the handlers need. versionNo 0 means the latest version.
type Service interface {
	Publish(ctx context.Context, slug, id string, versionNo int, actorID string) (Result, error)
	Unpublish(ctx context.Context, slug, id, actorID string) (Result, error)
	Approve(ctx context.Context, slug, id string, versionNo int, ifMatch, actorID string) (Result, error)
}

// PgService implements Service on Postgres.
type PgService struct {
	DB *pgxpool.Pool
	// Locale is rebuilt after a change; empty means contentbundle.DefaultLocale.
	Locale string
	// AllowSelfApproval switches the four-eyes rule off: the person who
	// authored or submitted a version may then approve it.
	AllowSelfApproval bool
}

// kind is the per-collection part of the transaction.
type kind struct {
	latest    func(context.Context, pgx.Tx, string) (int, error)
	validate  func(context.Context, pgx.Tx, string, int) error
	publish   func(context.Context, pgx.Tx, string, int) error
	unpublish func(context.Context, pgx.Tx, string) (int, error)
	lockSQL   string
	// table and idCol name the version table, for the review routes.
	table, idCol string
	hash         func(context.Context, pgx.Tx, string, int) (string, error)
	updateBody   func(context.Context, pgx.Tx, string, int, []byte) error
}

var kinds = map[string]kind{
	SlugTutorials: {
		latest: tutorials.LatestVersionNo, validate: tutorials.ValidateForPublish,
		publish: tutorials.PublishTx, unpublish: tutorials.UnpublishTx,
		lockSQL: `SELECT id FROM tutorials WHERE id = $1 FOR UPDATE`,
		table:   "tutorial_versions", idCol: "tutorial_id",
		hash: tutorials.ContentHashTx, updateBody: tutorials.UpdateContentTx,
	},
	SlugFAQs: {
		latest: faqs.LatestVersionNo, validate: faqs.ValidateForPublish,
		publish: faqs.PublishTx, unpublish: faqs.UnpublishTx,
		lockSQL: `SELECT id FROM faqs WHERE id = $1 FOR UPDATE`,
		table:   "faq_versions", idCol: "faq_id",
		hash: faqs.ContentHashTx, updateBody: faqs.UpdateContentTx,
	},
}

// Known reports whether slug names a publishable collection.
func Known(slug string) bool {
	_, ok := kinds[slug]
	return ok
}

// mapErr turns the collections' sentinel errors into this package's.
func mapErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, tutorials.ErrInvalid), errors.Is(err, faqs.ErrInvalid):
		return fmt.Errorf("%w: %s", ErrInvalid, err)
	case errors.Is(err, tutorials.ErrNotFound), errors.Is(err, faqs.ErrNotFound), errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case errors.Is(err, tutorials.ErrConflict), errors.Is(err, faqs.ErrConflict):
		return ErrConflict
	}
	return err
}

// begin opens a transaction and locks the document row, so concurrent
// publishes of one document run one after the other.
func (s PgService) begin(ctx context.Context, slug, id string) (kind, pgx.Tx, error) {
	k, ok := kinds[slug]
	if !ok {
		return kind{}, nil, ErrNotFound
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return kind{}, nil, err
	}
	var locked string
	if err := tx.QueryRow(ctx, k.lockSQL, id).Scan(&locked); err != nil {
		_ = tx.Rollback(ctx)
		return kind{}, nil, mapErr(err)
	}
	return k, tx, nil
}

func resolve(ctx context.Context, k kind, tx pgx.Tx, id string, versionNo int) (int, error) {
	if versionNo > 0 {
		return versionNo, nil
	}
	n, err := k.latest(ctx, tx, id)
	return n, mapErr(err)
}

func (s PgService) Publish(ctx context.Context, slug, id string, versionNo int, actorID string) (Result, error) {
	k, tx, err := s.begin(ctx, slug, id)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	no, err := resolve(ctx, k, tx, id, versionNo)
	if err != nil {
		return Result{}, err
	}
	if err := k.validate(ctx, tx, id, no); err != nil {
		return Result{}, mapErr(err)
	}
	hash, err := k.hash(ctx, tx, id, no)
	if err != nil {
		return Result{}, mapErr(err)
	}
	var approvalID int64
	err = tx.QueryRow(ctx,
		`SELECT id FROM content_approval
		 WHERE slug = $1 AND content_id = $2 AND version_no = $3 AND content_hash = $4 AND cleared_at IS NULL
		 ORDER BY id DESC LIMIT 1`,
		slug, id, no, hash).Scan(&approvalID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{}, ErrApprovalRequired
	}
	if err != nil {
		return Result{}, err
	}
	if err := k.publish(ctx, tx, id, no); err != nil {
		return Result{}, mapErr(err)
	}
	if err := s.record(ctx, tx, slug, id, no, "publish", actorID, &approvalID); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return Result{Slug: slug, ID: id, VersionNo: no, Status: "published"}, nil
}

func (s PgService) Unpublish(ctx context.Context, slug, id, actorID string) (Result, error) {
	k, tx, err := s.begin(ctx, slug, id)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	no, err := k.unpublish(ctx, tx, id)
	if err != nil {
		return Result{}, mapErr(err)
	}
	if err := s.record(ctx, tx, slug, id, no, "unpublish", actorID, nil); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return Result{Slug: slug, ID: id, VersionNo: no, Status: "draft"}, nil
}

// record writes the publication ledger row, the audit row and the bundle
// rebuild job, all in the caller's transaction so none exists without the
// change it describes.
func (s PgService) record(ctx context.Context, tx pgx.Tx, slug, id string, no int, action, actorID string, approvalID *int64) error {
	if _, err := tx.Exec(ctx,
		`INSERT INTO content_publication (slug, content_id, version_no, action, actor_id, approval_id) VALUES ($1, $2, $3, $4, $5, $6)`,
		slug, id, no, action, actorID, approvalID); err != nil {
		return err
	}
	if err := audit.WriteAudit(ctx, tx, audit.Entry{
		ActorID: actorID, Action: action, ResourceType: slug, ResourceID: id,
		Outcome: audit.OutcomeSuccess, Detail: map[string]any{"versionNo": no},
	}); err != nil {
		return err
	}
	locale := s.Locale
	if locale == "" {
		locale = contentbundle.DefaultLocale
	}
	_, err := contentbundle.EnqueueExec(ctx, tx, locale)
	return err
}
