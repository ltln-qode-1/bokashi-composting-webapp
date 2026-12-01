package gamification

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

type auditEntry struct{ actor, action, outcome string }

// fakeAdminStore records calls; writes succeed unless failWith is set.
type fakeAdminStore struct {
	audit    []auditEntry
	writes   int
	failWith error
	dedup    bool
}

func (f *fakeAdminStore) ListRules(context.Context, int) ([]RuleSummary, error) {
	return []RuleSummary{}, nil
}

func (f *fakeAdminStore) GetRule(context.Context, uuid.UUID) (RuleDetail, error) {
	return RuleDetail{}, f.failWith
}

func (f *fakeAdminStore) write() (RuleDetail, error) {
	if f.failWith != nil {
		return RuleDetail{}, f.failWith
	}
	f.writes++
	return RuleDetail{Versions: []VersionItem{}}, nil
}

func (f *fakeAdminStore) CreateRule(context.Context, string, Rule) (RuleDetail, error) {
	return f.write()
}

func (f *fakeAdminStore) ReplaceDraft(context.Context, string, uuid.UUID, Rule) (RuleDetail, error) {
	return f.write()
}

func (f *fakeAdminStore) Publish(context.Context, string, uuid.UUID) (RuleDetail, error) {
	return f.write()
}

func (f *fakeAdminStore) Rollback(context.Context, string, uuid.UUID, int) (RuleDetail, error) {
	return f.write()
}

func (f *fakeAdminStore) Delete(context.Context, string, uuid.UUID) error {
	_, err := f.write()
	return err
}

func (f *fakeAdminStore) EnqueueReplay(context.Context, string, uuid.UUID, ReplayRequest) (ReplayRun, error) {
	f.writes++
	return ReplayRun{Deduplicated: f.dedup}, f.failWith
}

func (f *fakeAdminStore) GetReplay(context.Context, uuid.UUID) (ReplayRun, error) {
	return ReplayRun{Status: ReplayRunning}, f.failWith
}

func (f *fakeAdminStore) Audit(_ context.Context, actor, action, _, outcome string, _ map[string]any) error {
	f.audit = append(f.audit, auditEntry{actor, action, outcome})
	return nil
}

func serveAdmin(f *fakeAdminStore, as *auth.User, method, target, body string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if as != nil {
				req = req.WithContext(auth.WithUser(req.Context(), as))
			}
			next.ServeHTTP(w, req)
		})
	})
	(&RuleAdminHandler{Store: f}).Routes(r)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
	return rec
}

const validBody = `{"body":{"id":"first-step","version":1,"dsl":"1","kind":"badge","event":"step_complete",` +
	`"condition":{"type":"count","metric":"count","min":3},"reward":{"type":"badge","badgeId":"b1"},"repeatability":"once"}}`

var (
	adminUser  = &auth.User{ID: uuid.New(), IsAdmin: true}
	normalUser = &auth.User{ID: uuid.New()}
	someRule   = "/admin/gamification/rules/" + uuid.NewString()
)

func TestRulesAdminRoutesRequireAdmin(t *testing.T) {
	cases := []struct{ method, path string }{
		{http.MethodGet, "/admin/gamification/rules"},
		{http.MethodPost, "/admin/gamification/rules"},
		{http.MethodGet, someRule},
		{http.MethodPut, someRule + "/draft"},
		{http.MethodPost, someRule + "/publish"},
		{http.MethodPost, someRule + "/rollback"},
		{http.MethodDelete, someRule},
		{http.MethodPost, someRule + "/replay"},
		{http.MethodGet, "/admin/gamification/replays/" + uuid.NewString()},
	}
	for _, c := range cases {
		f := &fakeAdminStore{}
		if rec := serveAdmin(f, normalUser, c.method, c.path, validBody); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s as non-admin = %d, want 403", c.method, c.path, rec.Code)
		}
		if rec := serveAdmin(f, nil, c.method, c.path, validBody); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s anonymous = %d, want 401", c.method, c.path, rec.Code)
		}
		if f.writes != 0 {
			t.Errorf("%s %s reached the store as non-admin", c.method, c.path)
		}
	}
}

func TestRulesAdminDeniedWriteIsAudited(t *testing.T) {
	f := &fakeAdminStore{}
	serveAdmin(f, normalUser, http.MethodDelete, someRule, "")
	if len(f.audit) != 1 || f.audit[0].outcome != OutcomeDenied || f.audit[0].action != ActionDelete {
		t.Fatalf("audit = %+v", f.audit)
	}
}

