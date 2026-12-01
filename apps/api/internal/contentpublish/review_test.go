package contentpublish

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

type fakeReviewer struct {
	err        error
	gotMatch   string
	gotNo      int
	gotBody    string
	gotActor   string
}

func (f *fakeReviewer) Submit(_ context.Context, slug, id string, no int, ifMatch, actor string) (Result, error) {
	f.gotMatch, f.gotNo, f.gotActor = ifMatch, no, actor
	return Result{Slug: slug, ID: id, VersionNo: 1, Status: "in_review", ContentHash: "abc"}, f.err
}

func (f *fakeReviewer) Withdraw(_ context.Context, slug, id string, no int, ifMatch, _ string) (Result, error) {
	f.gotMatch, f.gotNo = ifMatch, no
	return Result{Slug: slug, ID: id, VersionNo: 1, Status: "draft"}, f.err
}

func (f *fakeReviewer) EditDraft(_ context.Context, slug, id string, no int, ifMatch string, body []byte, _ string) (Result, error) {
	f.gotMatch, f.gotNo, f.gotBody = ifMatch, no, string(body)
	return Result{Slug: slug, ID: id, VersionNo: 1, Status: "draft", ContentHash: "def"}, f.err
}

func doReview(f *fakeReviewer, method, path, body, match string) *httptest.ResponseRecorder {
	h := &Handler{Service: &fakeService{}, Reviewer: f}
	r := chi.NewRouter()
	r.Post("/{slug}/{id}/submit", h.submit)
	r.Post("/{slug}/{id}/withdraw", h.withdraw)
	r.Put("/{slug}/{id}/draft", h.editDraft)
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if match != "" {
		req.Header.Set("If-Match", match)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestReviewHandlers(t *testing.T) {
	cases := []struct {
		name, method, path, body string
		err                      error
		status                   int
		contains                 string
	}{
		{"submit ok", "POST", "/tutorials/tut_a/submit", ``, nil, 200, `"status":"in_review"`},
		{"submit returns hash", "POST", "/faqs/faq_a/submit", `{"versionId":2}`, nil, 200, `"contentHash":"abc"`},
		{"submit stale", "POST", "/tutorials/tut_a/submit", ``, ErrStaleDraft, 409, "stale_draft"},
		{"submit not a draft", "POST", "/tutorials/tut_a/submit", ``, ErrWrongState, 409, "invalid_state"},
		{"submit invalid", "POST", "/tutorials/tut_a/submit", ``, ErrInvalid, 422, "validation_failed"},
		{"submit unknown collection", "POST", "/users/u1/submit", ``, nil, 404, "not_found"},
		{"withdraw ok", "POST", "/tutorials/tut_a/withdraw", ``, nil, 200, `"status":"draft"`},
		{"withdraw not in review", "POST", "/tutorials/tut_a/withdraw", ``, ErrWrongState, 409, "invalid_state"},
		{"edit ok", "PUT", "/tutorials/tut_a/draft", `{"title":"x"}`, nil, 200, `"contentHash":"def"`},
		{"edit stale", "PUT", "/tutorials/tut_a/draft", `{"title":"x"}`, ErrStaleDraft, 409, "stale_draft"},
		{"edit bad version", "PUT", "/tutorials/tut_a/draft?versionId=zero", `{}`, nil, 422, "validation_failed"},
	}
	for _, c := range cases {
		w := doReview(&fakeReviewer{err: c.err}, c.method, c.path, c.body, "")
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.contains) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
}

func TestIfMatchIsPassedOn(t *testing.T) {
	for _, header := range []string{`"abc"`, `W/"abc"`, `abc`} {
		f := &fakeReviewer{}
		doReview(f, "POST", "/tutorials/tut_a/submit", ``, header)
		if f.gotMatch != "abc" {
			t.Errorf("If-Match %s became %q", header, f.gotMatch)
		}
	}
	f := &fakeReviewer{}
	doReview(f, "PUT", "/tutorials/tut_a/draft?versionId=3", `{"title":"x"}`, "")
	if f.gotNo != 3 || f.gotMatch != "" || f.gotBody != `{"title":"x"}` {
		t.Errorf("got %d %q %q", f.gotNo, f.gotMatch, f.gotBody)
	}
}

func TestApproveErrors(t *testing.T) {
	cases := []struct {
		err      error
		status   int
		contains string
	}{
		{ErrSelfApproval, 409, "self_approval"},
		{ErrStaleDraft, 409, "stale_draft"},
		{ErrWrongState, 409, "invalid_state"},
	}
	for _, c := range cases {
		w := do(&fakeService{err: c.err}, "/tutorials/tut_a/approve", `{}`)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.contains) {
			t.Errorf("%v: %d %s", c.err, w.Code, w.Body)
		}
	}
}

func TestNoReviewer(t *testing.T) {
	h := &Handler{Service: &fakeService{}}
	r := chi.NewRouter()
	r.Post("/{slug}/{id}/submit", h.submit)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/tutorials/tut_a/submit", strings.NewReader(`{}`)))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d", w.Code)
	}
}

func TestSelfApprovalAllowed(t *testing.T) {
	cases := map[string]bool{"": false, "yes": false, "true": false, "no": true, "FALSE": true, "0": true, "off": true}
	for v, want := range cases {
		t.Setenv("CONTENT_FOUR_EYES", v)
		if got := SelfApprovalAllowed(); got != want {
			t.Errorf("CONTENT_FOUR_EYES=%q: %v, want %v", v, got, want)
		}
	}
}
