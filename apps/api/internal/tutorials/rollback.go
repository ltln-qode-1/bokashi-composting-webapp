package tutorials

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

// ErrRollbackNoop means the chosen version is already the live one.
var ErrRollbackNoop = errors.New("tutorials: rollback to the current version")

// RollbackResult is the body of a successful rollback.
type RollbackResult struct {
	ID                string `json:"id"`
	NewVersion        int    `json:"newVersion"`
	CopiedFromVersion int    `json:"copiedFromVersion"`
	Status            Status `json:"status"`
}

// Rollbacker copies an earlier version into a new draft version.
type Rollbacker interface {
	Rollback(ctx context.Context, id string, fromVersion int, actorID string) (RollbackResult, error)
}

// Rollback writes version fromVersion's payload as version max+1 in draft
// status and records an audit row in the same transaction. History is only
// appended to; the live version and published_version_no are not touched
// until a normal publish.
func (s PgStore) Rollback(ctx context.Context, id string, fromVersion int, actorID string) (RollbackResult, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return RollbackResult{}, err
	}
	defer tx.Rollback(ctx)
	var live *int
	if err := tx.QueryRow(ctx, `SELECT published_version_no FROM tutorials WHERE id = $1 FOR UPDATE`, id).Scan(&live); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return RollbackResult{}, ErrNotFound
		}
		return RollbackResult{}, err
	}
	src, err := scanVersion(tx.QueryRow(ctx,
		`SELECT `+versionCols+` FROM tutorial_versions WHERE tutorial_id = $1 AND version_no = $2`, id, fromVersion))
	if err != nil {
		return RollbackResult{}, err
	}
	if live != nil && *live == fromVersion {
		return RollbackResult{}, ErrRollbackNoop
	}
	var max int
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(version_no), 0) FROM tutorial_versions WHERE tutorial_id = $1`, id).Scan(&max); err != nil {
		return RollbackResult{}, err
	}
	nv, err := insertVersion(ctx, tx, id, max+1, actorID, src.Content)
	if err != nil {
		return RollbackResult{}, err
	}
	if err := audit.WriteAudit(ctx, tx, audit.Entry{
		ActorID: actorID, Action: "rollback", ResourceType: "tutorials", ResourceID: id,
		Outcome: audit.OutcomeSuccess,
		Detail:  map[string]any{"newVersion": nv.VersionNo, "copiedFromVersion": fromVersion},
	}); err != nil {
		return RollbackResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return RollbackResult{}, err
	}
	return RollbackResult{ID: id, NewVersion: nv.VersionNo, CopiedFromVersion: fromVersion, Status: Draft}, nil
}

// RollbackHandler serves POST /content-admin/{slug}/{id}/rollback. The
// router it is mounted on already carries the content role guard.
type RollbackHandler struct {
	Store Rollbacker
	Log   *slog.Logger
}

// RegisterRollback mounts the rollback route on the guarded content-admin router.
func RegisterRollback(r chi.Router, d *app.Deps) {
	h := &RollbackHandler{Log: d.Logger}
	if d.DB != nil { // keep the interface nil, not a typed nil pointer
		h.Store = PgStore{DB: d.DB}
	}
	r.Post("/{slug}/{id}/rollback", h.rollback)
}

func (h *RollbackHandler) rollback(w http.ResponseWriter, r *http.Request) {
	if chi.URLParam(r, "slug") != "tutorials" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return
	}
	if h.Store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	var body struct {
		VersionID int `json:"versionId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil || body.VersionID < 1 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "validation_failed"})
		return
	}
	u, _ := auth.UserFrom(r.Context())
	res, err := h.Store.Rollback(r.Context(), chi.URLParam(r, "id"), body.VersionID, u.ID.String())
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, res)
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
	case errors.Is(err, ErrRollbackNoop):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "rollback_noop"})
	default:
		if h.Log != nil {
			h.Log.ErrorContext(r.Context(), "tutorials rollback failed", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
	}
}
