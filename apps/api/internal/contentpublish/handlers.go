package contentpublish

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentguard"
)

// Handler serves the publish, unpublish and approve routes. The router it is
// mounted on already carries the content role guard.
type Handler struct {
	Service   Service
	Scheduler Scheduler
	Log       *slog.Logger
}

// Register mounts the routes on the guarded content-admin router. Only
// publish roles reach them; any other author role is answered forbidden_role,
// which the guard records as a denied audit row.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if d.DB != nil { // keep the interface nil, not a typed nil pointer
		h.Service = PgService{DB: d.DB}
		h.Scheduler = PgScheduler{DB: d.DB}
	}
	publishers := r.With(contentguard.RequireRole(contentguard.SessionRole, contentguard.PublishRoles...))
	publishers.Post("/{slug}/{id}/publish", h.publish)
	publishers.Post("/{slug}/{id}/unpublish", h.unpublish)
	publishers.Post("/{slug}/{id}/approve", h.approve)
	publishers.Post("/{slug}/{id}/schedule", h.schedule)
	publishers.Delete("/{slug}/{id}/schedule", h.cancelSchedule)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
	case errors.Is(err, ErrApprovalRequired):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "approval_required"})
	case errors.Is(err, ErrScheduleInPast):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "schedule_in_past"})
	case errors.Is(err, ErrScheduleConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "schedule_conflict"})
	case errors.Is(err, ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "conflict"})
	case errors.Is(err, ErrInvalid):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "validation_failed", "detail": err.Error()})
	default:
		if h.Log != nil {
			h.Log.ErrorContext(r.Context(), "content publish failed", "err", err)
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
	}
}

// begin checks the collection and the service, and returns the actor id.
func (h *Handler) begin(w http.ResponseWriter, r *http.Request) (slug, id, actor string, ok bool) {
	slug, id = chi.URLParam(r, "slug"), chi.URLParam(r, "id")
	if !Known(slug) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not_found"})
		return "", "", "", false
	}
	if h.Service == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return "", "", "", false
	}
	u, _ := auth.UserFrom(r.Context())
	return slug, id, u.ID.String(), true
}

// versionID reads the optional {"versionId": n} body; an empty body means the
// latest version.
func versionID(w http.ResponseWriter, r *http.Request) (int, bool) {
	var body struct {
		VersionID int `json:"versionId"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
	if (err != nil && !errors.Is(err, io.EOF)) || body.VersionID < 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "validation_failed"})
		return 0, false
	}
	return body.VersionID, true
}

func (h *Handler) publish(w http.ResponseWriter, r *http.Request) {
	slug, id, actor, ok := h.begin(w, r)
	if !ok {
		return
	}
	no, ok := versionID(w, r)
	if !ok {
		return
	}
	res, err := h.Service.Publish(r.Context(), slug, id, no, actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) approve(w http.ResponseWriter, r *http.Request) {
	slug, id, actor, ok := h.begin(w, r)
	if !ok {
		return
	}
	no, ok := versionID(w, r)
	if !ok {
		return
	}
	res, err := h.Service.Approve(r.Context(), slug, id, no, actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) unpublish(w http.ResponseWriter, r *http.Request) {
	slug, id, actor, ok := h.begin(w, r)
	if !ok {
		return
	}
	res, err := h.Service.Unpublish(r.Context(), slug, id, actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func validAction(a string) bool { return a == ActionPublish || a == ActionUnpublish }

func (h *Handler) schedule(w http.ResponseWriter, r *http.Request) {
	slug, id, actor, ok := h.begin(w, r)
	if !ok {
		return
	}
	if h.Scheduler == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	var body struct {
		Action            string    `json:"action"`
		At                time.Time `json:"at"`
		VersionID         int       `json:"versionId"`
		ReplaceScheduleID int64     `json:"replaceScheduleId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil ||
		!validAction(body.Action) || body.At.IsZero() || body.VersionID < 0 || body.ReplaceScheduleID < 0 {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "validation_failed"})
		return
	}
	res, err := h.Scheduler.Schedule(r.Context(), slug, id, ScheduleRequest{
		Action: body.Action, At: body.At.UTC(), VersionNo: body.VersionID, ReplaceID: body.ReplaceScheduleID,
	}, actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) cancelSchedule(w http.ResponseWriter, r *http.Request) {
	slug, id, actor, ok := h.begin(w, r)
	if !ok {
		return
	}
	if h.Scheduler == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	action := r.URL.Query().Get("action")
	if !validAction(action) {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "validation_failed"})
		return
	}
	res, err := h.Scheduler.CancelSchedule(r.Context(), slug, id, action, actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
