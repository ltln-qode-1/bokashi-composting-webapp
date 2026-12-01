package streakclose

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

const (
	maxOutage    = 31 * 24 * time.Hour
	maxSourceLen = 100
	maxBody      = 4 << 10

	// ActionCreateOutage is written to gam_outage_audit.
	ActionCreateOutage = "create"
)

// Outage is a registered platform outage window.
type Outage struct {
	ID       string    `json:"id"`
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
	Source   string    `json:"source"`
}

// OutageInput is the request body.
type OutageInput struct {
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
	Source   string    `json:"source"`
}

// Validate checks the window.
func (in OutageInput) Validate() error {
	switch {
	case in.StartsAt.IsZero() || in.EndsAt.IsZero():
		return errors.New("startsAt and endsAt are required")
	case !in.EndsAt.After(in.StartsAt):
		return errors.New("endsAt must be after startsAt")
	case in.EndsAt.Sub(in.StartsAt) > maxOutage:
		return errors.New("an outage window may span at most 31 days")
	case strings.TrimSpace(in.Source) == "" || len(in.Source) > maxSourceLen:
		return errors.New("source is required (at most 100 characters)")
	}
	return nil
}

// Store creates outage windows and their audit rows in one transaction.
type Store struct{ DB Pool }

// Create inserts the window and the audit entry.
func (s Store) Create(ctx context.Context, actor string, in OutageInput) (Outage, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Outage{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	o := Outage{ID: uuid.NewString(), StartsAt: in.StartsAt.UTC(), EndsAt: in.EndsAt.UTC(), Source: strings.TrimSpace(in.Source)}
	if _, err := tx.Exec(ctx, `INSERT INTO gam_platform_outages (id, starts_at, ends_at, source)
		VALUES ($1, $2, $3, $4)`, o.ID, o.StartsAt, o.EndsAt, o.Source); err != nil {
		return Outage{}, err
	}
	detail, err := json.Marshal(map[string]any{"startsAt": o.StartsAt, "endsAt": o.EndsAt, "source": o.Source})
	if err != nil {
		return Outage{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO gam_outage_audit (actor_id, action, outage_id, detail)
		VALUES ($1, $2, $3, $4::jsonb)`, actor, ActionCreateOutage, o.ID, string(detail)); err != nil {
		return Outage{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Outage{}, err
	}
	return o, nil
}

// Handler serves POST /api/admin/gamification/outages.
type Handler struct {
	Store *Store // nil means no database: answer 503
	Log   *slog.Logger
}

// Register mounts the admin route on the /api sub-router.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if d.DB != nil {
		h.Store = &Store{DB: d.DB}
	}
	r.With(auth.RequireAdmin).Post("/admin/gamification/outages", h.create)
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database not configured"})
		return
	}
	u, ok := auth.UserFrom(r.Context())
	if !ok || !u.IsAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	var in OutageInput
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if err := in.Validate(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	o, err := h.Store.Create(r.Context(), u.ID.String(), in)
	if err != nil {
		log := h.Log
		if log == nil {
			log = slog.Default()
		}
		log.ErrorContext(r.Context(), "create gamification outage", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	writeJSON(w, http.StatusCreated, o)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
