// Package learner serves the read-only learner views over the gamification
// projections: completions and totals for GET /api/me/progress, and
// GET /api/me/awards, /api/me/streak and /api/me/challenges. Every query is
// scoped to the signed-in user's id, only SELECTs, and joins no subscription
// or entitlement table: totals and awards are never gated (REQ-19).
package learner

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

const (
	// StaleAfter is how old evaluated_through may be before a streak is stale.
	StaleAfter = 2 * time.Hour

	defaultLimit = 20
	maxLimit     = 100
	maxChallenge = 200
	// maxCoverScan bounds the outage-cover day scan for one streak.
	maxCoverScan = 367
)

// DB is the read-only slice of pgx the reads need.
type DB interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Totals mirrors gam_user_totals.
type Totals struct {
	BadgesEarned        int `json:"badgesEarned"`
	ChallengesCompleted int `json:"challengesCompleted"`
	CurrentStreakMax    int `json:"currentStreakMax"`
}

// Summary is the learner-read-model part of the /api/me/progress response.
type Summary struct {
	CompletedTutorialIds []string `json:"completedTutorialIds"`
	CompletedStepIds     []string `json:"completedStepIds"`
	Totals               Totals   `json:"totals"`
}

// Award is one entry of GET /api/me/awards.
type Award struct {
	ID             string          `json:"id"`
	RuleID         string          `json:"ruleId"`
	RuleKey        string          `json:"ruleKey"`
	RuleKind       string          `json:"ruleKind"`
	AwardKey       string          `json:"awardKey"`
	RewardSnapshot json.RawMessage `json:"rewardSnapshot"`
	AwardedAt      time.Time       `json:"awardedAt"`
	RuleDeleted    bool            `json:"ruleDeleted"`
}

