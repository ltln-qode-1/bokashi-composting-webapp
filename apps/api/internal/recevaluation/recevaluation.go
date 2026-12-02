// Package recevaluation serves GET /api/admin/recommendations/evaluation, the
// click-through and completion rate of the recommendation slates per arm and
// surface. The data comes from the impression, outcome, arm and slate tables.
// The response holds counts and rates with no user id, and each read leaves an
// audit row as its only write.
package recevaluation

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

const (
	dayLayout     = "2006-01-02"
	maxRangeDay   = 366
	maxSurfaceLen = 100

	CodeInvalidDate   = "invalid_date"
	CodeInvalidRange  = "invalid_range"
	CodeInvalidParam  = "invalid_param"
	CodeForbiddenRole = "forbidden_role"

	auditAction   = "recommendations.evaluation.read"
	auditResource = "rec_evaluation"
)

// Row is one arm on one surface. Ctr and CompletionRate are null when no
// impression was shown.
type Row struct {
	Arm            string   `json:"arm"`
	Surface        string   `json:"surface"`
	Impressions    int      `json:"impressions"`
	Clicks         int      `json:"clicks"`
	Completions    int      `json:"completions"`
	Ctr            *float64 `json:"ctr"`
	CompletionRate *float64 `json:"completionRate"`
}

// Evaluation is the response body.
type Evaluation struct {
	From    string  `json:"from"`
	To      string  `json:"to"`
	Surface *string `json:"surface"`
	Arms    []Row   `json:"arms"`
}

// Store is the read-only data source. from and to are inclusive YYYY-MM-DD
// days; surface is "" for every surface.
type Store interface {
	Evaluate(ctx context.Context, from, to, surface string) ([]Row, error)
}

// Handler serves the evaluation route. A nil Store answers 503 and a nil
// Audit skips the audit write.
type Handler struct {
	Store Store
	Audit audit.Execer
	Log   *slog.Logger
}

// Register mounts the route on r, which is the /api sub-router.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if d.DB != nil { // keep the interfaces nil, not typed nil pointers
		h.Store = PgStore{DB: d.DB}
		h.Audit = d.DB
	}
	h.Routes(r)
}

// Routes mounts the handler behind admin-only access; a 403 leaves a denied
// audit row.
func (h *Handler) Routes(r chi.Router) {
	guard := audit.DeniedOnForbidden(h.Audit, func(req *http.Request) audit.Entry {
		e := audit.Entry{Action: auditAction, ResourceType: auditResource}
		if u, ok := auth.UserFrom(req.Context()); ok {
			e.ActorID = u.ID.String()
		}
		return e
	}, func(ctx context.Context, err error) { h.logger().ErrorContext(ctx, "audit denied evaluation read", "err", err) })
	r.With(guard, requireAdmin).Get("/admin/recommendations/evaluation", h.evaluation)
}

// requireAdmin answers 401 to anonymous requests and 403 forbidden_role to
// signed-in non-admins. users.is_admin is the only analytics role in the repo.
func requireAdmin(next http.Handler) http.Handler {
	allowed := auth.RequireAdmin(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, ok := auth.UserFrom(r.Context()); ok && !u.IsAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": CodeForbiddenRole})
			return
		}
		allowed.ServeHTTP(w, r)
	})
}

func (h *Handler) logger() *slog.Logger {
	if h.Log != nil {
		return h.Log
	}
	return slog.Default()
}

// parseRange validates from and to: both required ISO dates, from not after
// to, at most maxRangeDay days inclusive.
func parseRange(from, to string) (string, bool) {
	f, err := time.Parse(dayLayout, from)
	if err != nil {
		return CodeInvalidDate, false
	}
	t, err := time.Parse(dayLayout, to)
	if err != nil {
		return CodeInvalidDate, false
	}
	if f.After(t) || int(t.Sub(f).Hours()/24)+1 > maxRangeDay {
		return CodeInvalidRange, false
	}
	return "", true
}

func (h *Handler) evaluation(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, to, surface := q.Get("from"), q.Get("to"), q.Get("surface")
	if code, ok := parseRange(from, to); !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
		return
	}
	if len(surface) > maxSurfaceLen {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": CodeInvalidParam})
		return
	}
	if h.Store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database not configured"})
		return
	}
	rows, err := h.Store.Evaluate(r.Context(), from, to, surface)
	if err != nil {
		h.logger().ErrorContext(r.Context(), "read recommendation evaluation", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	h.recordRead(r, from, to, surface)
	res := Evaluation{From: from, To: to, Arms: rows}
	if res.Arms == nil {
		res.Arms = []Row{}
	}
	if surface != "" {
		res.Surface = &surface
	}
	writeJSON(w, http.StatusOK, res)
}

// recordRead appends the success audit row. A failed write is logged and
// never changes the response.
func (h *Handler) recordRead(r *http.Request, from, to, surface string) {
	if h.Audit == nil {
		return
	}
	e := audit.Entry{
		Action: auditAction, ResourceType: auditResource, Outcome: audit.OutcomeSuccess,
		Detail: map[string]any{"from": from, "to": to, "surface": surface},
	}
	if u, ok := auth.UserFrom(r.Context()); ok {
		e.ActorID = u.ID.String()
	}
	if err := audit.WriteAudit(r.Context(), h.Audit, e); err != nil {
		h.logger().ErrorContext(r.Context(), "audit evaluation read", "err", err)
	}
}

// Rates fills Ctr and CompletionRate from the counts.
func Rates(row Row) Row {
	row.Ctr = ratio(row.Clicks, row.Impressions)
	row.CompletionRate = ratio(row.Completions, row.Impressions)
	return row
}

// ratio returns num/den, nil when den is 0.
func ratio(num, den int) *float64 {
	if den == 0 {
		return nil
	}
	v := float64(num) / float64(den)
	return &v
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
