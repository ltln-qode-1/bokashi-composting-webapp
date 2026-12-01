// Package analyticsread serves the read-only admin analytics API over the
// rollup tables (funnel_step_daily, funnel_dropoff, user_engagement_segment,
// rollup_run). It returns counts only: no user id and no per-user row ever
// leaves this package, and nothing here writes.
package analyticsread

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

const (
	dayLayout   = "2006-01-02"
	maxRangeDay = 366
	maxIDLen    = 200

	CodeInvalidRange  = "invalid_range"
	CodeInvalidDate   = "invalid_date"
	CodeInvalidParam  = "invalid_param"
	CodeForbiddenRole = "forbidden_role"
)

// Segments is the closed set of segment names; each is always in the response,
// with 0 when nobody is in it.
var Segments = []string{"new", "activated", "engaged", "power", "at_risk", "dormant", "churned"}

// DayBases is the closed set of day_basis values.
var DayBases = []string{"account_tz", "utc_fallback"}

// StepRow is one funnel step summed over the requested cohort days.
type StepRow struct {
	StepIndex int `json:"stepIndex"`
	Entered   int `json:"entered"`
	Completed int `json:"completed"`
	// Conversion is completed / entered, null when nobody entered.
	Conversion *float64 `json:"conversion"`
}

// Funnel is the per-step funnel of one tutorial. DefinitionVersion is the
// newest definition version with rows in the range, null when there are none.
type Funnel struct {
	TutorialID        string    `json:"tutorialId"`
	From              string    `json:"from"`
	To                string    `json:"to"`
	DefinitionVersion *int      `json:"definitionVersion"`
	Steps             []StepRow `json:"steps"`
}

// DropOffRow is the transition FromStep -> ToStep. DropOffUsers is FromUsers
// minus ToUsers (never negative); ConversionRate is ToUsers / FromUsers, null
// when FromUsers is 0.
type DropOffRow struct {
	FromStep       int      `json:"fromStep"`
	ToStep         int      `json:"toStep"`
	FromUsers      int      `json:"fromUsers"`
	ToUsers        int      `json:"toUsers"`
	DropOffUsers   int      `json:"dropOffUsers"`
	ConversionRate *float64 `json:"conversionRate"`
}

// DropOff is the drop-off per step of one tutorial.
type DropOff struct {
	TutorialID        string       `json:"tutorialId"`
	From              string       `json:"from"`
	To                string       `json:"to"`
	DefinitionVersion *int         `json:"definitionVersion"`
	Rows              []DropOffRow `json:"rows"`
}

// SegmentCounts is the head count per segment on one computed day.
// DayBasisCounts counts the same users by how their day was cut.
type SegmentCounts struct {
	Day                string         `json:"day"`
	SegmentRuleVersion *int           `json:"segmentRuleVersion"`
	Counts             map[string]int `json:"counts"`
	DayBasisCounts     map[string]int `json:"dayBasisCounts"`
	ComputedAt         *time.Time     `json:"computedAt"`
}

// JobRun is the most recent rollup_run row of one job.
type JobRun struct {
	JobName    string     `json:"jobName"`
	RunDayUTC  string     `json:"runDayUtc"`
	Status     string     `json:"status"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt"`
}

// Freshness lists the latest run of every rollup job, ordered by job name.
type Freshness struct {
	Jobs []JobRun `json:"jobs"`
}

// Store is the read-only data source behind the handlers. from and to are
// inclusive YYYY-MM-DD cohort days; day is YYYY-MM-DD or "" for the latest
// computed day.
type Store interface {
	FunnelSteps(ctx context.Context, tutorialID, from, to string) (definitionVersion *int, steps []StepRow, err error)
	DropOffs(ctx context.Context, tutorialID, from, to string) (definitionVersion *int, rows []DropOffRow, err error)
	SegmentCounts(ctx context.Context, day string) (SegmentCounts, error)
	LatestRuns(ctx context.Context) ([]JobRun, error)
}

