package reminders

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

// Audit actions and outcomes written to reminder_rule_audit.
const (
	ActionCreate  = "create"
	ActionPublish = "publish"
	ActionDisable = "disable"

	OutcomeSuccess = "success"
	OutcomeDenied  = "denied"
)

// Cancel reasons set on pending rows when a rule changes.
const (
	CancelRuleDisabled          = "rule_disabled"
	CancelRuleVersionSuperseded = "rule_version_superseded"
)

// Error codes returned in {"error": code}.
const (
	CodeThresholdMissing    = "threshold_missing"
	CodeFrequencyCapMissing = "frequency_cap_missing"
	CodeVersionConflict     = "version_conflict"
	CodeRuleExists          = "rule_exists"
	CodeRuleNotFound        = "rule_not_found"
	CodeInvalidRequest      = "invalid_request"
)

const (
	ruleMaxBodyBytes = 64 << 10
	maxSteps         = 20
)

var ruleIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,99}$`)

// CodedError is a failure the handler maps to an HTTP status and a code.
type CodedError struct {
	Status int
	Code   string
}

func (e *CodedError) Error() string { return e.Code }

// Step is one step of a rule's cadence.
type Step struct {
	DelaySeconds int    `json:"delaySeconds"`
	Channel      string `json:"channel"`
	TemplateKey  string `json:"templateKey"`
}

// Definition is the immutable body of a rule version. Threshold, MaxPerDay and
// MinGapHours may be null while the rule is disabled; an enabled rule needs all
// three. ThresholdHours (incomplete-step rules) and ThresholdDays (inactivity
// rules) are read by the reminder scans, which skip a rule where they are null.
type Definition struct {
	Threshold      *float64 `json:"threshold"`
	MaxPerDay      *int     `json:"maxPerDay"`
	MinGapHours    *int     `json:"minGapHours"`
	ThresholdHours *float64 `json:"thresholdHours,omitempty"`
	ThresholdDays  *int     `json:"thresholdDays,omitempty"`
	Sequence       []Step   `json:"sequence"`
}

// Validate checks the definition. When enabled it also requires the threshold
// and both frequency caps.
func (d Definition) Validate(enabled bool) error {
	if len(d.Sequence) < 1 || len(d.Sequence) > maxSteps {
		return &CodedError{http.StatusBadRequest, CodeInvalidRequest}
	}
	for _, s := range d.Sequence {
		if s.DelaySeconds < 0 || len(s.Channel) < 1 || len(s.Channel) > 50 ||
			len(s.TemplateKey) < 1 || len(s.TemplateKey) > 200 {
			return &CodedError{http.StatusBadRequest, CodeInvalidRequest}
		}
	}
	if (d.Threshold != nil && *d.Threshold < 0) ||
		(d.MaxPerDay != nil && *d.MaxPerDay < 1) ||
		(d.MinGapHours != nil && *d.MinGapHours < 0) ||
		(d.ThresholdHours != nil && *d.ThresholdHours < 0) ||
		(d.ThresholdDays != nil && *d.ThresholdDays < 0) {
		return &CodedError{http.StatusBadRequest, CodeInvalidRequest}
	}
	if !enabled {
		return nil
	}
	if d.Threshold == nil {
		return &CodedError{http.StatusUnprocessableEntity, CodeThresholdMissing}
	}
	if d.MaxPerDay == nil || d.MinGapHours == nil {
		return &CodedError{http.StatusUnprocessableEntity, CodeFrequencyCapMissing}
	}
	return nil
}

// RuleSummary is a rule without its versions.
type RuleSummary struct {
	RuleID         string    `json:"ruleId"`
	Name           string    `json:"name"`
	Category       string    `json:"category"`
	Enabled        bool      `json:"enabled"`
	CurrentVersion int       `json:"currentVersion"`
	CreatedBy      string    `json:"createdBy"`
	CreatedAt      time.Time `json:"createdAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

// VersionItem is one immutable version of a rule.
type VersionItem struct {
	Version    int             `json:"version"`
	Definition json.RawMessage `json:"definition"`
	CreatedBy  string          `json:"createdBy"`
	CreatedAt  time.Time       `json:"createdAt"`
}

