package tutorials

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

type fakeRollback struct{ err error }

func (f *fakeRollback) Rollback(_ context.Context, id string, from int, _ string) (RollbackResult, error) {
	if f.err != nil {
		return RollbackResult{}, f.err
	}
	return RollbackResult{ID: id, NewVersion: 5, CopiedFromVersion: from, Status: Draft}, nil
}

func doRollback(f *fakeRollback, path, body string) *httptest.ResponseRecorder {
	r := chi.NewRouter()
	r.Post("/{slug}/{id}/rollback", (&RollbackHandler{Store: f}).rollback)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return w
}

func TestRollbackHandler(t *testing.T) {
	cases := []struct {
		name, path, body string
		err              error
		status           int
		contains         string
	}{
		{"ok", "/tutorials/tut_a/rollback", `{"versionId":2}`, nil, 200, `"newVersion":5`},
		{"unknown version", "/tutorials/tut_a/rollback", `{"versionId":9}`, ErrNotFound, 404, "not_found"},
		{"current version", "/tutorials/tut_a/rollback", `{"versionId":3}`, ErrRollbackNoop, 409, "rollback_noop"},
		{"bad body", "/tutorials/tut_a/rollback", `{}`, nil, 422, "validation_failed"},
		{"other slug", "/faqs/faq_a/rollback", `{"versionId":1}`, nil, 404, "not_found"},
	}
	for _, c := range cases {
		w := doRollback(&fakeRollback{err: c.err}, c.path, c.body)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.contains) {
			t.Errorf("%s: got %d %s", c.name, w.Code, w.Body.String())
		}
	}
	w := doRollback(&fakeRollback{}, "/tutorials/tut_a/rollback", `{"versionId":2}`)
	if !strings.Contains(w.Body.String(), `"status":"draft"`) || !strings.Contains(w.Body.String(), `"copiedFromVersion":2`) {
		t.Errorf("body: %s", w.Body.String())
	}
}
