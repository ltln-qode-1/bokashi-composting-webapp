package consent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

// fakeRepo applies Plan like the Postgres repo and counts audit rows.
type fakeRepo struct {
	current map[string]Entry
	events  []Change
}

func (f *fakeRepo) List(context.Context, string) ([]Entry, error) {
	out := []Entry{}
	for _, p := range Purposes {
		if e, ok := f.current[p]; ok {
			out = append(out, e)
		}
	}
	return out, nil
}

func (f *fakeRepo) Apply(ctx context.Context, _, _, policy string, desired map[string]string) (int, error) {
	cur, _ := f.List(ctx, "")
	changes := Plan(cur, desired, policy)
	for _, c := range changes {
		f.events = append(f.events, c)
		f.current[c.Purpose] = Entry{Purpose: c.Purpose, Decision: c.Decision, PolicyVersion: policy, UpdatedAt: time.Now()}
	}
	return len(changes), nil
}

var user = &auth.User{ID: uuid.New(), Email: "u@example.com"}

type env struct {
	repo *fakeRepo
	h    http.Handler
}

func newEnv() *env {
	e := &env{repo: &fakeRepo{current: map[string]Entry{}}}
	h := &Handler{Repo: e.repo, PolicyVersion: "v2", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-Anon") == "" {
				req = req.WithContext(auth.WithUser(req.Context(), user))
			}
			next.ServeHTTP(w, req)
		})
	})
	r.With(auth.RequireUser).Get("/me/consent", h.get)
	r.With(auth.RequireUser).Put("/me/consent", h.put)
	e.h = r
	return e
}

func (e *env) do(method, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/me/consent", strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) State {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var st State
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestRequiresUser(t *testing.T) {
	e := newEnv()
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		req := httptest.NewRequest(m, "/me/consent", strings.NewReader(`{}`))
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s status = %d, want 401", m, rec.Code)
		}
	}
}

func TestGetEmptyThenAcceptAll(t *testing.T) {
	e := newEnv()
	st := decode(t, e.do(http.MethodGet, ""))
	if st.PolicyVersion != "v2" || len(st.Consents) != 0 {
		t.Fatalf("empty state = %+v", st)
	}
	st = decode(t, e.do(http.MethodPut, `{"policyVersion":"v2","acceptAll":true}`))
	if len(st.Consents) != len(Purposes) {
		t.Fatalf("consents = %+v", st.Consents)
	}
	for _, c := range st.Consents {
		if c.Decision != Granted || c.PolicyVersion != "v2" {
			t.Errorf("consent = %+v", c)
		}
	}
	if len(e.repo.events) != len(Purposes) {
		t.Errorf("audit rows = %d, want %d", len(e.repo.events), len(Purposes))
	}
}

func TestRejectAllInOneCall(t *testing.T) {
	e := newEnv()
	st := decode(t, e.do(http.MethodPut, `{"policyVersion":"v2","rejectAll":true,"source":"banner"}`))
	for _, c := range st.Consents {
		if c.Decision != Rejected {
			t.Errorf("consent = %+v", c)
		}
	}
}

func TestRepeatPutIsNoop(t *testing.T) {
	e := newEnv()
	body := `{"policyVersion":"v2","acceptAll":true}`
	decode(t, e.do(http.MethodPut, body))
	before := len(e.repo.events)
	decode(t, e.do(http.MethodPut, body))
	if len(e.repo.events) != before {
		t.Errorf("repeat PUT wrote %d rows", len(e.repo.events)-before)
	}
}

func TestPerNameWritesOnlyChanged(t *testing.T) {
	e := newEnv()
	decode(t, e.do(http.MethodPut, `{"policyVersion":"v2","acceptAll":true}`))
	before := len(e.repo.events)
	st := decode(t, e.do(http.MethodPut, `{"policyVersion":"v2","decisions":{"analytics":"granted","marketing_push":"withdrawn"}}`))
	if got := len(e.repo.events) - before; got != 1 {
		t.Fatalf("new audit rows = %d, want 1", got)
	}
	for _, c := range st.Consents {
		want := Granted
		if c.Purpose == "marketing_push" {
			want = Withdrawn
		}
		if c.Decision != want {
			t.Errorf("%s = %s, want %s", c.Purpose, c.Decision, want)
		}
	}
}

func TestPolicyVersionMismatch(t *testing.T) {
	e := newEnv()
	rec := e.do(http.MethodPut, `{"policyVersion":"v1","acceptAll":true}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "policy_version_mismatch") {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if len(e.repo.events) != 0 {
		t.Error("mismatch must not write")
	}
}

func TestInvalidBodies(t *testing.T) {
	e := newEnv()
	for name, body := range map[string]string{
		"not json":        `nope`,
		"no policy":       `{"acceptAll":true}`,
		"no mode":         `{"policyVersion":"v2"}`,
		"two modes":       `{"policyVersion":"v2","acceptAll":true,"rejectAll":true}`,
		"unknown purpose": `{"policyVersion":"v2","decisions":{"ads":"granted"}}`,
		"bad decision":    `{"policyVersion":"v2","decisions":{"analytics":"maybe"}}`,
		"bad source":      `{"policyVersion":"v2","acceptAll":true,"source":"email"}`,
		"unknown field":   `{"policyVersion":"v2","acceptAll":true,"x":1}`,
	} {
		if rec := e.do(http.MethodPut, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rec.Code)
		}
	}
}

func TestNoDatabase(t *testing.T) {
	h := &Handler{Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			next.ServeHTTP(w, req.WithContext(auth.WithUser(req.Context(), user)))
		})
	})
	r.Get("/me/consent", h.get)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/me/consent", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", rec.Code)
	}
}

func TestPlanRecordsNewPolicyVersion(t *testing.T) {
	cur := []Entry{{Purpose: "analytics", Decision: Granted, PolicyVersion: "v1"}}
	got := Plan(cur, map[string]string{"analytics": Granted}, "v2")
	if len(got) != 1 {
		t.Fatalf("plan = %+v, want the re-consent under v2 recorded", got)
	}
}
