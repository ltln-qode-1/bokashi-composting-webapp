package gamification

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
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

// Audit actions and outcomes written to gam_rule_audit.
const (
	ActionCreate       = "create"
	ActionReplaceDraft = "replace_draft"
	ActionPublish      = "publish"
	ActionRollback     = "rollback"
	ActionDelete       = "delete"

	OutcomeSuccess = "success"
	OutcomeError   = "error"
	OutcomeDenied  = "denied"
)

// Version statuses stored in gam_rule_versions.status.
const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	StatusRetired   = "retired"
)

// Error codes returned in {"error": code}.
const (
	CodeValidationFailed = "validation_failed"
	CodeInvalidRequest   = "invalid_request"
	CodeRuleNotFound     = "rule_not_found"
	CodeVersionNotFound  = "version_not_found"
	CodeRuleExists       = "rule_exists"
	CodeNoDraft          = "no_draft"
	CodeKeyMismatch      = "rule_identity_mismatch"
)

const (
	adminMaxBodyBytes = 64 << 10
	maxRuleListLimit  = 500
)

var ruleKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,99}$`)

// CodedError is a failure the handler maps to an HTTP status and a code.
type CodedError struct {
	Status  int
	Code    string
	Details []Detail
}

func (e *CodedError) Error() string { return e.Code }

// Detail locates one validation failure.
type Detail struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// RuleSummary is a rule without its versions. CurrentVersion is the published
// version number, 0 while the rule has none. DraftVersion is 0 without a draft.
type RuleSummary struct {
	ID             uuid.UUID `json:"id"`
	Key            string    `json:"key"`
	Kind           string    `json:"kind"`
	CurrentVersion int       `json:"currentVersion"`
	DraftVersion   int       `json:"draftVersion"`
	CreatedAt      time.Time `json:"createdAt"`
}

// VersionItem is one version of a rule.
type VersionItem struct {
	ID            uuid.UUID       `json:"id"`
	Version       int             `json:"version"`
	Status        string          `json:"status"`
	Body          json.RawMessage `json:"body"`
	SchemaVersion string          `json:"schemaVersion"`
	PublishedAt   *time.Time      `json:"publishedAt"`
	PublishedBy   *uuid.UUID      `json:"publishedBy"`
}

// RuleDetail is a rule with all its versions, newest first.
type RuleDetail struct {
	RuleSummary
	Versions []VersionItem `json:"versions"`
}

// RuleBody is the request body of create and replace-draft: one DSL v1 rule.
type RuleBody struct {
	Body json.RawMessage `json:"body"`
}

// RollbackInput is the body of the rollback route.
type RollbackInput struct {
	ToVersion int `json:"toVersion"`
}

// RuleAdminStore is the storage the admin handlers use. Every write appends
// its audit row; failures the client caused are *CodedError and are audited
// with outcome error.
type RuleAdminStore interface {
	ListRules(ctx context.Context, limit int) ([]RuleSummary, error)
	GetRule(ctx context.Context, id uuid.UUID) (RuleDetail, error)
	CreateRule(ctx context.Context, actor string, rule Rule) (RuleDetail, error)
	ReplaceDraft(ctx context.Context, actor string, id uuid.UUID, rule Rule) (RuleDetail, error)
	Publish(ctx context.Context, actor string, id uuid.UUID) (RuleDetail, error)
	Rollback(ctx context.Context, actor string, id uuid.UUID, toVersion int) (RuleDetail, error)
	Delete(ctx context.Context, actor string, id uuid.UUID) error
	EnqueueReplay(ctx context.Context, actor string, id uuid.UUID, in ReplayRequest) (ReplayRun, error)
	GetReplay(ctx context.Context, id uuid.UUID) (ReplayRun, error)
	// Audit appends one row outside any write transaction (error, denied).
	Audit(ctx context.Context, actor, action, ruleID, outcome string, detail map[string]any) error
}

// RuleAdminHandler serves the /api/admin/gamification routes.
type RuleAdminHandler struct {
	Store RuleAdminStore // nil means no database: answer 503
	Log   *slog.Logger
}

// RegisterAdmin mounts the routes on r, which is the /api sub-router.
func RegisterAdmin(r chi.Router, d *app.Deps) {
	h := &RuleAdminHandler{Log: d.Logger}
	if d.DB != nil { // keep the interface nil, not a typed nil pointer
		h.Store = PgRuleAdminStore{DB: d.DB}
	}
	h.Routes(r)
}

// Routes mounts the handlers on r behind requireAdmin. They are attached
// directly rather than via r.Route("/admin"), which the analytics package owns.
func (h *RuleAdminHandler) Routes(r chi.Router) {
	admin := r.With(h.requireAdmin)
	admin.Get("/admin/gamification/rules", h.list)
	admin.Post("/admin/gamification/rules", h.create)
	admin.Get("/admin/gamification/rules/{ruleId}", h.get)
	admin.Put("/admin/gamification/rules/{ruleId}/draft", h.replaceDraft)
	admin.Post("/admin/gamification/rules/{ruleId}/publish", h.publish)
	admin.Post("/admin/gamification/rules/{ruleId}/rollback", h.rollback)
	admin.Delete("/admin/gamification/rules/{ruleId}", h.remove)
	admin.Post("/admin/gamification/rules/{ruleId}/replay", h.enqueueReplay)
	admin.Get("/admin/gamification/replays/{replayRunId}", h.getReplay)
}

func (h *RuleAdminHandler) logger() *slog.Logger {
	if h.Log == nil {
		return slog.Default()
	}
	return h.Log
}

// requireAdmin is auth.RequireAdmin plus a denied audit row when a signed-in
// non-admin attempts a write.
func (h *RuleAdminHandler) requireAdmin(next http.Handler) http.Handler {
	allowed := auth.RequireAdmin(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := auth.UserFrom(r.Context())
		if ok && !u.IsAdmin && r.Method != http.MethodGet && h.Store != nil {
			if err := h.Store.Audit(r.Context(), u.ID.String(), deniedAction(r), chi.URLParam(r, "ruleId"), OutcomeDenied, map[string]any{}); err != nil {
				h.logger().ErrorContext(r.Context(), "audit denied gamification rule write", "err", err)
			}
		}
		allowed.ServeHTTP(w, r)
	})
}

func deniedAction(r *http.Request) string {
	switch {
	case r.Method == http.MethodDelete:
		return ActionDelete
	case r.Method == http.MethodPut:
		return ActionReplaceDraft
	case strings.HasSuffix(r.URL.Path, "/publish"):
		return ActionPublish
	case strings.HasSuffix(r.URL.Path, "/rollback"):
		return ActionRollback
	case strings.HasSuffix(r.URL.Path, "/replay"):
		return ActionReplayEnqueue
	}
	return ActionCreate
}

func (h *RuleAdminHandler) list(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	items, err := h.Store.ListRules(r.Context(), maxRuleListLimit)
	if err != nil {
		h.fail(w, r, "", "", "list gamification rules", err)
		return
	}
	writeAdminJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *RuleAdminHandler) get(w http.ResponseWriter, r *http.Request) {
	id, ok := h.ruleID(w, r)
	if !ok {
		return
	}
	d, err := h.Store.GetRule(r.Context(), id)
	if err != nil {
		h.fail(w, r, "", "", "get gamification rule", err)
		return
	}
	writeAdminJSON(w, http.StatusOK, d)
}

func (h *RuleAdminHandler) create(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	actor := actorID(r)
	rule, derr := h.decodeRule(w, r)
	if derr != nil {
		h.fail(w, r, actor, ActionCreate, "create gamification rule", derr)
		return
	}
	d, err := h.Store.CreateRule(r.Context(), actor, rule)
	if err != nil {
		h.fail(w, r, actor, ActionCreate, "create gamification rule", err)
		return
	}
	writeAdminJSON(w, http.StatusCreated, d)
}

func (h *RuleAdminHandler) replaceDraft(w http.ResponseWriter, r *http.Request) {
	id, ok := h.ruleID(w, r)
	if !ok {
		return
	}
	actor := actorID(r)
	rule, derr := h.decodeRule(w, r)
	if derr != nil {
		h.fail(w, r, actor, ActionReplaceDraft, "replace gamification draft", derr, id.String())
		return
	}
	d, err := h.Store.ReplaceDraft(r.Context(), actor, id, rule)
	if err != nil {
		h.fail(w, r, actor, ActionReplaceDraft, "replace gamification draft", err, id.String())
		return
	}
	writeAdminJSON(w, http.StatusOK, d)
}

func (h *RuleAdminHandler) publish(w http.ResponseWriter, r *http.Request) {
	id, ok := h.ruleID(w, r)
	if !ok {
		return
	}
	actor := actorID(r)
	d, err := h.Store.Publish(r.Context(), actor, id)
	if err != nil {
		h.fail(w, r, actor, ActionPublish, "publish gamification rule", err, id.String())
		return
	}
	writeAdminJSON(w, http.StatusOK, d)
}

func (h *RuleAdminHandler) rollback(w http.ResponseWriter, r *http.Request) {
	id, ok := h.ruleID(w, r)
	if !ok {
		return
	}
	actor := actorID(r)
	var in RollbackInput
	if !decodeAdminBody(r, w, &in) || in.ToVersion < 1 {
		h.fail(w, r, actor, ActionRollback, "rollback gamification rule",
			&CodedError{Status: http.StatusBadRequest, Code: CodeInvalidRequest}, id.String())
		return
	}
	d, err := h.Store.Rollback(r.Context(), actor, id, in.ToVersion)
	if err != nil {
		h.fail(w, r, actor, ActionRollback, "rollback gamification rule", err, id.String())
		return
	}
	writeAdminJSON(w, http.StatusOK, d)
}

func (h *RuleAdminHandler) remove(w http.ResponseWriter, r *http.Request) {
	id, ok := h.ruleID(w, r)
	if !ok {
		return
	}
	actor := actorID(r)
	if err := h.Store.Delete(r.Context(), actor, id); err != nil {
		h.fail(w, r, actor, ActionDelete, "delete gamification rule", err, id.String())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (h *RuleAdminHandler) ready(w http.ResponseWriter) bool {
	if h.Store == nil {
		writeAdminError(w, http.StatusServiceUnavailable, "database not configured")
		return false
	}
	return true
}

// ruleID checks the store and parses the {ruleId} path value; an unparsable
// id is a 404, the same as an unknown one.
func (h *RuleAdminHandler) ruleID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	if !h.ready(w) {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(chi.URLParam(r, "ruleId"))
	if err != nil {
		writeAdminError(w, http.StatusNotFound, CodeRuleNotFound)
		return uuid.Nil, false
	}
	return id, true
}

func actorID(r *http.Request) string {
	u, _ := auth.UserFrom(r.Context())
	return u.ID.String()
}

// decodeRule reads {"body": <rule>} and validates the rule with Validate. A
// malformed body, an unknown field or a rule Validate rejects is a 422 with
// details[].path.
func (h *RuleAdminHandler) decodeRule(w http.ResponseWriter, r *http.Request) (Rule, *CodedError) {
	var in RuleBody
	if !decodeAdminBody(r, w, &in) || len(in.Body) == 0 {
		return Rule{}, &CodedError{Status: http.StatusBadRequest, Code: CodeInvalidRequest}
	}
	return ParseRuleBody(in.Body)
}

// ParseRuleBody strictly decodes a stored or submitted rule body and runs
// Validate on it. Unknown fields fail closed.
func ParseRuleBody(raw []byte) (Rule, *CodedError) {
	var rule Rule
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rule); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		msg := "body is not a valid rule object"
		if err != nil {
			msg = err.Error()
		}
		return Rule{}, validationError("body", msg)
	}
	if err := Validate(rule); err != nil {
		msg := strings.TrimPrefix(err.Error(), ErrInvalidRule.Error()+": ")
		return Rule{}, validationError(rulePath(msg), msg)
	}
	if !ruleKeyPattern.MatchString(rule.ID) {
		return Rule{}, validationError("id", "id must match "+ruleKeyPattern.String())
	}
	return rule, nil
}

func validationError(path, msg string) *CodedError {
	return &CodedError{
		Status:  http.StatusUnprocessableEntity,
		Code:    CodeValidationFailed,
		Details: []Detail{{Path: path, Message: msg}},
	}
}

// rulePath maps a Validate message to the JSON path of the offending field.
// Validate returns messages, not paths, and is reused unchanged, so this is a
// prefix table; anything unmatched is attributed to the body root.
func rulePath(msg string) string {
	table := []struct{ prefix, path string }{
		{"unsupported dsl", "body.dsl"},
		{"id is", "body.id"},
		{"unknown kind", "body.kind"},
		{"filter", "body.filter"},
		{"bad field predicate", "body.filter.fieldPredicates"},
		{"streak rule", "body.condition.type"},
		{"badge reward", "body.reward.badgeId"},
		{"points", "body.reward.points"},
		{"unknown reward", "body.reward.type"},
		{"tag filter", "body.filter.tags"},
		{"window", "body.window"},
		{"graceHours", "body.streak.graceHours"},
		{"tzSource", "body.streak.tzSource"},
		{"once_per_window", "body.repeatability"},
		{"unknown repeatability", "body.repeatability"},
		{"event is required", "body.event"},
		{"grace", "body.condition.grace"},
		{"unknown condition", "body.condition.type"},
		{"count", "body.condition"},
		{"sum metric", "body.condition"},
		{"sequence", "body.condition.steps"},
		{"withinSeconds", "body.condition.withinSeconds"},
		{"days", "body.condition.days"},
		{"all ", "body.condition.children"},
		{"any ", "body.condition.children"},
	}
	for _, e := range table {
		if strings.HasPrefix(msg, e.prefix) {
			return e.path
		}
	}
	return "body"
}

// fail maps an error to its HTTP answer and, for a write (action != ""),
// appends an error audit row for client-caused failures. The store writes its
// own success row in the write transaction.
func (h *RuleAdminHandler) fail(w http.ResponseWriter, r *http.Request, actor, action, what string, err error, ruleID ...string) {
	var ce *CodedError
	if errors.As(err, &ce) {
		if action != "" {
			rid := strings.Join(ruleID, "")
			detail := map[string]any{"status": ce.Status, "code": ce.Code}
			if len(ce.Details) > 0 {
				detail["details"] = ce.Details
			}
			if aerr := h.Store.Audit(r.Context(), actor, action, rid, OutcomeError, detail); aerr != nil {
				h.logger().ErrorContext(r.Context(), "audit gamification rule error", "err", aerr)
			}
		}
		body := map[string]any{"error": ce.Code}
		if len(ce.Details) > 0 {
			body["details"] = ce.Details
		}
		writeAdminJSON(w, ce.Status, body)
		return
	}
	h.logger().ErrorContext(r.Context(), what, "err", err)
	writeAdminError(w, http.StatusInternalServerError, "internal error")
}

func decodeAdminBody(r *http.Request, w http.ResponseWriter, v any) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, adminMaxBodyBytes))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil && dec.Decode(&struct{}{}) == io.EOF
}

func writeAdminJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAdminError(w http.ResponseWriter, status int, msg string) {
	writeAdminJSON(w, status, map[string]string{"error": msg})
}

// ---- Postgres store -------------------------------------------------------

type adminQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PgRuleAdminStore is the Postgres RuleAdminStore.
type PgRuleAdminStore struct {
	DB interface {
		adminQuerier
		Begin(ctx context.Context) (pgx.Tx, error)
	}
}

const summaryColumns = `r.id, r.key, r.kind, r.created_at,
  coalesce((SELECT v.version FROM gam_rule_versions v WHERE v.id = r.current_version_id), 0),
  coalesce((SELECT v.version FROM gam_rule_versions v WHERE v.rule_id = r.id AND v.status = 'draft'), 0)`

func scanSummary(row interface{ Scan(...any) error }, s *RuleSummary) error {
	return row.Scan(&s.ID, &s.Key, &s.Kind, &s.CreatedAt, &s.CurrentVersion, &s.DraftVersion)
}

// ListRules implements RuleAdminStore. Soft-deleted rules are hidden.
func (s PgRuleAdminStore) ListRules(ctx context.Context, limit int) ([]RuleSummary, error) {
	rows, err := s.DB.Query(ctx, `SELECT `+summaryColumns+` FROM gam_rules r
		WHERE r.deleted_at IS NULL ORDER BY r.created_at DESC, r.key LIMIT $1`, limit)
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

// GetRule implements RuleAdminStore.
func (s PgRuleAdminStore) GetRule(ctx context.Context, id uuid.UUID) (RuleDetail, error) {
	return loadRuleDetail(ctx, s.DB, id)
}

func loadRuleDetail(ctx context.Context, q adminQuerier, id uuid.UUID) (RuleDetail, error) {
	var d RuleDetail
	err := scanSummary(q.QueryRow(ctx, `SELECT `+summaryColumns+` FROM gam_rules r
		WHERE r.id = $1 AND r.deleted_at IS NULL`, id), &d.RuleSummary)
	if errors.Is(err, pgx.ErrNoRows) {
		return d, &CodedError{Status: http.StatusNotFound, Code: CodeRuleNotFound}
	}
	if err != nil {
		return d, err
	}
	rows, err := q.Query(ctx, `SELECT id, version, status, body, schema_version, published_at, published_by
		FROM gam_rule_versions WHERE rule_id = $1 ORDER BY version DESC`, id)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	d.Versions = []VersionItem{}
	for rows.Next() {
		var v VersionItem
		if err := rows.Scan(&v.ID, &v.Version, &v.Status, &v.Body, &v.SchemaVersion, &v.PublishedAt, &v.PublishedBy); err != nil {
			return d, err
		}
		d.Versions = append(d.Versions, v)
	}
	return d, rows.Err()
}

func insertAdminAudit(ctx context.Context, q adminQuerier, actor, action, ruleID, outcome string, detail map[string]any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	var n int64
	return q.QueryRow(ctx, `INSERT INTO gam_rule_audit (actor_id, action, rule_id, outcome, detail)
		VALUES ($1, $2, $3, $4, $5::jsonb) RETURNING audit_id`, actor, action, ruleID, outcome, string(raw)).Scan(&n)
}

// Audit implements RuleAdminStore.
func (s PgRuleAdminStore) Audit(ctx context.Context, actor, action, ruleID, outcome string, detail map[string]any) error {
	return insertAdminAudit(ctx, s.DB, actor, action, ruleID, outcome, detail)
}

// bodyJSON stamps the version number into the stored body.
func bodyJSON(rule Rule, version int) ([]byte, error) {
	rule.Version = version
	return json.Marshal(rule)
}

type lockedRule struct {
	kind, key  string
	current    *uuid.UUID
	maxVersion int
}

// lockRule reads a live rule under a row lock.
func lockRule(ctx context.Context, tx pgx.Tx, id uuid.UUID) (lockedRule, error) {
	var l lockedRule
	err := tx.QueryRow(ctx, `SELECT r.kind, r.key, r.current_version_id,
		(SELECT coalesce(max(version), 0) FROM gam_rule_versions v WHERE v.rule_id = r.id)
		FROM gam_rules r WHERE r.id = $1 AND r.deleted_at IS NULL FOR UPDATE`, id).
		Scan(&l.kind, &l.key, &l.current, &l.maxVersion)
	if errors.Is(err, pgx.ErrNoRows) {
		err = &CodedError{Status: http.StatusNotFound, Code: CodeRuleNotFound}
	}
	return l, err
}

// run executes fn in a transaction. fn's success row is appended before
// commit; a failure rolls everything back and the handler audits it.
func (s PgRuleAdminStore) run(ctx context.Context, fn func(tx pgx.Tx) (RuleDetail, map[string]any, string, string, error)) (RuleDetail, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return RuleDetail{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	d, detail, action, actor, err := fn(tx)
	if err != nil {
		return RuleDetail{}, err
	}
	if err := insertAdminAudit(ctx, tx, actor, action, d.ID.String(), OutcomeSuccess, detail); err != nil {
		return RuleDetail{}, err
	}
	return d, tx.Commit(ctx)
}

// CreateRule implements RuleAdminStore: a new rule with draft version 1.
func (s PgRuleAdminStore) CreateRule(ctx context.Context, actor string, rule Rule) (RuleDetail, error) {
	return s.run(ctx, func(tx pgx.Tx) (RuleDetail, map[string]any, string, string, error) {
		id := uuid.New()
		_, err := tx.Exec(ctx, `INSERT INTO gam_rules (id, kind, key) VALUES ($1, $2, $3)`, id, rule.Kind, rule.ID)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			err = &CodedError{Status: http.StatusConflict, Code: CodeRuleExists}
		}
		if err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		if err := insertVersion(ctx, tx, id, 1, StatusDraft, rule); err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		d, err := loadRuleDetail(ctx, tx, id)
		return d, map[string]any{"version": 1, "key": rule.ID}, ActionCreate, actor, err
	})
}

func insertVersion(ctx context.Context, tx pgx.Tx, ruleID uuid.UUID, version int, status string, rule Rule) error {
	raw, err := bodyJSON(rule, version)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO gam_rule_versions (id, rule_id, version, status, body, schema_version)
		VALUES ($1, $2, $3, $4, $5::jsonb, $6)`, uuid.New(), ruleID, version, status, string(raw), DSLVersion)
	return err
}