// RuleDetail is a rule with all its versions, newest first.
type RuleDetail struct {
	RuleSummary
	Versions []VersionItem `json:"versions"`
}

// CreateInput is the body of POST /admin/reminder-rules.
type CreateInput struct {
	RuleID     string     `json:"ruleId"`
	Name       string     `json:"name"`
	Category   string     `json:"category"`
	Enabled    bool       `json:"enabled"`
	Definition Definition `json:"definition"`
}

// PublishInput is the body of POST /admin/reminder-rules/{ruleId}/versions.
// Enabled is optional: omitted keeps the rule's current state.
type PublishInput struct {
	ExpectedVersion int        `json:"expectedVersion"`
	Enabled         *bool      `json:"enabled"`
	Definition      Definition `json:"definition"`
}

// PublishResult is the answer to a publish.
type PublishResult struct {
	RuleID           string `json:"ruleId"`
	Version          int    `json:"version"`
	Enabled          bool   `json:"enabled"`
	CancelledPending int64  `json:"cancelledPending"`
}

// DisableResult is the answer to a disable.
type DisableResult struct {
	RuleID           string `json:"ruleId"`
	Enabled          bool   `json:"enabled"`
	CancelledPending int64  `json:"cancelledPending"`
}

// RuleStore is the storage the rule handlers use. Every write appends its
// audit row in the same transaction. Failures the client caused are
// *CodedError.
type RuleStore interface {
	ListRules(ctx context.Context) ([]RuleSummary, error)
	GetRule(ctx context.Context, ruleID string) (RuleDetail, error)
	CreateRule(ctx context.Context, actor string, in CreateInput) (RuleDetail, error)
	PublishVersion(ctx context.Context, actor, ruleID string, in PublishInput) (PublishResult, error)
	DisableRule(ctx context.Context, actor, ruleID string) (DisableResult, error)
	AuditDenied(ctx context.Context, actor, action, ruleID string) error
}

// RuleHandler serves the /api/admin/reminder-rules routes.
type RuleHandler struct {
	Store RuleStore // nil means no database: answer 503
	Log   *slog.Logger
}

// RegisterRules mounts the routes on r, which is the /api sub-router.
func RegisterRules(r chi.Router, d *app.Deps) {
	h := &RuleHandler{Log: d.Logger}
	if d.DB != nil { // keep the interface nil, not a typed nil pointer
		h.Store = PgRuleStore{DB: d.DB}
	}
	if h.Log == nil {
		h.Log = slog.Default()
	}
	h.Routes(r)
}

// Routes mounts the handlers on r behind requireAdmin. They are attached
// directly rather than via r.Route("/admin"), which the analytics package owns.
func (h *RuleHandler) Routes(r chi.Router) {
	admin := r.With(h.requireAdmin)
	admin.Get("/admin/reminder-rules", h.list)
	admin.Post("/admin/reminder-rules", h.create)
	admin.Get("/admin/reminder-rules/{ruleId}", h.get)
	admin.Post("/admin/reminder-rules/{ruleId}/versions", h.publish)
	admin.Post("/admin/reminder-rules/{ruleId}/disable", h.disable)
}

// requireAdmin is auth.RequireAdmin plus an audit row (outcome denied) when a
// signed-in non-admin attempts a write.
func (h *RuleHandler) requireAdmin(next http.Handler) http.Handler {
	allowed := auth.RequireAdmin(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := auth.UserFrom(r.Context())
		if ok && !u.IsAdmin && r.Method != http.MethodGet && h.Store != nil {
			if err := h.Store.AuditDenied(r.Context(), u.ID.String(), deniedAction(r), chi.URLParam(r, "ruleId")); err != nil {
				h.logger().ErrorContext(r.Context(), "audit denied reminder rule write", "err", err)
			}
		}
		allowed.ServeHTTP(w, r)
	})
}

func (h *RuleHandler) logger() *slog.Logger {
	if h.Log == nil {
		return slog.Default()
	}
	return h.Log
}

