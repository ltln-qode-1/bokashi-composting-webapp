package tutorials

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

// Handler serves the admin tutorials endpoints.
type Handler struct {
	Store Store
	Log   *slog.Logger
}

// Register mounts the handlers on r behind auth.RequireAdmin.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if d.DB != nil { // keep the interface nil, not a typed nil pointer
		h.Store = PgStore{DB: d.DB}
	}
	h.Routes(r)
}

func (h *Handler) Routes(r chi.Router) {
	admin := r.With(auth.RequireAdmin)
	admin.Get("/admin/tutorials", h.list)
	admin.Post("/admin/tutorials", h.create)
	admin.Get("/admin/tutorials/{id}/versions", h.versions)
	admin.Post("/admin/tutorials/{id}/versions", h.newVersion)
	admin.Get("/admin/tutorials/{id}/versions/{no}", h.get)
	admin.Post("/admin/tutorials/{id}/versions/{no}/schedule", h.schedule)
	admin.Post("/admin/tutorials/{id}/versions/{no}/publish", h.publish)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrInvalid):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "validation_failed", "detail": err.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	case errors.Is(err, ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "version is not in a state that allows this"})
	default:
		if h.Log != nil {
			h.Log.ErrorContext(r.Context(), "tutorials request failed", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
	}
}

func (h *Handler) ready(w http.ResponseWriter) bool {
	if h.Store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return false
	}
	return true
}

func readContent(w http.ResponseWriter, r *http.Request, id string) (Content, error) {
	var c Content
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&c); err != nil {
		return c, ErrInvalid
	}
	return NormalizeFor(id, c)
}

func versionNo(r *http.Request) (int, error) {
	n, err := strconv.Atoi(chi.URLParam(r, "no"))
	if err != nil || n < 1 {
		return 0, ErrNotFound
	}
	return n, nil
}

func (h *Handler) list(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	vs, err := h.Store.Latest(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tutorials": vs})
}

func (h *Handler) create(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	c, err := readContent(w, r, "")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u, _ := auth.UserFrom(r.Context())
	v, err := h.Store.Create(r.Context(), u.ID.String(), c)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (h *Handler) versions(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	vs, err := h.Store.List(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if len(vs) == 0 {
		h.fail(w, r, ErrNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": vs})
}

func (h *Handler) newVersion(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	c, err := readContent(w, r, chi.URLParam(r, "id"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u, _ := auth.UserFrom(r.Context())
	v, err := h.Store.NewVersion(r.Context(), chi.URLParam(r, "id"), u.ID.String(), c)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	n, err := versionNo(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	v, err := h.Store.Get(r.Context(), chi.URLParam(r, "id"), n)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *Handler) schedule(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	n, err := versionNo(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	var body struct {
		PublishAt time.Time `json:"publishAt"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil || body.PublishAt.IsZero() {
		h.fail(w, r, ErrInvalid)
		return
	}
	if err := h.Store.Schedule(r.Context(), chi.URLParam(r, "id"), n, body.PublishAt); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) publish(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	n, err := versionNo(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.Store.Publish(r.Context(), chi.URLParam(r, "id"), n); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
