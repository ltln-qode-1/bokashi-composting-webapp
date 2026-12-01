package reminders

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

type auditRow struct{ actor, action, ruleID, outcome string }

// fakeRuleStore mimics the Postgres store's rules: version = previous + 1,
// expectedVersion check, validation against the resulting enabled state, one
// audit row per write.
type fakeRuleStore struct {
	rules   map[string]*RuleSummary
	pending map[string]int64
	audit   []auditRow
}

func newFakeRuleStore() *fakeRuleStore {
	return &fakeRuleStore{rules: map[string]*RuleSummary{}, pending: map[string]int64{}}
}

func (f *fakeRuleStore) ListRules(context.Context) ([]RuleSummary, error) {
	out := []RuleSummary{}
	for _, r := range f.rules {
		out = append(out, *r)
	}
	return out, nil
}

func (f *fakeRuleStore) GetRule(_ context.Context, id string) (RuleDetail, error) {
	r, ok := f.rules[id]
	if !ok {
		return RuleDetail{}, &CodedError{http.StatusNotFound, CodeRuleNotFound}
	}
	return RuleDetail{RuleSummary: *r, Versions: []VersionItem{}}, nil
}

func (f *fakeRuleStore) CreateRule(_ context.Context, actor string, in CreateInput) (RuleDetail, error) {
	if _, ok := f.rules[in.RuleID]; ok {
		return RuleDetail{}, &CodedError{http.StatusConflict, CodeRuleExists}
	}
	r := &RuleSummary{RuleID: in.RuleID, Name: in.Name, Category: in.Category, Enabled: in.Enabled, CurrentVersion: 1}
	f.rules[in.RuleID] = r
	f.audit = append(f.audit, auditRow{actor, ActionCreate, in.RuleID, OutcomeSuccess})
	return RuleDetail{RuleSummary: *r, Versions: []VersionItem{}}, nil
}

func (f *fakeRuleStore) PublishVersion(_ context.Context, actor, id string, in PublishInput) (PublishResult, error) {
	r, ok := f.rules[id]
	if !ok {
		return PublishResult{}, &CodedError{http.StatusNotFound, CodeRuleNotFound}
	}
	if in.ExpectedVersion != r.CurrentVersion {
		return PublishResult{}, &CodedError{http.StatusConflict, CodeVersionConflict}
	}
	enabled := r.Enabled
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	if err := in.Definition.Validate(enabled); err != nil {
		return PublishResult{}, err
	}
	r.CurrentVersion++
	r.Enabled = enabled
	n := f.pending[id]
	f.pending[id] = 0
	f.audit = append(f.audit, auditRow{actor, ActionPublish, id, OutcomeSuccess})
	return PublishResult{RuleID: id, Version: r.CurrentVersion, Enabled: enabled, CancelledPending: n}, nil
}

func (f *fakeRuleStore) DisableRule(_ context.Context, actor, id string) (DisableResult, error) {
	r, ok := f.rules[id]
	if !ok {
		return DisableResult{}, &CodedError{http.StatusNotFound, CodeRuleNotFound}
	}
	r.Enabled = false
	n := f.pending[id]
	f.pending[id] = 0
	f.audit = append(f.audit, auditRow{actor, ActionDisable, id, OutcomeSuccess})
	return DisableResult{RuleID: id, CancelledPending: n}, nil
}

func (f *fakeRuleStore) AuditDenied(_ context.Context, actor, action, id string) error {
	f.audit = append(f.audit, auditRow{actor, action, id, OutcomeDenied})
	return nil
}

// serveRules mounts the handler with `as` as the logged-in user (nil = anonymous).
func serveRules(f *fakeRuleStore, as *auth.User, method, target, body string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if as != nil {
				req = req.WithContext(auth.WithUser(req.Context(), as))
			}
			next.ServeHTTP(w, req)
		})
	})
	(&RuleHandler{Store: f}).Routes(r)
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var b map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return b["error"]
}

const seq = `"sequence":[{"delaySeconds":3600,"channel":"push","templateKey":"nudge_1"}]`

func definition(threshold, maxPerDay, minGap string) string {
	return `{"threshold":` + threshold + `,"maxPerDay":` + maxPerDay + `,"minGapHours":` + minGap + `,` + seq + `}`
}

func createBody(id string, enabled bool, def string) string {
	e := "false"
	if enabled {
		e = "true"
	}
	return `{"ruleId":"` + id + `","name":"Nudge","category":"setup","enabled":` + e + `,"definition":` + def + `}`
}

func TestRuleAuthorization(t *testing.T) {
	f := newFakeRuleStore()
	member := &auth.User{ID: uuid.New()}
	if rec := serveRules(f, nil, "GET", "/admin/reminder-rules", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous list = %d", rec.Code)
	}
	if rec := serveRules(f, member, "GET", "/admin/reminder-rules", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("member list = %d", rec.Code)
	}
	if len(f.audit) != 0 {
		t.Fatalf("a refused read wrote audit rows: %v", f.audit)
	}
	for _, c := range []struct{ target, action string }{
		{"/admin/reminder-rules", ActionCreate},
		{"/admin/reminder-rules/r1/versions", ActionPublish},
		{"/admin/reminder-rules/r1/disable", ActionDisable},
	} {
		f.audit = nil
		if rec := serveRules(f, member, "POST", c.target, `{}`); rec.Code != http.StatusForbidden {
			t.Fatalf("member POST %s = %d", c.target, rec.Code)
		}
		if len(f.audit) != 1 || f.audit[0].outcome != OutcomeDenied || f.audit[0].action != c.action ||
			f.audit[0].actor != member.ID.String() {
			t.Fatalf("POST %s audit = %v", c.target, f.audit)
		}
	}
	if rec := serveRules(f, nil, "POST", "/admin/reminder-rules", `{}`); rec.Code != http.StatusUnauthorized || len(f.audit) != 1 {
		t.Fatalf("anonymous POST = %d, audit rows %d", rec.Code, len(f.audit))
	}
}

