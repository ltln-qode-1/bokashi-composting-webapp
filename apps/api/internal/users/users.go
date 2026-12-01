// Package users owns admin user management under /api/admin/users (BCW-4):
// list/search, promote/demote and disable/re-enable. There is deliberately no
// delete endpoint. Every route sits behind auth.RequireAdmin.
package users

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

const (
	statusActive   = "active"
	statusDisabled = "disabled"

	defaultLimit = 50
	maxLimit     = 100
	maxBodyBytes = 1 << 10
)

// Querier is the slice of *store.Queries the handlers use.
type Querier interface {
	ListAdminUsers(ctx context.Context, arg store.ListAdminUsersParams) ([]store.ListAdminUsersRow, error)
	GetUserByID(ctx context.Context, id uuid.UUID) (store.User, error)
	CountActiveAdmins(ctx context.Context) (int64, error)
	UpdateUserAccess(ctx context.Context, arg store.UpdateUserAccessParams) (store.User, error)
	DeleteUserSessions(ctx context.Context, userID uuid.UUID) error
}

// Handler serves the /api/admin/users routes.
type Handler struct {
	Store Querier // nil means no database: answer 503
	Log   *slog.Logger
}

// Register mounts the routes on r, which is the /api sub-router.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if d.Queries != nil { // keep the interface nil, not a typed nil pointer
		h.Store = d.Queries
	}
	if h.Log == nil {
		h.Log = slog.Default()
	}
	h.Routes(r)
}

// Routes mounts the handlers (behind RequireAdmin) on r. They are attached
// directly rather than via r.Route("/admin"), which the analytics package
// already owns.
func (h *Handler) Routes(r chi.Router) {
	admin := r.With(auth.RequireAdmin)
	admin.Get("/admin/users", h.list)
	admin.Patch("/admin/users/{id}", h.patch)
}

// ---- wire types -----------------------------------------------------------

type userItem struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Email          string  `json:"email"`
	AvatarURL      *string `json:"avatarUrl"`
	IsAdmin        bool    `json:"isAdmin"`
	Status         string  `json:"status"`
	CreatedAt      string  `json:"createdAt"`
	LastLoginAt    *string `json:"lastLoginAt"`
	CompletedItems int64   `json:"completedItems"`
}

type listResponse struct {
	Items      []userItem `json:"items"`
	NextCursor *string    `json:"nextCursor"`
}

type patchRequest struct {
	IsAdmin *bool   `json:"isAdmin"`
	Status  *string `json:"status"`
}

