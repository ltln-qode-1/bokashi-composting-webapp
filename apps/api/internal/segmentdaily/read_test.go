package segmentdaily

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

type fakeGate struct {
	decision string
	err      error
}

func (f fakeGate) GetConsentCurrentDecision(context.Context, store.GetConsentCurrentDecisionParams) (string, error) {
	return f.decision, f.err
}

type fakeRow struct{ seg string }

func (f fakeRow) Scan(dest ...any) error {
	*(dest[0].(*string)) = f.seg
	return nil
}

type fakeDB struct{}

func (fakeDB) QueryRow(context.Context, string, ...any) pgx.Row { return fakeRow{seg: "engaged"} }

func TestReaderFailsClosed(t *testing.T) {
	cases := []struct {
		name   string
		gate   fakeGate
		want   bool
		reason string
	}{
		{"granted", fakeGate{decision: "granted"}, true, ReasonOK},
		{"withdrawn with stale row", fakeGate{decision: "withdrawn"}, false, ReasonNoSegmentationConsent},
		{"no record", fakeGate{err: pgx.ErrNoRows}, false, ReasonNoSegmentationConsent},
		{"read error", fakeGate{err: errors.New("db down")}, false, ReasonNoSegmentationConsent},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			seg, reason := Reader{DB: fakeDB{}, Gate: c.gate}.Read(context.Background(), "u")
			if (seg != nil) != c.want || reason != c.reason {
				t.Fatalf("Read = %v, %q; want segment=%v reason=%q", seg, reason, c.want, c.reason)
			}
			if c.want && *seg != "engaged" {
				t.Fatalf("segment = %q", *seg)
			}
		})
	}
}

func TestInternalHandler(t *testing.T) {
	const bearer = "Bearer "
	svc := strings.Repeat("t", 12)
	h := &internalHandler{
		reader: &Reader{DB: fakeDB{}, Gate: fakeGate{decision: "withdrawn"}},
		token:  svc,
	}
	r := chi.NewRouter()
	r.Get("/internal/segments/{userId}", h.get)
	do := func(path, auth string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}
	if rec := do("/internal/segments/u1", ""); rec.Code != 401 || strings.Contains(rec.Body.String(), "segment\":\"") {
		t.Fatalf("no token: %d %s", rec.Code, rec.Body)
	}
	if rec := do("/internal/segments/u1", "Bearer learner-session"); rec.Code != 401 {
		t.Fatalf("wrong token: %d", rec.Code)
	}
	if rec := do("/internal/segments/"+strings.Repeat("x", 201), bearer+svc); rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), "invalid_user_id") {
		t.Fatalf("long id: %d %s", rec.Code, rec.Body)
	}
	rec := do("/internal/segments/u1", bearer+svc)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"segment":null`) ||
		!strings.Contains(rec.Body.String(), ReasonNoSegmentationConsent) {
		t.Fatalf("withdrawn: %d %s", rec.Code, rec.Body)
	}
	h.token = ""
	if rec := do("/internal/segments/u1", "Bearer "); rec.Code != 401 {
		t.Fatalf("unset token must refuse: %d", rec.Code)
	}
}
