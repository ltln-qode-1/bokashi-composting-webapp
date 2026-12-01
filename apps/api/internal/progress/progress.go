// Package progress owns the motivation features: per-item learning progress,
// the daily check-in streak and badges (GET/PUT /api/me/progress,
// POST /api/me/checkin).
//
// It codes against the user_progress, user_checkins and user_badges tables and
// users.status; the migration that creates them is owned by the user
// management work, not by this package.
package progress

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/learner"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// Badge ids, each awarded at most once per user.
const (
	BadgeBinReady     = "bin_ready"
	BadgeWeekStreak   = "week_streak"
	BadgeFAQExplorer  = "faq_explorer"
	BadgeFirstCheckin = "first_checkin"
)

const weekStreakDays = 7

const maxBodyBytes = 1 << 10

// totals is the number of sub-steps of each trackable item, matching
// apps/web/content (setup steps 1-3, FAQs 1-5 in featureTarget order).
var totals = map[string]int32{
	"setup_1": 3, "setup_2": 4, "setup_3": 3,
	"faq_1": 4, "faq_2": 3, "faq_3": 3, "faq_4": 2, "faq_5": 3,
}

var (
	setupItems = []string{"setup_1", "setup_2", "setup_3"}
	faqItems   = []string{"faq_1", "faq_2", "faq_3", "faq_4", "faq_5"}
)

// nu wraps a user id for the nullable user_id columns.
func nu(id uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: id, Valid: true} }

// location is the check-in day boundary. Vietnam has no DST, so the fixed
// offset is an exact fallback when tzdata is missing.
var location = func() *time.Location {
	if l, err := time.LoadLocation("Asia/Ho_Chi_Minh"); err == nil {
		return l
	}
	return time.FixedZone("ICT", 7*3600)
}()

// Querier is the slice of *store.Queries the handlers use.
type Querier interface {
	IsUserDisabled(ctx context.Context, id uuid.UUID) (bool, error)
	ListProgress(ctx context.Context, userID uuid.NullUUID) ([]store.ListProgressRow, error)
	UpsertProgress(ctx context.Context, arg store.UpsertProgressParams) (store.UpsertProgressRow, error)
	InsertCheckin(ctx context.Context, arg store.InsertCheckinParams) (int64, error)
	ListCheckinDays(ctx context.Context, userID uuid.NullUUID) ([]pgtype.Date, error)
	InsertBadge(ctx context.Context, arg store.InsertBadgeParams) (int64, error)
	ListBadges(ctx context.Context, userID uuid.NullUUID) ([]store.ListBadgesRow, error)
}

// Handler serves the /api/me progress routes.
type Handler struct {
	Store Querier // nil means no database: answer 503
	Log   *slog.Logger
	Now   func() time.Time
	// Learner adds the completion and totals read model to the overview;
	// nil leaves those fields out.
	Learner *learner.Reader
}

// ItemProgress is one entry of the progress response.
type ItemProgress struct {
	Item         string `json:"item"`
	SubstepsDone int32  `json:"substepsDone"`
	Completed    bool   `json:"completed"`
}

// Streak is the check-in streak summary.
type Streak struct {
	Current        int  `json:"current"`
	Best           int  `json:"best"`
	CheckedInToday bool `json:"checkedInToday"`
}

// EarnedBadge is one entry of the badges list.
type EarnedBadge struct {
	Badge    string `json:"badge"`
	EarnedAt string `json:"earnedAt"`
}

// Overview is the GET /api/me/progress response.
type Overview struct {
	Items  []ItemProgress `json:"items"`
	Streak Streak         `json:"streak"`
	Badges []EarnedBadge  `json:"badges"`
	// Summary is embedded so its fields sit at the top level of the response.
	*learner.Summary
}