func deniedAction(r *http.Request) string {
	switch {
	case strings.HasSuffix(r.URL.Path, "/versions"):
		return ActionPublish
	case strings.HasSuffix(r.URL.Path, "/disable"):
		return ActionDisable
	}
	return ActionCreate
}

func (h *RuleHandler) list(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		writeRuleError(w, http.StatusServiceUnavailable, "database not configured")
		return
	}
	items, err := h.Store.ListRules(r.Context())
	if err != nil {
		h.fail(w, r, "list reminder rules", err)
		return
	}
	writeRuleJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *RuleHandler) get(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		writeRuleError(w, http.StatusServiceUnavailable, "database not configured")
		return
	}
	id := chi.URLParam(r, "ruleId")
	if !ruleIDPattern.MatchString(id) {
		writeRuleError(w, http.StatusNotFound, CodeRuleNotFound)
		return
	}
	d, err := h.Store.GetRule(r.Context(), id)
	if err != nil {
		h.fail(w, r, "get reminder rule", err)
		return
	}
	writeRuleJSON(w, http.StatusOK, d)
}

func (h *RuleHandler) create(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		writeRuleError(w, http.StatusServiceUnavailable, "database not configured")
		return
	}
	var in CreateInput
	if !decodeRuleBody(w, r, &in) {
		return
	}
	in.Name, in.Category = strings.TrimSpace(in.Name), strings.TrimSpace(in.Category)
	if !ruleIDPattern.MatchString(in.RuleID) ||
		len(in.Name) < 1 || len(in.Name) > 200 || len(in.Category) < 1 || len(in.Category) > 100 {
		writeRuleError(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	if err := in.Definition.Validate(in.Enabled); err != nil {
		h.fail(w, r, "create reminder rule", err)
		return
	}
	d, err := h.Store.CreateRule(r.Context(), actorID(r), in)
	if err != nil {
		h.fail(w, r, "create reminder rule", err)
		return
	}
	writeRuleJSON(w, http.StatusCreated, d)
}

func (h *RuleHandler) publish(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		writeRuleError(w, http.StatusServiceUnavailable, "database not configured")
		return
	}
	id := chi.URLParam(r, "ruleId")
	var in PublishInput
	if !decodeRuleBody(w, r, &in) {
		return
	}
	if !ruleIDPattern.MatchString(id) {
		writeRuleError(w, http.StatusNotFound, CodeRuleNotFound)
		return
	}
	if in.ExpectedVersion < 1 {
		writeRuleError(w, http.StatusBadRequest, CodeInvalidRequest)
		return
	}
	res, err := h.Store.PublishVersion(r.Context(), actorID(r), id, in)
	if err != nil {
		h.fail(w, r, "publish reminder rule version", err)
		return
	}
	writeRuleJSON(w, http.StatusCreated, res)
}

func (h *RuleHandler) disable(w http.ResponseWriter, r *http.Request) {
	if h.Store == nil {
		writeRuleError(w, http.StatusServiceUnavailable, "database not configured")
		return
	}
	id := chi.URLParam(r, "ruleId")
	if !ruleIDPattern.MatchString(id) {
		writeRuleError(w, http.StatusNotFound, CodeRuleNotFound)
		return
	}
	res, err := h.Store.DisableRule(r.Context(), actorID(r), id)
	if err != nil {
		h.fail(w, r, "disable reminder rule", err)
		return
	}
	writeRuleJSON(w, http.StatusOK, res)
}

func actorID(r *http.Request) string {
	u, _ := auth.UserFrom(r.Context())
	return u.ID.String()
}

func (h *RuleHandler) fail(w http.ResponseWriter, r *http.Request, what string, err error) {
	var ce *CodedError
	if errors.As(err, &ce) {
		writeRuleError(w, ce.Status, ce.Code)
		return
	}
	h.logger().ErrorContext(r.Context(), what, "err", err)
	writeRuleError(w, http.StatusInternalServerError, "internal error")
}

func decodeRuleBody(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, ruleMaxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		writeRuleError(w, http.StatusBadRequest, CodeInvalidRequest)
		return false
	}
	return true
}

func writeRuleJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeRuleError(w http.ResponseWriter, status int, msg string) {
	writeRuleJSON(w, status, map[string]string{"error": msg})
}

