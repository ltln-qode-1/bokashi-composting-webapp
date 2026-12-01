package consent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// Objection is a standing objection to marketing.
type Objection struct {
	ObjectedAt     time.Time
	SuppressedFrom time.Time
}

// ObjectionRepo is the persistence the objection routes use.
type ObjectionRepo interface {
	// Create records the objection and queues the side-effects job in one
	// transaction. created is false when the user already objected.
	Create(ctx context.Context, userID, source string) (o Objection, created bool, err error)
	// Lift removes the objection and reports whether one existed. It never
	// writes consent.
	Lift(ctx context.Context, userID string) (bool, error)
}

type objectionBody struct {
	Source string `json:"source"`
}

// ObjectionResponse is the POST /api/me/objections body.
type ObjectionResponse struct {
	Created        bool   `json:"created"`
	ObjectedAt     string `json:"objectedAt"`
	SuppressedFrom string `json:"suppressedFrom"`
}

// LiftResponse is the DELETE /api/me/objections body.
type LiftResponse struct {
	Lifted bool `json:"lifted"`
}

func (h *Handler) createObjection(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Objections == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	var body objectionBody
	if r.ContentLength != 0 {
		dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&body); err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, "invalid body")
			return
		}
	}
	source := body.Source
	if source == "" {
		source = sourceAPI
	}
	if !validSources[source] {
		writeError(w, http.StatusBadRequest, "invalid source")
		return
	}
	o, created, err := h.Objections.Create(r.Context(), u.ID.String(), source)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, ObjectionResponse{
		Created:        created,
		ObjectedAt:     o.ObjectedAt.UTC().Format(time.RFC3339),
		SuppressedFrom: o.SuppressedFrom.UTC().Format(time.RFC3339),
	})
}

func (h *Handler) liftObjection(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Objections == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	lifted, err := h.Objections.Lift(r.Context(), u.ID.String())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, LiftResponse{Lifted: lifted})
}

// PgObjectionRepo is the Postgres ObjectionRepo.
type PgObjectionRepo struct {
	pool *pgxpool.Pool
	q    *store.Queries
}

// NewPgObjectionRepo builds the repo over pool; q must be built on the same pool.
func NewPgObjectionRepo(pool *pgxpool.Pool, q *store.Queries) *PgObjectionRepo {
	return &PgObjectionRepo{pool: pool, q: q}
}

// Create inserts the objection (suppressed_from is set by the insert itself)
// and enqueues the side-effects job in the same transaction.
func (r *PgObjectionRepo) Create(ctx context.Context, userID, source string) (Objection, bool, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return Objection{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := r.q.WithTx(tx)

	if err := q.LockConsentUser(ctx, userID); err != nil {
		return Objection{}, false, err
	}
	n, err := q.InsertMarketingObjection(ctx, store.InsertMarketingObjectionParams{UserID: userID, Source: source})
	if err != nil {
		return Objection{}, false, err
	}
	created := n > 0
	if _, err := q.DeleteRecSlatesForUser(ctx, userID); err != nil {
		return Objection{}, false, err
	}
	if created {
		if err := q.EnqueueConsentJob(ctx, store.EnqueueConsentJobParams{
			DedupKey: "objection:" + uuid.NewString(),
			UserID:   userID,
		}); err != nil {
			return Objection{}, false, err
		}
	}
	row, err := q.GetMarketingObjection(ctx, userID)
	if err != nil {
		return Objection{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Objection{}, false, err
	}
	return Objection{ObjectedAt: row.ObjectedAt.Time, SuppressedFrom: row.SuppressedFrom.Time}, created, nil
}

// Lift deletes the objection row; consent_current is untouched.
func (r *PgObjectionRepo) Lift(ctx context.Context, userID string) (bool, error) {
	n, err := r.q.DeleteMarketingObjection(ctx, userID)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}