// Handler serves the /api/admin/analytics routes.
type Handler struct {
	Store Store // nil means no database: answer 503
	Log   *slog.Logger
}

// Register mounts the routes on r, which is the /api sub-router. They are
// attached directly rather than via r.Route("/admin"), which the analytics
// package owns.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if d.DB != nil { // keep the interface nil, not a typed nil pointer
		h.Store = PgStore{DB: d.DB}
	}
	h.Routes(r)
}

// Routes mounts the handlers on r behind admin-only access.
func (h *Handler) Routes(r chi.Router) {
	admin := r.With(requireAdmin)
	admin.Get("/admin/analytics/funnels/{tutorialId}", h.funnel)
	admin.Get("/admin/analytics/dropoff", h.dropoff)
	admin.Get("/admin/analytics/segments", h.segments)
	admin.Get("/admin/analytics/freshness", h.freshness)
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

// parseRange validates from and to (both required ISO dates, from not after
// to, at most maxRangeDay days inclusive). It runs before any query.
func parseRange(from, to string) (code string, ok bool) {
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

func (h *Handler) ready(w http.ResponseWriter) bool {
	if h.Store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database not configured"})
		return false
	}
	return true
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	log := h.Log
	if log == nil {
		log = slog.Default()
	}
	log.ErrorContext(r.Context(), what, "err", err)
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
}

// tutorialRange validates the tutorial id and range shared by funnel and
// drop-off; it writes the 400 itself.
func tutorialRange(w http.ResponseWriter, tutorialID, from, to string) bool {
	if tutorialID == "" || len(tutorialID) > maxIDLen {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": CodeInvalidParam})
		return false
	}
	if code, ok := parseRange(from, to); !ok {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": code})
		return false
	}
	return true
}

func (h *Handler) funnel(w http.ResponseWriter, r *http.Request) {
	id, q := chi.URLParam(r, "tutorialId"), r.URL.Query()
	from, to := q.Get("from"), q.Get("to")
	if !tutorialRange(w, id, from, to) || !h.ready(w) {
		return
	}
	ver, steps, err := h.Store.FunnelSteps(r.Context(), id, from, to)
	if err != nil {
		h.fail(w, r, "read funnel steps", err)
		return
	}
	if steps == nil {
		steps = []StepRow{}
	}
	writeJSON(w, http.StatusOK, Funnel{TutorialID: id, From: from, To: to, DefinitionVersion: ver, Steps: steps})
}

func (h *Handler) dropoff(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, from, to := q.Get("tutorialId"), q.Get("from"), q.Get("to")
	if !tutorialRange(w, id, from, to) || !h.ready(w) {
		return
	}
	ver, rows, err := h.Store.DropOffs(r.Context(), id, from, to)
	if err != nil {
		h.fail(w, r, "read funnel drop-off", err)
		return
	}
	if rows == nil {
		rows = []DropOffRow{}
	}
	writeJSON(w, http.StatusOK, DropOff{TutorialID: id, From: from, To: to, DefinitionVersion: ver, Rows: rows})
}

func (h *Handler) segments(w http.ResponseWriter, r *http.Request) {
	day := r.URL.Query().Get("day")
	if day != "" {
		if _, err := time.Parse(dayLayout, day); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": CodeInvalidDate})
			return
		}
	}
	if !h.ready(w) {
		return
	}
	res, err := h.Store.SegmentCounts(r.Context(), day)
	if err != nil {
		h.fail(w, r, "read segment counts", err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) freshness(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	jobs, err := h.Store.LatestRuns(r.Context())
	if err != nil {
		h.fail(w, r, "read rollup runs", err)
		return
	}
	if jobs == nil {
		jobs = []JobRun{}
	}
	writeJSON(w, http.StatusOK, Freshness{Jobs: jobs})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ratio returns num/den, nil when den is 0.
func ratio(num, den int) *float64 {
	if den == 0 {
		return nil
	}
	v := float64(num) / float64(den)
	return &v
}