// ---- Postgres store -------------------------------------------------------

// PgRuleStore is the Postgres RuleStore.
type PgRuleStore struct {
	DB interface {
		Begin(ctx context.Context) (pgx.Tx, error)
		Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
		QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	}
}

const ruleColumns = `r.rule_id, r.name, r.category, r.enabled, r.created_by, r.created_at, r.updated_at,
  (SELECT max(version) FROM reminder_rule_version v WHERE v.rule_id = r.rule_id)`

type rowScanner interface{ Scan(dest ...any) error }

func scanSummary(row rowScanner, s *RuleSummary) error {
	return row.Scan(&s.RuleID, &s.Name, &s.Category, &s.Enabled, &s.CreatedBy, &s.CreatedAt, &s.UpdatedAt, &s.CurrentVersion)
}

// ListRules implements RuleStore.
func (s PgRuleStore) ListRules(ctx context.Context) ([]RuleSummary, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+ruleColumns+` FROM reminder_rule r ORDER BY r.created_at DESC, r.rule_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RuleSummary{}
	for rows.Next() {
		var it RuleSummary
		if err := scanSummary(rows, &it); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// GetRule implements RuleStore.
func (s PgRuleStore) GetRule(ctx context.Context, ruleID string) (RuleDetail, error) {
	return loadRule(ctx, s.DB, ruleID)
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func loadRule(ctx context.Context, q querier, ruleID string) (RuleDetail, error) {
	var d RuleDetail
	err := scanSummary(q.QueryRow(ctx, `SELECT `+ruleColumns+` FROM reminder_rule r WHERE r.rule_id = $1`, ruleID), &d.RuleSummary)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, &CodedError{http.StatusNotFound, CodeRuleNotFound}
	}
	if err != nil {
		return d, err
	}
	rows, err := q.Query(ctx, `SELECT version, definition, created_by, created_at
		FROM reminder_rule_version WHERE rule_id = $1 ORDER BY version DESC`, ruleID)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	d.Versions = []VersionItem{}
	for rows.Next() {
		var v VersionItem
		if err := rows.Scan(&v.Version, &v.Definition, &v.CreatedBy, &v.CreatedAt); err != nil {
			return d, err
		}
		d.Versions = append(d.Versions, v)
	}
	return d, rows.Err()
}

// insertVersion writes the version row and its sequence rows.
func insertVersion(ctx context.Context, tx pgx.Tx, ruleID string, version int, def Definition, actor string) error {
	raw, err := json.Marshal(def)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO reminder_rule_version (rule_id, version, definition, created_by)
		VALUES ($1, $2, $3::jsonb, $4)`, ruleID, version, string(raw), actor); err != nil {
		return err
	}
	for i, st := range def.Sequence {
		if _, err := tx.Exec(ctx, `INSERT INTO reminder_sequence (rule_id, version, seq_no, delay_seconds, channel, template_key)
			VALUES ($1, $2, $3, $4, $5, $6)`, ruleID, version, i+1, st.DelaySeconds, st.Channel, st.TemplateKey); err != nil {
			return err
		}
	}
	return nil
}

