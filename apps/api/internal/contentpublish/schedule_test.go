package contentpublish

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

type fakeScheduler struct {
	err error
	got ScheduleRequest
}

func (f *fakeScheduler) Schedule(_ context.Context, slug, id string, req ScheduleRequest, _ string) (ScheduleResult, error) {
	f.got = req
	return ScheduleResult{ID: 7, Slug: slug, ContentID: id, Action: req.Action, At: req.At, Status: "pending"}, f.err
}

func (f *fakeScheduler) CancelSchedule(_ context.Context, slug, id, action, _ string) (ScheduleResult, error) {
	return ScheduleResult{ID: 7, Slug: slug, ContentID: id, Action: action, Status: "cancelled"}, f.err
}

func doSchedule(f *fakeScheduler, method, path, body string) *httptest.ResponseRecorder {
	h := &Handler{Service: &fakeService{}, Scheduler: f}
	r := chi.NewRouter()
	r.Post("/{slug}/{id}/schedule", h.schedule)
	r.Delete("/{slug}/{id}/schedule", h.cancelSchedule)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestScheduleHandlers(t *testing.T) {
	cases := []struct {
		name, method, path, body string
		err                      error
		status                   int
		contains                 string
	}{
		{"schedule ok", "POST", "/tutorials/tut_a/schedule", `{"action":"publish","at":"2030-01-02T03:04:05Z"}`, nil, 201, `"scheduleId":7`},
		{"unpublish ok", "POST", "/faqs/faq_a/schedule", `{"action":"unpublish","at":"2030-01-02T03:04:05Z"}`, nil, 201, `"action":"unpublish"`},
		{"in past", "POST", "/tutorials/tut_a/schedule", `{"action":"publish","at":"2001-01-02T03:04:05Z"}`, ErrScheduleInPast, 409, "schedule_in_past"},
		{"conflict", "POST", "/tutorials/tut_a/schedule", `{"action":"publish","at":"2030-01-02T03:04:05Z"}`, ErrScheduleConflict, 409, "schedule_conflict"},
		{"bad action", "POST", "/tutorials/tut_a/schedule", `{"action":"approve","at":"2030-01-02T03:04:05Z"}`, nil, 422, "validation_failed"},
		{"missing at", "POST", "/tutorials/tut_a/schedule", `{"action":"publish"}`, nil, 422, "validation_failed"},
		{"bad at", "POST", "/tutorials/tut_a/schedule", `{"action":"publish","at":"tomorrow"}`, nil, 422, "validation_failed"},
		{"unknown collection", "POST", "/users/u1/schedule", `{"action":"publish","at":"2030-01-02T03:04:05Z"}`, nil, 404, "not_found"},
		{"cancel ok", "DELETE", "/tutorials/tut_a/schedule?action=publish", ``, nil, 200, `"status":"cancelled"`},
		{"cancel none pending", "DELETE", "/tutorials/tut_a/schedule?action=publish", ``, ErrNotFound, 404, "not_found"},
		{"cancel bad action", "DELETE", "/tutorials/tut_a/schedule", ``, nil, 422, "validation_failed"},
	}
	for _, c := range cases {
		w := doSchedule(&fakeScheduler{err: c.err}, c.method, c.path, c.body)
		if w.Code != c.status || !strings.Contains(w.Body.String(), c.contains) {
			t.Errorf("%s: %d %s", c.name, w.Code, w.Body)
		}
	}
}

func TestSchedulePassesFields(t *testing.T) {
	f := &fakeScheduler{}
	doSchedule(f, "POST", "/tutorials/tut_a/schedule", `{"action":"publish","at":"2030-01-02T05:04:05+02:00","versionId":3,"replaceScheduleId":9}`)
	want := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	if !f.got.At.Equal(want) || f.got.At.Location() != time.UTC || f.got.VersionNo != 3 || f.got.ReplaceID != 9 {
		t.Errorf("got %+v", f.got)
	}
}

func TestScheduleNeedsScheduler(t *testing.T) {
	h := &Handler{Service: &fakeService{}}
	r := chi.NewRouter()
	r.Post("/{slug}/{id}/schedule", h.schedule)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/tutorials/tut_a/schedule", strings.NewReader(`{}`)))
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status %d", w.Code)
	}
}
