package contentpublish

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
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
	Reviewer  Reviewer
	Log       *slog.Logger
}

// Register mounts the routes on the guarded content-admin router. Only
// publish roles reach them; any other author role is answered forbidden_role,
// which the guard records as a denied audit row.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if d.DB != nil { // keep the interface nil, not a typed nil pointer
		svc := PgService{DB: d.DB, AllowSelfApproval: SelfApprovalAllowed()}
		h.Service = svc
		h.Reviewer = svc
		h.Scheduler = PgScheduler{DB: d.DB}
	}
	r.Post("/{slug}/{id}/submit", h.submit)
	r.Post("/{slug}/{id}/withdraw", h.withdraw)
	r.Put("/{slug}/{id}/draft", h.editDraft)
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
	case errors.Is(err, ErrStaleDraft):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "stale_draft"})
	case errors.Is(err, ErrSelfApproval):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "self_approval"})
	case errors.Is(err, ErrWrongState):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "invalid_state"})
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
	res, err := h.Service.Approve(r.Context(), slug, id, no, ifMatch(r), actor)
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

// The content hash the caller saw, read from the If-Match header.
// Empty when the caller sent no header.
func ifMatch(r *http.Request) string {
	v := strings.TrimSpace(r.Header.Get("If-Match"))
	v = strings.TrimPrefix(v, "W/")
	return strings.Trim(v, `"`)
}

// review checks the reviewer is wired, like begin does for the service.
func (h *Handler) review(w http.ResponseWriter, r *http.Request) (slug, id, actor string, ok bool) {
	slug, id, actor, ok = h.begin(w, r)
	if !ok {
		return
	}
	if h.Reviewer == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return "", "", "", false
	}
	return
}

func (h *Handler) submit(w http.ResponseWriter, r *http.Request) {
	slug, id, actor, ok := h.review(w, r)
	if !ok {
		return
	}
	no, ok := versionID(w, r)
	if !ok {
		return
	}
	res, err := h.Reviewer.Submit(r.Context(), slug, id, no, ifMatch(r), actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) withdraw(w http.ResponseWriter, r *http.Request) {
	slug, id, actor, ok := h.review(w, r)
	if !ok {
		return
	}
	no, ok := versionID(w, r)
	if !ok {
		return
	}
	res, err := h.Reviewer.Withdraw(r.Context(), slug, id, no, ifMatch(r), actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// editDraft replaces a version's content in place. The body is the collection's
// content JSON; the version comes from the optional versionId query parameter.
func (h *Handler) editDraft(w http.ResponseWriter, r *http.Request) {
	slug, id, actor, ok := h.review(w, r)
	if !ok {
		return
	}
	no := 0
	if q := r.URL.Query().Get("versionId"); q != "" {
		n, err := strconv.Atoi(q)
		if err != nil || n < 1 {
			writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "validation_failed"})
			return
		}
		no = n
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"error": "validation_failed"})
		return
	}
	res, err := h.Reviewer.EditDraft(r.Context(), slug, id, no, ifMatch(r), body, actor)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}
