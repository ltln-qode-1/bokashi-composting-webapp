package contentdelivery

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/faqs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
)

// fakeStore returns draft rows from the single-item lookups, as a store that
// forgot its published filter would; the handlers must still refuse them.
type fakeStore struct {
	tuts []tutorials.Version
	fs   []faqs.Version
}

func (f fakeStore) LatestBundle(_ context.Context, loc string) (StoredBundle, error) {
	if loc != "en" {
		return StoredBundle{}, ErrNotFound
	}
	return StoredBundle{Checksum: strings.Repeat("a", 64), Body: []byte(`{"tutorials":[],"faqs":[]}`)}, nil
}

func (f fakeStore) Tutorials(context.Context) ([]tutorials.Version, error) { return f.tuts, nil }

func (f fakeStore) Tutorial(_ context.Context, slug string) (tutorials.Version, error) {
	for _, v := range f.tuts {
		if v.TutorialID == slug {
			return v, nil
		}
	}
	return tutorials.Version{}, ErrNotFound
}

func (f fakeStore) FAQs(context.Context) ([]faqs.Version, error) { return f.fs, nil }

func (f fakeStore) FAQ(_ context.Context, slug string) (faqs.Version, error) {
	for _, v := range f.fs {
		if v.FAQID == slug {
			return v, nil
		}
	}
	return faqs.Version{}, ErrNotFound
}

func serve(t *testing.T, path string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	st := fakeStore{
		tuts: []tutorials.Version{
			{TutorialID: "tut_live", Status: tutorials.Published, Content: tutorials.Content{Title: "Live"}},
			{TutorialID: "tut_draft", Status: tutorials.Draft, Content: tutorials.Content{Title: "Secret"}},
		},
		fs: []faqs.Version{
			{FAQID: "faq_draft", Status: faqs.Draft, Content: faqs.Content{Title: "Secret"}},
		},
	}
	r := chi.NewRouter()
	(&Handler{Store: st}).Routes(r)
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestBundleETagAndConditional(t *testing.T) {
	rec := serve(t, "/content/bundle", nil)
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	etag := rec.Header().Get("ETag")
	if etag != `"`+strings.Repeat("a", 64)+`"` || rec.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("headers %v", rec.Header())
	}
	rec = serve(t, "/content/bundle", map[string]string{"If-None-Match": etag})
	if rec.Code != 304 || rec.Body.Len() != 0 {
		t.Fatalf("want empty 304, got %d %q", rec.Code, rec.Body.String())
	}
	if serve(t, "/content/bundle", map[string]string{"If-None-Match": `"other"`}).Code != 200 {
		t.Fatal("stale etag must get 200")
	}
}

func TestLocale(t *testing.T) {
	if c := serve(t, "/content/bundle?locale=xx", nil).Code; c != 400 {
		t.Fatalf("unknown locale: %d", c)
	}
	if c := serve(t, "/content/tutorials?locale=xx", nil).Code; c != 400 {
		t.Fatalf("unknown locale on list: %d", c)
	}
	if c := serve(t, "/content/bundle", nil).Code; c != 200 {
		t.Fatalf("default locale: %d", c)
	}
}

func TestDraftsNeverServed(t *testing.T) {
	missing := serve(t, "/content/tutorials/tut_nope", nil)
	draft := serve(t, "/content/tutorials/tut_draft", nil)
	if draft.Code != 404 || draft.Body.String() != missing.Body.String() {
		t.Fatalf("draft %d %q vs missing %d %q", draft.Code, draft.Body.String(), missing.Code, missing.Body.String())
	}
	if c := serve(t, "/content/faqs/faq_draft", nil).Code; c != 404 {
		t.Fatalf("draft faq: %d", c)
	}
	list := serve(t, "/content/tutorials", nil)
	if list.Code != 200 || strings.Contains(list.Body.String(), "Secret") || !strings.Contains(list.Body.String(), "Live") {
		t.Fatalf("list %d %s", list.Code, list.Body.String())
	}
	if body := serve(t, "/content/faqs", nil).Body.String(); strings.Contains(body, "Secret") {
		t.Fatalf("faq list leaked: %s", body)
	}
}
