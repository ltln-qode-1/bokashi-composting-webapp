package reminders

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

// Error codes returned by PUT /api/me/notification-preferences.
const (
	CodeInvalidCategory         = "invalid_category"
	CodeInvalidChannel          = "invalid_channel"
	CodeDuplicatePreferenceRow  = "duplicate_preference_row"
	CodeInvalidTimezone         = "invalid_timezone"
	CodeQuietHoursEmptyWindow   = "quiet_hours_empty_window"
	CodeInvalidQuietMode        = "invalid_quiet_mode"
	CodeCategoryNotSettableHere = "category_not_settable_here"
)

// Cancel reasons set on pending rows when preferences change.
const (
	CancelCategorySilenced = "category_silenced"
	CancelUserOptedOut     = "user_opted_out"
)

// Quiet modes.
const (
	QuietOff    = "off"
	QuietCustom = "custom"
)

const (
	categoryPromotional = "promotional"
	prefsMaxBodyBytes   = 16 << 10
	auditActionPrefs    = "notification_preferences.update"
	auditResourcePrefs  = "notification_preferences"
)

// SettableCategories and Channels are the values a learner may set.
var (
	SettableCategories = []string{"incomplete_step", "inactivity"}
	Channels           = []string{"push", "email", "in_app"}
)

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// PrefRow is one category and channel switch.
type PrefRow struct {
	Category string `json:"category"`
	Channel  string `json:"channel"`
	Enabled  bool   `json:"enabled"`
}

// Prefs is the GET response and the PUT request and response body.
type Prefs struct {
	NotificationsEnabled bool      `json:"notificationsEnabled"`
	Timezone             string    `json:"timezone"`
	QuietMode            string    `json:"quietMode"`
	QuietStart           *string   `json:"quietStart"`
	QuietEnd             *string   `json:"quietEnd"`
	Preferences          []PrefRow `json:"preferences"`
}

// DefaultPrefs is what a learner with no stored rows sees.
func DefaultPrefs() Prefs {
	return Prefs{NotificationsEnabled: true, Timezone: "UTC", QuietMode: QuietOff, Preferences: []PrefRow{}}
}

// PrefsUpdate is the PUT body; absent fields keep their stored value.
type PrefsUpdate struct {
	NotificationsEnabled *bool     `json:"notificationsEnabled"`
	Timezone             *string   `json:"timezone"`
	QuietMode            *string   `json:"quietMode"`
	QuietStart           *string   `json:"quietStart"`
	QuietEnd             *string   `json:"quietEnd"`
	Preferences          []PrefRow `json:"preferences"`
}

// Validate returns the first problem as a 400 coded error.
func (u PrefsUpdate) Validate() error {
	bad := func(code string) error { return &CodedError{http.StatusBadRequest, code} }
	seen := map[[2]string]bool{}
	for _, p := range u.Preferences {
		if p.Category == categoryPromotional {
			return bad(CodeCategoryNotSettableHere)
		}
		if !contains(SettableCategories, p.Category) {
			return bad(CodeInvalidCategory)
		}
		if !contains(Channels, p.Channel) {
			return bad(CodeInvalidChannel)
		}
		k := [2]string{p.Category, p.Channel}
		if seen[k] {
			return bad(CodeDuplicatePreferenceRow)
		}
		seen[k] = true
	}
	if u.Timezone != nil {
		if len(*u.Timezone) < 1 || len(*u.Timezone) > 100 {
			return bad(CodeInvalidTimezone)
		}
		if _, err := time.LoadLocation(*u.Timezone); err != nil {
			return bad(CodeInvalidTimezone)
		}
	}
	if u.QuietMode != nil {
		switch *u.QuietMode {
		case QuietOff:
		case QuietCustom:
			if u.QuietStart == nil || u.QuietEnd == nil {
				return bad(CodeInvalidQuietMode)
			}
			w, err := ParseWindow(*u.QuietStart, *u.QuietEnd)
			if err != nil {
				return bad(CodeInvalidQuietMode)
			}
			if w.StartMinute == w.EndMinute {
				return bad(CodeQuietHoursEmptyWindow)
			}
		default:
			return bad(CodeInvalidQuietMode)
		}
	}
	return nil
}