// ReplaceDraft implements RuleAdminStore. A rule without a draft gets a new
// version row; an existing draft body is replaced in place. A published
// version is never touched. The key and kind of a rule never change.
func (s PgRuleAdminStore) ReplaceDraft(ctx context.Context, actor string, id uuid.UUID, rule Rule) (RuleDetail, error) {
	return s.run(ctx, func(tx pgx.Tx) (RuleDetail, map[string]any, string, string, error) {
		l, err := lockRule(ctx, tx, id)
		if err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		if rule.ID != l.key || rule.Kind != l.kind {
			return RuleDetail{}, nil, "", "", &CodedError{Status: http.StatusUnprocessableEntity, Code: CodeKeyMismatch,
				Details: []Detail{{Path: "body.id", Message: "id and kind must equal the rule's key and kind"}}}
		}
		var draftID uuid.UUID
		var draftVersion int
		err = tx.QueryRow(ctx, `SELECT id, version FROM gam_rule_versions
			WHERE rule_id = $1 AND status = 'draft' FOR UPDATE`, id).Scan(&draftID, &draftVersion)
		version := draftVersion
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			version = l.maxVersion + 1
			err = insertVersion(ctx, tx, id, version, StatusDraft, rule)
		case err == nil:
			var raw []byte
			if raw, err = bodyJSON(rule, version); err == nil {
				_, err = tx.Exec(ctx, `UPDATE gam_rule_versions SET body = $2::jsonb, schema_version = $3
					WHERE id = $1 AND status = 'draft'`, draftID, string(raw), DSLVersion)
			}
		}
		if err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		d, err := loadRuleDetail(ctx, tx, id)
		return d, map[string]any{"version": version}, ActionReplaceDraft, actor, err
	})
}

