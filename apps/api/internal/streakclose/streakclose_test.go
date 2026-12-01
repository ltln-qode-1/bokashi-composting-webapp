package streakclose

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

func TestLastClosableDay(t *testing.T) {
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	hcm := time.FixedZone("UTC+7", 7*3600)
	cases := []struct {
		name  string
		now   string
		grace time.Duration
		loc   *time.Location
		want  string
	}{
		{"no grace, just before midnight", "2026-03-10T23:59:59Z", 0, time.UTC, "2026-03-09"},
		{"no grace, at midnight D+1 closes D", "2026-03-11T00:00:00Z", 0, time.UTC, "2026-03-10"},
		{"grace holds the day open", "2026-03-11T02:00:00Z", 3 * time.Hour, time.UTC, "2026-03-09"},
		{"grace elapsed exactly", "2026-03-11T03:00:00Z", 3 * time.Hour, time.UTC, "2026-03-10"},
		{"grace longer than a day", "2026-03-11T12:00:00Z", 36 * time.Hour, time.UTC, "2026-03-08"},
		{"zone shifts the boundary", "2026-03-10T17:00:00Z", 0, hcm, "2026-03-10"},
		{"zone, before its midnight", "2026-03-10T16:59:59Z", 0, hcm, "2026-03-09"},
	}
	for _, c := range cases {
		got := LastClosableDay(at(c.now), c.grace, c.loc).Format(dayLayout)
		if got != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}

// A later run at the same instant, or an earlier one, yields the same or an
// earlier closable day: the marker the job writes can only move forward.
func TestLastClosableDayMonotonic(t *testing.T) {
	base := time.Date(2026, 3, 10, 0, 0, 0, 0, time.UTC)
	prev := LastClosableDay(base, 6*time.Hour, time.UTC)
	for h := 1; h <= 96; h++ {
		cur := LastClosableDay(base.Add(time.Duration(h)*time.Hour), 6*time.Hour, time.UTC)
		if cur.Before(prev) {
			t.Fatalf("hour %d: %s before %s", h, cur, prev)
		}
		if cur.Sub(prev) > 24*time.Hour {
			t.Fatalf("hour %d: skipped a day", h)
		}
		prev = cur
	}
	again := LastClosableDay(base.Add(96*time.Hour), 6*time.Hour, time.UTC)
	if !again.Equal(prev) {
		t.Fatalf("same instant gave %s then %s", prev, again)
	}
}

func TestOutageInputValidate(t *testing.T) {
	s := time.Date(2026, 3, 10, 1, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		in   OutageInput
		ok   bool
	}{
		{"valid", OutageInput{s, s.Add(time.Hour), "status page"}, true},
		{"ends equals starts", OutageInput{s, s, "x"}, false},
		{"ends before starts", OutageInput{s, s.Add(-time.Hour), "x"}, false},
		{"missing times", OutageInput{Source: "x"}, false},
		{"blank source", OutageInput{s, s.Add(time.Hour), "  "}, false},
		{"source too long", OutageInput{s, s.Add(time.Hour), strings.Repeat("a", maxSourceLen+1)}, false},
		{"too long a window", OutageInput{s, s.Add(maxOutage + time.Second), "x"}, false},
	}
	for _, c := range cases {
		if err := c.in.Validate(); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok=%v", c.name, err, c.ok)
		}
	}
}

func postOutage(h *Handler, u *auth.User, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/admin/gamification/outages", strings.NewReader(body))
	if u != nil {
		req = req.WithContext(auth.WithUser(req.Context(), u))
	}
	rec := httptest.NewRecorder()
	h.create(rec, req)
	return rec
}

// The store is never reached in these cases: each is refused before a write.
func TestCreateOutageAdminOnly(t *testing.T) {
	h := &Handler{Store: &Store{}}
	const valid = `{"startsAt":"2026-03-10T01:00:00Z","endsAt":"2026-03-10T02:00:00Z","source":"status page"}`
	const backwards = `{"startsAt":"2026-03-10T02:00:00Z","endsAt":"2026-03-10T01:00:00Z","source":"status page"}`

	if got := postOutage(h, nil, valid).Code; got != http.StatusForbidden {
		t.Errorf("anonymous: %d, want 403", got)
	}
	member := &auth.User{ID: uuid.New()}
	if got := postOutage(h, member, valid).Code; got != http.StatusForbidden {
		t.Errorf("non-admin: %d, want 403", got)
	}
	admin := &auth.User{ID: uuid.New(), IsAdmin: true}
	if got := postOutage(h, admin, backwards).Code; got != http.StatusBadRequest {
		t.Errorf("endsAt before startsAt: %d, want 400", got)
	}
	if got := postOutage(h, admin, `{"nope":1}`).Code; got != http.StatusBadRequest {
		t.Errorf("unknown field: %d, want 400", got)
	}
	if got := postOutage(&Handler{}, admin, valid).Code; got != http.StatusServiceUnavailable {
		t.Errorf("no database: %d, want 503", got)
	}
}

