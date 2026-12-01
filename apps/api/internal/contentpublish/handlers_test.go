package contentpublish

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

type fakeService struct {
	err     error
	gotNo   int
	gotSlug string
}

func (f *fakeService) Publish(_ context.Context, slug, id string, no int, _ string) (Result, error) {
	f.gotNo, f.gotSlug = no, slug
	return Result{Slug: slug, ID: id, VersionNo: 2, Status: "published"}, f.err
}

func (f *fakeService) Unpublish(_ context.Context, slug, id, _ string) (Result, error) {
	return Result{Slug: slug, ID: id, VersionNo: 2, Status: "draft"}, f.err
}

func (f *fakeService) Approve(_ context.Context, slug, id string, no int, _, _ string) (Result, error) {
	f.gotNo = no
	return Result{Slug: slug, ID: id, VersionNo: no, Status: "approved"}, f.err
}

func do(f *fakeService, path, body string) *httptest.ResponseRecorder {
	h := &Handler{Service: f}
	r := chi.NewRouter()
	r.Post("/{slug}/{id}/publish", h.publish)
	r.Post("/{slug}/{id}/unpublish", h.unpublish)
	r.Post("/{slug}/{id}/approve", h.approve)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return w
}

func TestHandlers(t *testing.T) {
	cases := []struct {
		name, path, body string
		err              error
		status           int
		contains         string
	}{
		{"publish ok", "/tutorials/tut_a/publish", `{"versionId":2}`, nil, 200, `"status":"published"`},
		{"publish latest", "/faqs/faq_a/publish", ``, nil, 200, `"slug":"faqs"`},
		{"approval missing", "/tutorials/tut_a/publish", `{}`, ErrApprovalRequired, 409, "approval_required"},
		{"invalid draft", "/tutorials/tut_a/publish", `{}`, ErrInvalid, 422, "validation_failed"},
		{"unknown document", "/tutorials/tut_a/publish", `{}`, ErrNotFound, 404, "not_found"},
		{"unknown collection", "/users/u1/publish", `{}`, nil, 404, "not_found"},
		{"bad body", "/tutorials/tut_a/publish", `{"versionId":-1}`, nil, 422, "validation_failed"},
		{"not json", "/tutorials/tut_a/publish", `nope`, nil, 422, "validation_failed"},
		{"unpublish ok", "/tutorials/tut_a/unpublish", ``, nil, 200, `"status":"draft"`},
		{"unpublish nothing live", "/tutorials/tut_a/unpublish", ``, ErrConflict, 409, "conflict"},
		{"approve ok", "/tutorials/tut_a/approve", `{"versionId":3}`, nil, 200, `"status":"approved"`},
	}
	for _, c := range cases {
		w := do(&fakeService{err: c.err}, c.path, c.body)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.contains) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
}

func TestPublishPassesVersion(t *testing.T) {
	f := &fakeService{}
	do(f, "/tutorials/tut_a/publish", `{"versionId":4}`)
	if f.gotNo != 4 || f.gotSlug != "tutorials" {
		t.Errorf("got %d %s", f.gotNo, f.gotSlug)
	}
}

func TestNoService(t *testing.T) {
	h := &Handler{}
	r := chi.NewRouter()
	r.Post("/{slug}/{id}/publish", h.publish)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/tutorials/tut_a/publish", strings.NewReader(`{}`)))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d", w.Code)
	}
}