// promote retires the current published version, publishes versionID and
// points the rule at it.
func promote(ctx context.Context, tx pgx.Tx, ruleID uuid.UUID, l lockedRule, versionID uuid.UUID, actor string) error {
	if l.current != nil {
		if _, err := tx.Exec(ctx, `UPDATE gam_rule_versions SET status = 'retired' WHERE id = $1`, *l.current); err != nil {
			return err
		}
	}
	by, err := uuid.Parse(actor)
	var publishedBy *uuid.UUID
	if err == nil {
		publishedBy = &by
	}
	if _, err := tx.Exec(ctx, `UPDATE gam_rule_versions SET status = 'published', published_at = now(), published_by = $2
		WHERE id = $1`, versionID, publishedBy); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE gam_rules SET current_version_id = $2 WHERE id = $1`, ruleID, versionID)
	return err
}

// Publish implements RuleAdminStore. The draft body is validated again, so a
// body that no longer passes is never stored as published.
func (s PgRuleAdminStore) Publish(ctx context.Context, actor string, id uuid.UUID) (RuleDetail, error) {
	return s.run(ctx, func(tx pgx.Tx) (RuleDetail, map[string]any, string, string, error) {
		l, err := lockRule(ctx, tx, id)
		if err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		var draftID uuid.UUID
		var version int
		var raw []byte
		err = tx.QueryRow(ctx, `SELECT id, version, body FROM gam_rule_versions
			WHERE rule_id = $1 AND status = 'draft' FOR UPDATE`, id).Scan(&draftID, &version, &raw)
		if errors.Is(err, pgx.ErrNoRows) {
			err = &CodedError{Status: http.StatusConflict, Code: CodeNoDraft}
		}
		if err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		if _, cerr := ParseRuleBody(raw); cerr != nil {
			return RuleDetail{}, nil, "", "", cerr
		}
		if err := promote(ctx, tx, id, l, draftID, actor); err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		d, err := loadRuleDetail(ctx, tx, id)
		return d, map[string]any{"version": version}, ActionPublish, actor, err
	})
}

// Rollback implements RuleAdminStore: the body of a published or retired
// version is copied into a new, highest-numbered published version. History
// is never rewritten.
func (s PgRuleAdminStore) Rollback(ctx context.Context, actor string, id uuid.UUID, toVersion int) (RuleDetail, error) {
	return s.run(ctx, func(tx pgx.Tx) (RuleDetail, map[string]any, string, string, error) {
		l, err := lockRule(ctx, tx, id)
		if err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		var raw []byte
		err = tx.QueryRow(ctx, `SELECT body FROM gam_rule_versions
			WHERE rule_id = $1 AND version = $2 AND status IN ('published','retired')`, id, toVersion).Scan(&raw)
		if errors.Is(err, pgx.ErrNoRows) {
			err = &CodedError{Status: http.StatusNotFound, Code: CodeVersionNotFound}
		}
		if err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		rule, cerr := ParseRuleBody(raw)
		if cerr != nil {
			return RuleDetail{}, nil, "", "", cerr
		}
		next := l.maxVersion + 1
		if err := insertVersion(ctx, tx, id, next, StatusDraft, rule); err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		var newID uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT id FROM gam_rule_versions WHERE rule_id = $1 AND version = $2`, id, next).Scan(&newID); err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		if err := promote(ctx, tx, id, l, newID, actor); err != nil {
			return RuleDetail{}, nil, "", "", err
		}
		d, err := loadRuleDetail(ctx, tx, id)
		return d, map[string]any{"version": next, "restoredFrom": toVersion}, ActionRollback, actor, err
	})
}

// Delete implements RuleAdminStore: sets deleted_at only. Versions, awards,
// state and progress rows are not touched.
func (s PgRuleAdminStore) Delete(ctx context.Context, actor string, id uuid.UUID) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := lockRule(ctx, tx, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE gam_rules SET deleted_at = now() WHERE id = $1`, id); err != nil {
		return err
	}
	if err := insertAdminAudit(ctx, tx, actor, ActionDelete, id.String(), OutcomeSuccess, map[string]any{}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