// Merge applies the update on top of cur and returns the new state.
func Merge(cur Prefs, u PrefsUpdate) Prefs {
	out := cur
	out.Preferences = append([]PrefRow{}, cur.Preferences...)
	if u.NotificationsEnabled != nil {
		out.NotificationsEnabled = *u.NotificationsEnabled
	}
	if u.Timezone != nil {
		out.Timezone = *u.Timezone
	}
	if u.QuietMode != nil {
		out.QuietMode = *u.QuietMode
		if out.QuietMode == QuietOff {
			out.QuietStart, out.QuietEnd = nil, nil
		} else {
			out.QuietStart, out.QuietEnd = u.QuietStart, u.QuietEnd
		}
	}
	for _, p := range u.Preferences {
		replaced := false
		for i := range out.Preferences {
			if out.Preferences[i].Category == p.Category && out.Preferences[i].Channel == p.Channel {
				out.Preferences[i].Enabled = p.Enabled
				replaced = true
			}
		}
		if !replaced {
			out.Preferences = append(out.Preferences, p)
		}
	}
	return out
}

// SilencedCategories lists the categories of the update whose stored rows are
// all disabled after the merge. A category with no rows is on by default.
func SilencedCategories(merged Prefs, u PrefsUpdate) []string {
	var out []string
	for _, c := range SettableCategories {
		touched, rows, on := false, 0, 0
		for _, p := range u.Preferences {
			if p.Category == c {
				touched = true
			}
		}
		if !touched {
			continue
		}
		for _, p := range merged.Preferences {
			if p.Category == c {
				rows++
				if p.Enabled {
					on++
				}
			}
		}
		if rows > 0 && on == 0 {
			out = append(out, c)
		}
	}
	return out
}

// PrefsStore is the persistence the handlers use.
type PrefsStore interface {
	Get(ctx context.Context, userID string) (Prefs, error)
	// Save validates nothing: it merges u into the stored state, cancels the
	// pending rows the change silences and writes one audit row, all in one
	// transaction, and returns the new state.
	Save(ctx context.Context, userID string, u PrefsUpdate) (Prefs, error)
}

// PrefsHandler serves /api/me/notification-preferences.
type PrefsHandler struct {
	Store PrefsStore // nil means no database: answer 503
	Log   *slog.Logger
	// AfterSave, when set, runs after a successful save, outside the request
	// path and best effort: Postgres is authoritative, so a failure there never
	// changes the response.
	AfterSave func(ctx context.Context, userID string)
}

// RegisterPrefs mounts the preference routes on r, the /api sub-router.
func RegisterPrefs(r chi.Router, d *app.Deps, afterSave func(ctx context.Context, userID string)) {
	h := &PrefsHandler{Log: d.Logger, AfterSave: afterSave}
	if d.DB != nil {
		h.Store = PgPrefsStore{DB: d.DB}
	}
	if h.Log == nil {
		h.Log = slog.Default()
	}
	r.With(auth.RequireUser).Get("/me/notification-preferences", h.get)
	r.With(auth.RequireUser).Put("/me/notification-preferences", h.put)
}

