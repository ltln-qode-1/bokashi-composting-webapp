package consent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// fakeObjections keeps one objection and counts queued jobs like the Postgres repo.
type fakeObjections struct {
	have *Objection
	jobs int
}

func (f *fakeObjections) Create(_ context.Context, _, _ string) (Objection, bool, error) {
	if f.have != nil {
		return *f.have, false, nil
	}
	now := time.Now()
	f.have = &Objection{ObjectedAt: now, SuppressedFrom: now}
	f.jobs++
	return *f.have, true, nil
}

func (f *fakeObjections) Lift(context.Context, string) (bool, error) {
	had := f.have != nil
	f.have = nil
	return had, nil
}

func newObjectionEnv() (*fakeObjections, http.Handler) {
	f := &fakeObjections{}
	h := &Handler{Objections: f, PolicyVersion: "v2", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-Anon") == "" {
				req = req.WithContext(auth.WithUser(req.Context(), user))
			}
			next.ServeHTTP(w, req)
		})
	})
	r.With(auth.RequireUser).Post("/me/objections", h.createObjection)
	r.With(auth.RequireUser).Delete("/me/objections", h.liftObjection)
	return f, r
}

func doObjection(h http.Handler, method, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/me/objections", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestObjectionRequiresUser(t *testing.T) {
	_, h := newObjectionEnv()
	for _, m := range []string{http.MethodPost, http.MethodDelete} {
		req := httptest.NewRequest(m, "/me/objections", nil)
		req.Header.Set("X-Anon", "1")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s status = %d, want 401", m, rec.Code)
		}
	}
}

func TestObjectionCreateRepeatAndLift(t *testing.T) {
	f, h := newObjectionEnv()

	rec := doObjection(h, http.MethodPost, ``)
	var got ObjectionResponse
	if rec.Code != http.StatusCreated {
		t.Fatalf("first POST status = %d, body %s", rec.Code, rec.Body)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || !got.Created || got.SuppressedFrom == "" {
		t.Fatalf("first POST = %+v err=%v", got, err)
	}

	rec = doObjection(h, http.MethodPost, `{"source":"settings"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("repeat POST status = %d, want 200", rec.Code)
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Created {
		t.Fatalf("repeat POST = %+v err=%v; want created false", got, err)
	}
	if f.jobs != 1 {
		t.Fatalf("jobs queued = %d, want 1", f.jobs)
	}

	rec = doObjection(h, http.MethodDelete, "")
	var lift LiftResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &lift); err != nil || rec.Code != http.StatusOK || !lift.Lifted {
		t.Fatalf("DELETE = %d %s", rec.Code, rec.Body)
	}
	rec = doObjection(h, http.MethodDelete, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &lift); err != nil || lift.Lifted {
		t.Fatalf("repeat DELETE = %s; want lifted false", rec.Body)
	}
}

func TestObjectionRejectsBadBody(t *testing.T) {
	_, h := newObjectionEnv()
	for _, body := range []string{`{"source":"carrier-pigeon"}`, `{"nope":1}`, `not json`} {
		if rec := doObjection(h, http.MethodPost, body); rec.Code != http.StatusBadRequest {
			t.Errorf("body %q status = %d, want 400", body, rec.Code)
		}
	}
}

// TestPgObjectionRepoPostgres needs a migrated database (make migrate) and is
// skipped when DATABASE_URL is unset.
func TestPgObjectionRepoPostgres(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set; skipping Postgres integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	q := store.New(pool)
	repo := NewPgObjectionRepo(pool, q)

	user := "objection-test-" + uuid.NewString()
	t.Cleanup(func() {
		c := context.Background()
		_, _ = pool.Exec(c, "DELETE FROM marketing_objection WHERE user_id = $1", user)
		_, _ = pool.Exec(c, "DELETE FROM consent_side_effect_job WHERE user_id = $1", user)
	})
	jobs := func() int {
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM consent_side_effect_job WHERE user_id = $1", user).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	o, created, err := repo.Create(ctx, user, "api")
	if err != nil || !created || o.SuppressedFrom.IsZero() || jobs() != 1 {
		t.Fatalf("create: %+v created=%v jobs=%d err=%v", o, created, jobs(), err)
	}
	again, created, err := repo.Create(ctx, user, "api")
	if err != nil || created || !again.SuppressedFrom.Equal(o.SuppressedFrom) || jobs() != 1 {
		t.Fatalf("repeat: %+v created=%v jobs=%d err=%v", again, created, jobs(), err)
	}

	lifted, err := repo.Lift(ctx, user)
	if err != nil || !lifted {
		t.Fatalf("lift = %v, %v", lifted, err)
	}
	allowed, err := Allowed(ctx, q, user, "marketing_push")
	if err != nil || allowed {
		t.Fatalf("Allowed after lift = %v, %v; lifting must not grant consent", allowed, err)
	}
}