func TestRulesAdminInvalidBodyIs422WithPathAndErrorAudit(t *testing.T) {
	f := &fakeAdminStore{}
	bad := strings.Replace(validBody, `"min":3`, `"min":0`, 1)
	rec := serveAdmin(f, adminUser, http.MethodPost, "/admin/gamification/rules", bad)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
	var out struct {
		Error   string   `json:"error"`
		Details []Detail `json:"details"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || len(out.Details) == 0 || out.Details[0].Path != "body.condition" {
		t.Fatalf("body = %s", rec.Body)
	}
	if f.writes != 0 {
		t.Fatal("invalid rule reached the store")
	}
	if len(f.audit) != 1 || f.audit[0].outcome != OutcomeError || f.audit[0].action != ActionCreate {
		t.Fatalf("audit = %+v", f.audit)
	}
}

func TestRulesAdminUnknownFieldIs422(t *testing.T) {
	f := &fakeAdminStore{}
	body := strings.Replace(validBody, `"dsl":"1"`, `"dsl":"1","extra":true`, 1)
	if rec := serveAdmin(f, adminUser, http.MethodPost, "/admin/gamification/rules", body); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422", rec.Code)
	}
}

func TestRulesAdminHappyPathsAndNotFound(t *testing.T) {
	f := &fakeAdminStore{}
	if rec := serveAdmin(f, adminUser, http.MethodPost, "/admin/gamification/rules", validBody); rec.Code != http.StatusCreated {
		t.Fatalf("create = %d", rec.Code)
	}
	if rec := serveAdmin(f, adminUser, http.MethodPut, someRule+"/draft", validBody); rec.Code != http.StatusOK {
		t.Fatalf("replace draft = %d", rec.Code)
	}
	if rec := serveAdmin(f, adminUser, http.MethodPost, someRule+"/publish", ""); rec.Code != http.StatusOK {
		t.Fatalf("publish = %d", rec.Code)
	}
	if rec := serveAdmin(f, adminUser, http.MethodPost, someRule+"/rollback", `{"toVersion":1}`); rec.Code != http.StatusOK {
		t.Fatalf("rollback = %d", rec.Code)
	}
	if rec := serveAdmin(f, adminUser, http.MethodPost, someRule+"/rollback", `{"toVersion":0}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("rollback toVersion 0 = %d, want 400", rec.Code)
	}
	if rec := serveAdmin(f, adminUser, http.MethodDelete, someRule, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d", rec.Code)
	}
	if rec := serveAdmin(f, adminUser, http.MethodGet, "/admin/gamification/rules/not-a-uuid", ""); rec.Code != http.StatusNotFound {
		t.Fatalf("bad id = %d, want 404", rec.Code)
	}
	f.failWith = &CodedError{Status: http.StatusNotFound, Code: CodeRuleNotFound}
	if rec := serveAdmin(f, adminUser, http.MethodDelete, someRule, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("delete unknown = %d, want 404", rec.Code)
	}
	last := f.audit[len(f.audit)-1]
	if last.outcome != OutcomeError || last.action != ActionDelete {
		t.Fatalf("last audit = %+v", last)
	}
}

const replayBody = `{"from":"2026-01-01T00:00:00Z","to":"2026-02-01T00:00:00Z"`

func TestReplayEnqueue(t *testing.T) {
	f := &fakeAdminStore{}
	if rec := serveAdmin(f, adminUser, http.MethodPost, someRule+"/replay", replayBody+`,"dry":true}`); rec.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(rec.Body.String(), "DRY_RUN_NOT_IN_MVP") || f.writes != 0 {
		t.Fatalf("dry=true = %d %s, writes %d", rec.Code, rec.Body.String(), f.writes)
	}
	if len(f.audit) != 1 || f.audit[0].outcome != OutcomeError {
		t.Fatalf("dry refusal must be audited as error: %+v", f.audit)
	}
	if rec := serveAdmin(f, adminUser, http.MethodPost, someRule+"/replay", replayBody+`,"dry":false}`); rec.Code != http.StatusAccepted {
		t.Fatalf("dry=false = %d, want 202", rec.Code)
	}
	f.dedup = true
	rec := serveAdmin(f, adminUser, http.MethodPost, someRule+"/replay", replayBody+`}`)
	var got ReplayRun
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || !got.Deduplicated {
		t.Fatalf("repeat = %d %s, want 200 with deduplicated", rec.Code, rec.Body.String())
	}
	for _, bad := range []string{`{}`, `{"from":"2026-02-01T00:00:00Z","to":"2026-01-01T00:00:00Z"}`, replayBody + `,"x":1}`} {
		if rec := serveAdmin(f, adminUser, http.MethodPost, someRule+"/replay", bad); rec.Code != http.StatusBadRequest {
			t.Errorf("body %s = %d, want 400", bad, rec.Code)
		}
	}
}

func TestReplayProgress(t *testing.T) {
	cases := []struct {
		s      ReplayStats
		status string
		want   float64
	}{
		{ReplayStats{}, ReplayQueued, 0},
		{ReplayStats{TotalEvents: 3000, EventsProcessed: 1000}, ReplayRunning, 33.33},
		{ReplayStats{TotalEvents: 10, EventsProcessed: 10}, ReplayRunning, 99.99},
		{ReplayStats{}, ReplayDone, 100},
	}
	for _, c := range cases {
		if got := c.s.Progress(c.status); got != c.want {
			t.Errorf("%+v %s = %v, want %v", c.s, c.status, got, c.want)
		}
	}
}