func (h *PrefsHandler) get(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Store == nil {
		prefsError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	p, err := h.Store.Get(r.Context(), u.ID.String())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	prefsJSON(w, http.StatusOK, p)
}

func (h *PrefsHandler) put(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Store == nil {
		prefsError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	var body PrefsUpdate
	dec := json.NewDecoder(io.LimitReader(r.Body, prefsMaxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		prefsError(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	if err := body.Validate(); err != nil {
		var ce *CodedError
		if errors.As(err, &ce) {
			prefsError(w, ce.Status, ce.Code)
			return
		}
		h.fail(w, r, err)
		return
	}
	p, err := h.Store.Save(r.Context(), u.ID.String(), body)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if h.AfterSave != nil {
		go h.AfterSave(context.WithoutCancel(r.Context()), u.ID.String())
	}
	prefsJSON(w, http.StatusOK, p)
}

func (h *PrefsHandler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	h.Log.Error("notification preferences", "path", r.URL.Path, "err", err)
	prefsError(w, http.StatusInternalServerError, "internal error")
}

func prefsJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func prefsError(w http.ResponseWriter, status int, code string) {
	prefsJSON(w, status, map[string]string{"error": code})
}

// PgPrefsStore is the Postgres PrefsStore.
type PgPrefsStore struct {
	DB *pgxpool.Pool
}

type prefsQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadPrefs(ctx context.Context, q prefsQuerier, userID string) (Prefs, error) {
	p := DefaultPrefs()
	err := q.QueryRow(ctx, `SELECT notifications_enabled, timezone, quiet_mode, quiet_start, quiet_end
FROM notification_setting WHERE user_id = $1`, userID).
		Scan(&p.NotificationsEnabled, &p.Timezone, &p.QuietMode, &p.QuietStart, &p.QuietEnd)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return Prefs{}, err
	}
	rows, err := q.Query(ctx, `SELECT category, channel, enabled FROM notification_preference
WHERE user_id = $1 ORDER BY category, channel`, userID)
	if err != nil {
		return Prefs{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var row PrefRow
		if err := rows.Scan(&row.Category, &row.Channel, &row.Enabled); err != nil {
			return Prefs{}, err
		}
		p.Preferences = append(p.Preferences, row)
	}
	return p, rows.Err()
}

// LoadPrefs reads a learner's preferences through q, for callers that already
// hold a transaction. A learner with no rows gets the defaults.
func LoadPrefs(ctx context.Context, q interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}, userID string) (Prefs, error) {
	return loadPrefs(ctx, q, userID)
}

// Get returns the stored preferences, or the defaults for a new learner.
func (s PgPrefsStore) Get(ctx context.Context, userID string) (Prefs, error) {
	return loadPrefs(ctx, s.DB, userID)
}

// Save merges, persists, cancels silenced reminders and audits in one transaction.
func (s PgPrefsStore) Save(ctx context.Context, userID string, u PrefsUpdate) (Prefs, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return Prefs{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('notification_prefs:' || $1, 0))`, userID); err != nil {
		return Prefs{}, err
	}
	cur, err := loadPrefs(ctx, tx, userID)
	if err != nil {
		return Prefs{}, err
	}
	merged := Merge(cur, u)

	if _, err := tx.Exec(ctx, `INSERT INTO notification_setting
  (user_id, notifications_enabled, timezone, quiet_mode, quiet_start, quiet_end)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (user_id) DO UPDATE SET notifications_enabled = EXCLUDED.notifications_enabled,
  timezone = EXCLUDED.timezone, quiet_mode = EXCLUDED.quiet_mode,
  quiet_start = EXCLUDED.quiet_start, quiet_end = EXCLUDED.quiet_end, updated_at = now()`,
		userID, merged.NotificationsEnabled, merged.Timezone, merged.QuietMode, merged.QuietStart, merged.QuietEnd); err != nil {
		return Prefs{}, err
	}
	for _, p := range u.Preferences {
		if _, err := tx.Exec(ctx, `INSERT INTO notification_preference (user_id, category, channel, enabled)
VALUES ($1, $2, $3, $4)
ON CONFLICT (user_id, category, channel) DO UPDATE SET enabled = EXCLUDED.enabled, updated_at = now()`,
			userID, p.Category, p.Channel, p.Enabled); err != nil {
			return Prefs{}, err
		}
	}

	cancelled := map[string]int64{}
	if !merged.NotificationsEnabled {
		tag, err := tx.Exec(ctx, `UPDATE pending_reminder SET status = 'cancelled', cancel_reason = $2, updated_at = now()
WHERE user_id = $1 AND status IN ('pending','deferred')`, userID, CancelUserOptedOut)
		if err != nil {
			return Prefs{}, err
		}
		cancelled[CancelUserOptedOut] = tag.RowsAffected()
	}
	for _, c := range SilencedCategories(merged, u) {
		tag, err := tx.Exec(ctx, `UPDATE pending_reminder SET status = 'cancelled', cancel_reason = $3, updated_at = now()
WHERE user_id = $1 AND category = $2 AND status IN ('pending','deferred')`, userID, c, CancelCategorySilenced)
		if err != nil {
			return Prefs{}, err
		}
		cancelled[CancelCategorySilenced] += tag.RowsAffected()
	}

	if err := audit.WriteAudit(ctx, tx, audit.Entry{
		ActorID:      userID,
		Action:       auditActionPrefs,
		ResourceType: auditResourcePrefs,
		ResourceID:   userID,
		Outcome:      audit.OutcomeSuccess,
		Detail: map[string]any{
			"notificationsEnabled": merged.NotificationsEnabled,
			"quietMode":            merged.QuietMode,
			"rowsSet":              len(u.Preferences),
			"cancelled":            cancelled,
		},
	}); err != nil {
		return Prefs{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Prefs{}, err
	}
	return merged, nil
}
