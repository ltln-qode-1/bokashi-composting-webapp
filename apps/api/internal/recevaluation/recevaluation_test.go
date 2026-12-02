package recevaluation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

type fakeStore struct {
	rows  []Row
	calls int
}

func (f *fakeStore) Evaluate(_ context.Context, _, _, _ string) ([]Row, error) {
	f.calls++
	return f.rows, nil
}

func serve(t *testing.T, st Store, user *auth.User, target string) *httptest.ResponseRecorder {
	t.Helper()
	r := chi.NewRouter()
	(&Handler{Store: st}).Routes(r)
	req := httptest.NewRequest(http.MethodGet, target, nil)
	if user != nil {
		req = req.WithContext(auth.WithUser(req.Context(), user))
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

const okURL = "/admin/recommendations/evaluation?from=2026-01-01&to=2026-01-31"

func TestFixtureRates(t *testing.T) {
	// REC-15: 10 treatment impressions, 2 clicks, 1 completion.
	st := &fakeStore{rows: []Row{Rates(Row{Arm: "treatment", Surface: "home", Impressions: 10, Clicks: 2, Completions: 1})}}
	rec := serve(t, st, &auth.User{ID: uuid.New(), IsAdmin: true}, okURL+"&surface=home")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var got Evaluation
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Arms) != 1 || *got.Arms[0].Ctr != 0.2 || *got.Arms[0].CompletionRate != 0.1 {
		t.Fatalf("unexpected body: %s", rec.Body)
	}
	if got.Surface == nil || *got.Surface != "home" {
		t.Fatalf("surface not echoed: %s", rec.Body)
	}
}

func TestZeroImpressionsGivesNullRates(t *testing.T) {
	r := Rates(Row{Arm: "holdout", Surface: "home"})
	if r.Ctr != nil || r.CompletionRate != nil {
		t.Fatal("want null rates when nothing was shown")
	}
}

func TestEmptyIsEmptyArray(t *testing.T) {
	rec := serve(t, &fakeStore{}, &auth.User{ID: uuid.New(), IsAdmin: true}, okURL)
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(rec.Body.Bytes(), &raw)
	if string(raw["arms"]) != "[]" || string(raw["surface"]) != "null" {
		t.Fatalf("unexpected body: %s", rec.Body)
	}
}

func TestRoleGuard(t *testing.T) {
	st := &fakeStore{}
	if rec := serve(t, st, &auth.User{ID: uuid.New()}, okURL); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin got %d", rec.Code)
	}
	if rec := serve(t, st, nil, okURL); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous got %d", rec.Code)
	}
	if st.calls != 0 {
		t.Fatal("store queried for a denied request")
	}
}

func TestRangeValidation(t *testing.T) {
	admin := &auth.User{ID: uuid.New(), IsAdmin: true}
	for _, target := range []string{
		"/admin/recommendations/evaluation",
		"/admin/recommendations/evaluation?from=2026-01-01",
		"/admin/recommendations/evaluation?from=2026-02-01&to=2026-01-01",
		"/admin/recommendations/evaluation?from=2020-01-01&to=2026-01-01",
		okURL + "&surface=" + string(make([]byte, 101)),
	} {
		if rec := serve(t, &fakeStore{}, admin, target); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d", target, rec.Code)
		}
	}
}