func TestCreateValidation(t *testing.T) {
	admin := &auth.User{ID: uuid.New(), IsAdmin: true}
	cases := []struct {
		name string
		body string
		code int
		err  string
	}{
		{"ok enabled", createBody("r1", true, definition("3", "2", "6")), http.StatusCreated, ""},
		{"disabled may be incomplete", createBody("r2", false, definition("null", "null", "null")), http.StatusCreated, ""},
		{"threshold missing", createBody("r3", true, definition("null", "2", "6")), http.StatusUnprocessableEntity, CodeThresholdMissing},
		{"max per day missing", createBody("r3", true, definition("3", "null", "6")), http.StatusUnprocessableEntity, CodeFrequencyCapMissing},
		{"min gap missing", createBody("r3", true, definition("3", "2", "null")), http.StatusUnprocessableEntity, CodeFrequencyCapMissing},
		{"omitted threshold", createBody("r3", true, `{"maxPerDay":1,"minGapHours":1,`+seq+`}`), http.StatusUnprocessableEntity, CodeThresholdMissing},
		{"bad id", createBody("Bad Id", false, definition("1", "1", "1")), http.StatusBadRequest, CodeInvalidRequest},
		{"no steps", createBody("r4", false, `{"threshold":1,"maxPerDay":1,"minGapHours":1,"sequence":[]}`), http.StatusBadRequest, CodeInvalidRequest},
		{"unknown field", `{"ruleId":"r5","nope":1}`, http.StatusBadRequest, CodeInvalidRequest},
		{"duplicate", createBody("r1", true, definition("3", "2", "6")), http.StatusConflict, CodeRuleExists},
	}
	f := newFakeRuleStore()
	for _, c := range cases {
		rec := serveRules(f, admin, "POST", "/admin/reminder-rules", c.body)
		if rec.Code != c.code {
			t.Fatalf("%s: status %d, want %d (%s)", c.name, rec.Code, c.code, rec.Body.String())
		}
		if c.err != "" && errCode(t, rec) != c.err {
			t.Fatalf("%s: code %q, want %q", c.name, errCode(t, rec), c.err)
		}
	}
	if len(f.audit) != 2 {
		t.Fatalf("audit rows = %d, want 2 (only the successful creates)", len(f.audit))
	}
}

func TestPublishAndDisable(t *testing.T) {
	admin := &auth.User{ID: uuid.New(), IsAdmin: true}
	f := newFakeRuleStore()
	serveRules(f, admin, "POST", "/admin/reminder-rules", createBody("r1", true, definition("3", "2", "6")))
	f.pending["r1"] = 4

	publish := func(expected string, def string) *httptest.ResponseRecorder {
		return serveRules(f, admin, "POST", "/admin/reminder-rules/r1/versions",
			`{"expectedVersion":`+expected+`,"definition":`+def+`}`)
	}

	if rec := publish("2", definition("3", "2", "6")); rec.Code != http.StatusConflict || errCode(t, rec) != CodeVersionConflict {
		t.Fatalf("stale publish = %d %s", rec.Code, rec.Body.String())
	}
	if rec := publish("1", definition("null", "2", "6")); rec.Code != http.StatusUnprocessableEntity || errCode(t, rec) != CodeThresholdMissing {
		t.Fatalf("null threshold publish = %d %s", rec.Code, rec.Body.String())
	}
	rec := publish("1", definition("5", "2", "6"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("publish = %d %s", rec.Code, rec.Body.String())
	}
	var res PublishResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Version != 2 || res.CancelledPending != 4 {
		t.Fatalf("publish result = %+v", res)
	}

	f.pending["r1"] = 3
	rec = serveRules(f, admin, "POST", "/admin/reminder-rules/r1/disable", "")
	var dis DisableResult
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &dis) != nil || dis.CancelledPending != 3 || dis.Enabled {
		t.Fatalf("disable = %d %s", rec.Code, rec.Body.String())
	}
	if rec := serveRules(f, admin, "POST", "/admin/reminder-rules/nope/disable", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("disable unknown = %d", rec.Code)
	}
	if len(f.audit) != 3 {
		t.Fatalf("audit rows = %d, want create + publish + disable", len(f.audit))
	}
	if rec := serveRules(f, admin, "GET", "/admin/reminder-rules/r1", ""); rec.Code != http.StatusOK {
		t.Fatalf("get = %d", rec.Code)
	}
	if rec := serveRules(f, admin, "GET", "/admin/reminder-rules", ""); rec.Code != http.StatusOK {
		t.Fatalf("list = %d", rec.Code)
	}
}

func TestRulesWithoutDatabase(t *testing.T) {
	r := chi.NewRouter()
	(&RuleHandler{}).Routes(r)
	req := httptest.NewRequest("GET", "/admin/reminder-rules", nil)
	req = req.WithContext(auth.WithUser(req.Context(), &auth.User{ID: uuid.New(), IsAdmin: true}))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no db = %d", rec.Code)
	}
}