// ---- handlers -------------------------------------------------------------

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		writeError(w, http.StatusServiceUnavailable, "database not configured")
		return
	}
	q := r.URL.Query()
	var arg store.ListAdminUsersParams
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		arg.Q = pgtype.Text{String: v, Valid: true}
	}
	switch v := q.Get("status"); v {
	case "", "all":
	case statusActive, statusDisabled:
		arg.Status = pgtype.Text{String: v, Valid: true}
	default:
		writeError(w, http.StatusBadRequest, "bad status")
		return
	}
	limit := defaultLimit
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxLimit {
			writeError(w, http.StatusBadRequest, "bad limit")
			return
		}
		limit = n
	}
	arg.RowLimit = int32(limit + 1) // one extra row says whether there is a next page
	if c := q.Get("cursor"); c != "" {
		ts, id, ok := decodeCursor(c)
		if !ok {
			writeError(w, http.StatusBadRequest, "bad cursor")
			return
		}
		arg.CursorTs = pgtype.Timestamptz{Time: ts, Valid: true}
		arg.CursorID = uuid.NullUUID{UUID: id, Valid: true}
	}

	rows, err := h.Store.ListAdminUsers(r.Context(), arg)
	if err != nil {
		h.Log.ErrorContext(r.Context(), "list users", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	resp := listResponse{Items: []userItem{}}
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[len(rows)-1]
		c := encodeCursor(last.CreatedAt.Time, last.ID)
		resp.NextCursor = &c
	}
	for _, row := range rows {
		resp.Items = append(resp.Items, userItem{
			ID:             row.ID.String(),
			Name:           row.Name.String,
			Email:          row.Email,
			AvatarURL:      optString(row.AvatarUrl),
			IsAdmin:        row.IsAdmin,
			Status:         row.Status,
			CreatedAt:      formatTime(row.CreatedAt.Time),
			LastLoginAt:    optTime(row.LastLoginAt),
			CompletedItems: row.CompletedItems,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) patch(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		writeError(w, http.StatusServiceUnavailable, "database not configured")
		return
	}
	ctx := r.Context()
	id, err := uuid.Parse(chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	var body patchRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || (body.IsAdmin == nil && body.Status == nil) {
		writeError(w, http.StatusBadRequest, "body must set isAdmin and/or status")
		return
	}
	if body.Status != nil && *body.Status != statusActive && *body.Status != statusDisabled {
		writeError(w, http.StatusBadRequest, "bad status")
		return
	}

	self, _ := auth.UserFrom(ctx) // RequireAdmin guarantees a user
	if self.ID == id {
		writeError(w, http.StatusConflict, "admins cannot edit themselves")
		return
	}

	target, err := h.Store.GetUserByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		h.Log.ErrorContext(ctx, "get user", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}

	if removesActiveAdmin(target, body) {
		n, err := h.Store.CountActiveAdmins(ctx)
		if err != nil {
			h.Log.ErrorContext(ctx, "count admins", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
		if n <= 1 {
			writeError(w, http.StatusConflict, "cannot remove the last active admin")
			return
		}
	}

	arg := store.UpdateUserAccessParams{ID: id}
	if body.IsAdmin != nil {
		arg.IsAdmin = pgtype.Bool{Bool: *body.IsAdmin, Valid: true}
	}
	if body.Status != nil {
		arg.Status = pgtype.Text{String: *body.Status, Valid: true}
	}
	updated, err := h.Store.UpdateUserAccess(ctx, arg)
	if errors.Is(err, pgx.ErrNoRows) {
		// The query's own guard refused it: a concurrent request removed the
		// other admins between the check above and this update.
		writeError(w, http.StatusConflict, "cannot remove the last active admin")
		return
	}
	if err != nil {
		h.Log.ErrorContext(ctx, "update user", "err", err)
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	if updated.Status == statusDisabled {
		if err := h.Store.DeleteUserSessions(ctx, id); err != nil {
			// The user is already disabled and GetSessionUser rejects them, so
			// a leftover row cannot authenticate; still report the failure.
			h.Log.ErrorContext(ctx, "delete user sessions", "err", err)
			writeError(w, http.StatusInternalServerError, "internal error")
			return
		}
	}
	// completedItems is not part of the updated row; report it as listed.
	writeJSON(w, http.StatusOK, userItem{
		ID:          updated.ID.String(),
		Name:        updated.Name.String,
		Email:       updated.Email,
		AvatarURL:   optString(updated.AvatarUrl),
		IsAdmin:     updated.IsAdmin,
		Status:      updated.Status,
		CreatedAt:   formatTime(updated.CreatedAt.Time),
		LastLoginAt: optTime(updated.LastLoginAt),
	})
}

// removesActiveAdmin reports whether applying body to u would take away an
// active admin (demote, or disable an admin).
func removesActiveAdmin(u store.User, body patchRequest) bool {
	if !u.IsAdmin || u.Status != statusActive {
		return false
	}
	if body.IsAdmin != nil && !*body.IsAdmin {
		return true
	}
	return body.Status != nil && *body.Status == statusDisabled
}

// ---- helpers --------------------------------------------------------------

func encodeCursor(ts time.Time, id uuid.UUID) string {
	raw := ts.UTC().Format(time.RFC3339Nano) + "|" + id.String()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(c string) (time.Time, uuid.UUID, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	tsPart, idPart, ok := strings.Cut(string(raw), "|")
	if !ok {
		return time.Time{}, uuid.Nil, false
	}
	ts, err := time.Parse(time.RFC3339Nano, tsPart)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	id, err := uuid.Parse(idPart)
	if err != nil {
		return time.Time{}, uuid.Nil, false
	}
	return ts, id, true
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func optTime(t pgtype.Timestamptz) *string {
	if !t.Valid {
		return nil
	}
	s := formatTime(t.Time)
	return &s
}

func optString(t pgtype.Text) *string {
	if !t.Valid || t.String == "" {
		return nil
	}
	return &t.String
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