// AwardsPage is the GET /api/me/awards response.
type AwardsPage struct {
	Items      []Award `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// StreakRule is the streak state of one streak rule.
type StreakRule struct {
	RuleID            string     `json:"ruleId"`
	RuleKey           string     `json:"ruleKey"`
	Current           int        `json:"current"`
	Longest           int        `json:"longest"`
	LastDay           *string    `json:"lastDay"`
	AccountTz         string     `json:"accountTz"`
	DayBasis          string     `json:"dayBasis"`
	GraceUntil        *time.Time `json:"graceUntil"`
	EvaluatedThrough  time.Time  `json:"evaluatedThrough"`
	Stale             bool       `json:"stale"`
	OutageCoveredDays int        `json:"outageCoveredDays"`
	RuleDeleted       bool       `json:"ruleDeleted"`
}

// StreakView is the GET /api/me/streak response. The top-level figures
// summarise the per-rule list: the best current and longest streak, stale when
// any rule is, and the largest outage cover.
type StreakView struct {
	Current           int          `json:"current"`
	Longest           int          `json:"longest"`
	Stale             bool         `json:"stale"`
	OutageCoveredDays int          `json:"outageCoveredDays"`
	Rules             []StreakRule `json:"rules"`
}

// Challenge is one entry of GET /api/me/challenges.
type Challenge struct {
	RuleID      string     `json:"ruleId"`
	RuleKey     string     `json:"ruleKey"`
	WindowStart time.Time  `json:"windowStart"`
	WindowEnd   time.Time  `json:"windowEnd"`
	Progress    float64    `json:"progress"`
	Target      float64    `json:"target"`
	CompletedAt *time.Time `json:"completedAt"`
	RuleDeleted bool       `json:"ruleDeleted"`
}

// Reader runs the read queries.
type Reader struct {
	DB  DB
	Now func() time.Time
}

func (r Reader) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// Summary reads completions from learner_completions and totals from
// gam_user_totals. A learner with no totals row gets zeros.
func (r Reader) Summary(ctx context.Context, userID string) (Summary, error) {
	s := Summary{CompletedTutorialIds: []string{}, CompletedStepIds: []string{}}
	rows, err := r.DB.Query(ctx, `SELECT kind, tutorial_id, step_id
		FROM learner_completions WHERE user_id = $1
		ORDER BY completed_at, tutorial_id, step_id`, userID)
	if err != nil {
		return s, err
	}
	defer rows.Close()
	seenT, seenS := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var kind, tutorial, step string
		if err := rows.Scan(&kind, &tutorial, &step); err != nil {
			return s, err
		}
		if kind == "tutorial_completed" && !seenT[tutorial] {
			seenT[tutorial] = true
			s.CompletedTutorialIds = append(s.CompletedTutorialIds, tutorial)
		}
		if kind == "step_completed" && step != "" && !seenS[step] {
			seenS[step] = true
			s.CompletedStepIds = append(s.CompletedStepIds, step)
		}
	}
	if err := rows.Err(); err != nil {
		return s, err
	}
	err = r.DB.QueryRow(ctx, `SELECT badges_earned, challenges_completed, current_streak_max
		FROM gam_user_totals WHERE user_id = $1`, userID).
		Scan(&s.Totals.BadgesEarned, &s.Totals.ChallengesCompleted, &s.Totals.CurrentStreakMax)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return s, err
	}
	return s, nil
}

// Awards returns one page of awards, newest first, keyed by (awarded_at, id).
func (r Reader) Awards(ctx context.Context, userID string, limit int, after *awardCursor) (AwardsPage, error) {
	page := AwardsPage{Items: []Award{}}
	args := []any{userID, limit + 1}
	where := ""
	if after != nil {
		where = " AND (a.awarded_at, a.id) < ($3, $4)"
		args = append(args, after.At, after.ID)
	}
	rows, err := r.DB.Query(ctx, `SELECT a.id, a.rule_id, ru.key, ru.kind, a.award_key,
			a.reward_snapshot, a.awarded_at, ru.deleted_at IS NOT NULL
		FROM gam_awards a JOIN gam_rules ru ON ru.id = a.rule_id
		WHERE a.user_id = $1`+where+`
		ORDER BY a.awarded_at DESC, a.id DESC LIMIT $2`, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	var ids []uuid.UUID
	for rows.Next() {
		var a Award
		var id, ruleID uuid.UUID
		if err := rows.Scan(&id, &ruleID, &a.RuleKey, &a.RuleKind, &a.AwardKey,
			&a.RewardSnapshot, &a.AwardedAt, &a.RuleDeleted); err != nil {
			return page, err
		}
		a.ID, a.RuleID = id.String(), ruleID.String()
		page.Items = append(page.Items, a)
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return page, err
	}
	if len(page.Items) > limit {
		last := page.Items[limit-1]
		c := encodeCursor(last.AwardedAt, ids[limit-1])
		page.NextCursor = &c
		page.Items = page.Items[:limit]
	}
	return page, nil
}

// Streak reads the stored streak state. It never writes or resets: a stale
// row is reported as stale with its stored values.
func (r Reader) Streak(ctx context.Context, userID string) (StreakView, error) {
	v := StreakView{Rules: []StreakRule{}}
	now := r.now()
	rows, err := r.DB.Query(ctx, `SELECT s.rule_id, ru.key, s.current_streak, s.longest_streak,
			to_char(s.last_day, 'YYYY-MM-DD'), s.account_tz, s.day_basis, s.grace_until,
			s.evaluated_through, ru.deleted_at IS NOT NULL,
			(SELECT count(*) FROM generate_series(s.last_day::timestamp + interval '1 day',
					LEAST((s.evaluated_through AT TIME ZONE s.account_tz)::date, s.last_day + $2::int)::timestamp,
					interval '1 day') AS d
				WHERE EXISTS (SELECT 1 FROM gam_platform_outages o
					WHERE o.starts_at < (d + interval '1 day') AT TIME ZONE s.account_tz
					AND o.ends_at > d AT TIME ZONE s.account_tz))
		FROM gam_streak_state s JOIN gam_rules ru ON ru.id = s.rule_id
		WHERE s.user_id = $1 ORDER BY ru.key`, userID, maxCoverScan)
	if err != nil {
		return v, err
	}
	defer rows.Close()
	for rows.Next() {
		var sr StreakRule
		var ruleID uuid.UUID
		if err := rows.Scan(&ruleID, &sr.RuleKey, &sr.Current, &sr.Longest, &sr.LastDay,
			&sr.AccountTz, &sr.DayBasis, &sr.GraceUntil, &sr.EvaluatedThrough,
			&sr.RuleDeleted, &sr.OutageCoveredDays); err != nil {
			return v, err
		}
		sr.RuleID = ruleID.String()
		sr.Stale = now.Sub(sr.EvaluatedThrough) > StaleAfter
		v.Rules = append(v.Rules, sr)
		v.Current = max(v.Current, sr.Current)
		v.Longest = max(v.Longest, sr.Longest)
		v.Stale = v.Stale || sr.Stale
		v.OutageCoveredDays = max(v.OutageCoveredDays, sr.OutageCoveredDays)
	}
	return v, rows.Err()
}

// Challenges reads the learner's challenge windows, newest first.
func (r Reader) Challenges(ctx context.Context, userID string) ([]Challenge, error) {
	out := []Challenge{}
	rows, err := r.DB.Query(ctx, `SELECT c.rule_id, ru.key, c.window_start, c.window_end,
			c.progress::float8, c.target::float8, c.completed_at, ru.deleted_at IS NOT NULL
		FROM gam_challenge_progress c JOIN gam_rules ru ON ru.id = c.rule_id
		WHERE c.user_id = $1 ORDER BY c.window_start DESC, ru.key LIMIT $2`, userID, maxChallenge)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var c Challenge
		var ruleID uuid.UUID
		if err := rows.Scan(&ruleID, &c.RuleKey, &c.WindowStart, &c.WindowEnd,
			&c.Progress, &c.Target, &c.CompletedAt, &c.RuleDeleted); err != nil {
			return out, err
		}
		c.RuleID = ruleID.String()
		out = append(out, c)
	}
	return out, rows.Err()
}

type awardCursor struct {
	At time.Time
	ID uuid.UUID
}

func encodeCursor(at time.Time, id uuid.UUID) string {
	raw := at.UTC().Format(time.RFC3339Nano) + "|" + id.String()
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeCursor(s string) (*awardCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, err
	}
	ts, idStr, ok := strings.Cut(string(b), "|")
	if !ok {
		return nil, errors.New("malformed cursor")
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return nil, err
	}
	id, err := uuid.Parse(idStr)
	if err != nil {
		return nil, err
	}
	return &awardCursor{At: at, ID: id}, nil
}

// Handler serves the learner read routes.
type Handler struct {
	Reader *Reader // nil means no database: answer 503
	Log    *slog.Logger
}

// Register mounts the awards, streak and challenges routes on r, the /api
// sub-router. /me/progress is served by the progress package, which embeds
// Reader.Summary.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if d.DB != nil {
		h.Reader = &Reader{DB: d.DB}
	}
	if h.Log == nil {
		h.Log = slog.Default()
	}
	r.With(auth.RequireUser).Get("/me/awards", h.awards)
	r.With(auth.RequireUser).Get("/me/streak", h.streak)
	r.With(auth.RequireUser).Get("/me/challenges", h.challenges)
}

func (h *Handler) awards(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Reader == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	limit := defaultLimit
	if s := r.URL.Query().Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > maxLimit {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("limit must be 1-%d", maxLimit))
			return
		}
		limit = n
	}
	var after *awardCursor
	if s := r.URL.Query().Get("cursor"); s != "" {
		c, err := decodeCursor(s)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid cursor")
			return
		}
		after = c
	}
	page, err := h.Reader.Awards(r.Context(), u.ID.String(), limit, after)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *Handler) streak(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Reader == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	v, err := h.Reader.Streak(r.Context(), u.ID.String())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *Handler) challenges(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Reader == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	items, err := h.Reader.Challenges(r.Context(), u.ID.String())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	h.Log.Error("learner read", "path", r.URL.Path, "err", err)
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