// Register mounts the progress routes on r, which is the /api sub-router.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger, Now: time.Now}
	if d.Queries != nil {
		h.Store = d.Queries
	}
	if d.DB != nil {
		h.Learner = &learner.Reader{DB: d.DB}
	}
	if h.Log == nil {
		h.Log = slog.Default()
	}
	r.With(auth.RequireUser).Get("/me/progress", h.get)
	r.With(auth.RequireUser).Put("/me/progress/{item}", h.put)
	r.With(auth.RequireUser).Post("/me/checkin", h.checkin)
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Store == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	ov, err := h.overview(r.Context(), u.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

type putBody struct {
	SubstepsDone *int32 `json:"substepsDone"`
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Store == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	item := chi.URLParam(r, "item")
	total, ok := totals[item]
	if !ok {
		writeError(w, http.StatusNotFound, "unknown item")
		return
	}
	var body putBody
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || body.SubstepsDone == nil {
		writeError(w, http.StatusBadRequest, "substepsDone is required")
		return
	}
	n := *body.SubstepsDone
	if n < 0 || n > total {
		writeError(w, http.StatusBadRequest, "substepsDone out of range")
		return
	}
	if !h.writable(w, r, u.ID) {
		return
	}

	row, err := h.Store.UpsertProgress(r.Context(), store.UpsertProgressParams{
		UserID: nu(u.ID), Item: item, SubstepsDone: n, Completed: n >= total,
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if err := h.awardProgressBadges(r.Context(), u.ID); err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ItemProgress{
		Item: row.Item, SubstepsDone: row.SubstepsDone, Completed: row.CompletedAt.Valid,
	})
}

func (h *Handler) checkin(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Store == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	if !h.writable(w, r, u.ID) {
		return
	}
	ctx := r.Context()
	today := dayOf(h.now())
	if _, err := h.Store.InsertCheckin(ctx, store.InsertCheckinParams{
		UserID: nu(u.ID), Day: pgtype.Date{Time: today, Valid: true},
	}); err != nil {
		h.fail(w, r, err)
		return
	}
	days, err := h.Store.ListCheckinDays(ctx, nu(u.ID))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	// first_checkin and week_streak are idempotent inserts, so a repeated
	// check-in simply re-evaluates them and changes nothing.
	if err := h.award(ctx, u.ID, BadgeFirstCheckin); err != nil {
		h.fail(w, r, err)
		return
	}
	if ComputeStreak(days, today).Current >= weekStreakDays {
		if err := h.award(ctx, u.ID, BadgeWeekStreak); err != nil {
			h.fail(w, r, err)
			return
		}
	}
	ov, err := h.overview(ctx, u.ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ov)
}

// writable answers 403 and returns false when the user is disabled.
func (h *Handler) writable(w http.ResponseWriter, r *http.Request, id uuid.UUID) bool {
	disabled, err := h.Store.IsUserDisabled(r.Context(), id)
	if err != nil {
		h.fail(w, r, err)
		return false
	}
	if disabled {
		writeError(w, http.StatusForbidden, "account disabled")
		return false
	}
	return true
}

func (h *Handler) awardProgressBadges(ctx context.Context, id uuid.UUID) error {
	rows, err := h.Store.ListProgress(ctx, nu(id))
	if err != nil {
		return err
	}
	done := map[string]bool{}
	for _, row := range rows {
		done[row.Item] = row.CompletedAt.Valid
	}
	for _, g := range []struct {
		badge string
		items []string
	}{{BadgeBinReady, setupItems}, {BadgeFAQExplorer, faqItems}} {
		if allDone(done, g.items) {
			if err := h.award(ctx, id, g.badge); err != nil {
				return err
			}
		}
	}
	return nil
}

func allDone(done map[string]bool, items []string) bool {
	for _, it := range items {
		if !done[it] {
			return false
		}
	}
	return true
}

func (h *Handler) award(ctx context.Context, id uuid.UUID, badge string) error {
	_, err := h.Store.InsertBadge(ctx, store.InsertBadgeParams{UserID: nu(id), Badge: badge})
	return err
}

func (h *Handler) overview(ctx context.Context, id uuid.UUID) (Overview, error) {
	rows, err := h.Store.ListProgress(ctx, nu(id))
	if err != nil {
		return Overview{}, err
	}
	days, err := h.Store.ListCheckinDays(ctx, nu(id))
	if err != nil {
		return Overview{}, err
	}
	badges, err := h.Store.ListBadges(ctx, nu(id))
	if err != nil {
		return Overview{}, err
	}
	ov := Overview{
		Items:  make([]ItemProgress, 0, len(rows)),
		Streak: ComputeStreak(days, dayOf(h.now())),
		Badges: make([]EarnedBadge, 0, len(badges)),
	}
	if h.Learner != nil {
		sum, err := h.Learner.Summary(ctx, id.String())
		if err != nil {
			return Overview{}, err
		}
		ov.Summary = &sum
	}
	for _, row := range rows {
		ov.Items = append(ov.Items, ItemProgress{
			Item: row.Item, SubstepsDone: row.SubstepsDone, Completed: row.CompletedAt.Valid,
		})
	}
	for _, b := range badges {
		ov.Badges = append(ov.Badges, EarnedBadge{
			Badge: b.Badge, EarnedAt: b.EarnedAt.Time.UTC().Format(time.RFC3339),
		})
	}
	return ov, nil
}

// dayOf returns midnight (UTC, as a calendar date) of t's day in Vietnam time.
func dayOf(t time.Time) time.Time {
	n := t.In(location)
	return time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.UTC)
}

// ComputeStreak derives the streak from check-in dates (any order) and today's
// date. The current streak is the run of consecutive days ending today, or
// ending yesterday while today is not checked in yet; a missed day resets it
// to 0. Best is the longest run ever.
func ComputeStreak(days []pgtype.Date, today time.Time) Streak {
	set := make(map[time.Time]bool, len(days))
	for _, d := range days {
		if d.Valid {
			set[time.Date(d.Time.Year(), d.Time.Month(), d.Time.Day(), 0, 0, 0, 0, time.UTC)] = true
		}
	}
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	s := Streak{CheckedInToday: set[today]}

	start := today
	if !s.CheckedInToday {
		start = today.AddDate(0, 0, -1)
	}
	for d := start; set[d]; d = d.AddDate(0, 0, -1) {
		s.Current++
	}

	for d := range set {
		if set[d.AddDate(0, 0, -1)] {
			continue
		}
		run := 0
		for e := d; set[e]; e = e.AddDate(0, 0, 1) {
			run++
		}
		if run > s.Best {
			s.Best = run
		}
	}
	return s
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	h.Log.Error("progress", "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