func insertAudit(ctx context.Context, tx pgx.Tx, actor, action, ruleID, outcome string, detail map[string]any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO reminder_rule_audit (actor_id, action, rule_id, outcome, detail)
		VALUES ($1, $2, $3, $4, $5::jsonb)`, actor, action, ruleID, outcome, string(raw))
	return err
}

// CreateRule implements RuleStore.
func (s PgRuleStore) CreateRule(ctx context.Context, actor string, in CreateInput) (RuleDetail, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return RuleDetail{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `INSERT INTO reminder_rule (rule_id, name, category, enabled, created_by)
		VALUES ($1, $2, $3, $4, $5)`, in.RuleID, in.Name, in.Category, in.Enabled, actor)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return RuleDetail{}, &CodedError{http.StatusConflict, CodeRuleExists}
	}
	if err != nil {
		return RuleDetail{}, err
	}
	if err := insertVersion(ctx, tx, in.RuleID, 1, in.Definition, actor); err != nil {
		return RuleDetail{}, err
	}
	if err := insertAudit(ctx, tx, actor, ActionCreate, in.RuleID, OutcomeSuccess,
		map[string]any{"version": 1, "enabled": in.Enabled}); err != nil {
		return RuleDetail{}, err
	}
	d, err := loadRule(ctx, tx, in.RuleID)
	if err != nil {
		return RuleDetail{}, err
	}
	return d, tx.Commit(ctx)
}

// lockRule reads the rule's enabled flag and current version under a row lock.
func lockRule(ctx context.Context, tx pgx.Tx, ruleID string) (enabled bool, current int, err error) {
	err = tx.QueryRow(ctx, `SELECT r.enabled,
		(SELECT coalesce(max(version), 0) FROM reminder_rule_version v WHERE v.rule_id = r.rule_id)
		FROM reminder_rule r WHERE r.rule_id = $1 FOR UPDATE`, ruleID).Scan(&enabled, &current)
	if errors.Is(err, pgx.ErrNoRows) {
		err = &CodedError{http.StatusNotFound, CodeRuleNotFound}
	}
	return enabled, current, err
}

// PublishVersion implements RuleStore.
func (s PgRuleStore) PublishVersion(ctx context.Context, actor, ruleID string, in PublishInput) (PublishResult, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return PublishResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	enabled, current, err := lockRule(ctx, tx, ruleID)
	if err != nil {
		return PublishResult{}, err
	}
	if in.ExpectedVersion != current {
		return PublishResult{}, &CodedError{http.StatusConflict, CodeVersionConflict}
	}
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if err := in.Definition.Validate(enabled); err != nil {
		return PublishResult{}, err
	}
	next := current + 1
	if err := insertVersion(ctx, tx, ruleID, next, in.Definition, actor); err != nil {
		return PublishResult{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE reminder_rule SET enabled = $2, updated_at = now() WHERE rule_id = $1`, ruleID, enabled); err != nil {
		return PublishResult{}, err
	}
	tag, err := tx.Exec(ctx, `UPDATE pending_reminder
		SET status = 'cancelled', cancel_reason = $3, updated_at = now()
		WHERE rule_id = $1 AND rule_version < $2 AND status IN ('pending','deferred')`,
		ruleID, next, CancelRuleVersionSuperseded)
	if err != nil {
		return PublishResult{}, err
	}
	res := PublishResult{RuleID: ruleID, Version: next, Enabled: enabled, CancelledPending: tag.RowsAffected()}
	if err := insertAudit(ctx, tx, actor, ActionPublish, ruleID, OutcomeSuccess,
		map[string]any{"version": next, "enabled": enabled, "cancelledPending": res.CancelledPending}); err != nil {
		return PublishResult{}, err
	}
	return res, tx.Commit(ctx)
}

// DisableRule implements RuleStore.
func (s PgRuleStore) DisableRule(ctx context.Context, actor, ruleID string) (DisableResult, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return DisableResult{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, _, err := lockRule(ctx, tx, ruleID); err != nil {
		return DisableResult{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE reminder_rule SET enabled = false, updated_at = now() WHERE rule_id = $1`, ruleID); err != nil {
		return DisableResult{}, err
	}
	tag, err := tx.Exec(ctx, `UPDATE pending_reminder
		SET status = 'cancelled', cancel_reason = $2, updated_at = now()
		WHERE rule_id = $1 AND status IN ('pending','deferred')`, ruleID, CancelRuleDisabled)
	if err != nil {
		return DisableResult{}, err
	}
	res := DisableResult{RuleID: ruleID, Enabled: false, CancelledPending: tag.RowsAffected()}
	if err := insertAudit(ctx, tx, actor, ActionDisable, ruleID, OutcomeSuccess,
		map[string]any{"cancelledPending": res.CancelledPending}); err != nil {
		return DisableResult{}, err
	}
	return res, tx.Commit(ctx)
}

// AuditDenied implements RuleStore.
func (s PgRuleStore) AuditDenied(ctx context.Context, actor, action, ruleID string) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := insertAudit(ctx, tx, actor, action, ruleID, OutcomeDenied, map[string]any{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
