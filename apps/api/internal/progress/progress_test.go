package progress

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

type fakeStore struct {
	disabled bool
	progress map[string]store.UpsertProgressRow
	days     map[time.Time]bool
	badges   map[string]time.Time
}

func newFake() *fakeStore {
	return &fakeStore{
		progress: map[string]store.UpsertProgressRow{},
		days:     map[time.Time]bool{},
		badges:   map[string]time.Time{},
	}
}

func (f *fakeStore) IsUserDisabled(context.Context, uuid.UUID) (bool, error) {
	return f.disabled, nil
}

func (f *fakeStore) ListProgress(context.Context, uuid.NullUUID) ([]store.ListProgressRow, error) {
	out := []store.ListProgressRow{}
	for _, r := range f.progress {
		out = append(out, store.ListProgressRow(r))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Item < out[j].Item })
	return out, nil
}

func (f *fakeStore) UpsertProgress(_ context.Context, a store.UpsertProgressParams) (store.UpsertProgressRow, error) {
	row, ok := f.progress[a.Item]
	if !ok {
		row = store.UpsertProgressRow{Item: a.Item}
	}
	if a.SubstepsDone > row.SubstepsDone {
		row.SubstepsDone = a.SubstepsDone
	}
	if a.Completed && !row.CompletedAt.Valid {
		row.CompletedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
	}
	f.progress[a.Item] = row
	return row, nil
}

func (f *fakeStore) InsertCheckin(_ context.Context, a store.InsertCheckinParams) (int64, error) {
	if f.days[a.Day.Time] {
		return 0, nil
	}
	f.days[a.Day.Time] = true
	return 1, nil
}

func (f *fakeStore) ListCheckinDays(context.Context, uuid.NullUUID) ([]pgtype.Date, error) {
	out := []pgtype.Date{}
	for d := range f.days {
		out = append(out, pgtype.Date{Time: d, Valid: true})
	}
	return out, nil
}

func (f *fakeStore) InsertBadge(_ context.Context, a store.InsertBadgeParams) (int64, error) {
	if _, ok := f.badges[a.Badge]; ok {
		return 0, nil
	}
	f.badges[a.Badge] = time.Now()
	return 1, nil
}

func (f *fakeStore) ListBadges(context.Context, uuid.NullUUID) ([]store.ListBadgesRow, error) {
	out := []store.ListBadgesRow{}
	for b, t := range f.badges {
		out = append(out, store.ListBadgesRow{Badge: b, EarnedAt: pgtype.Timestamptz{Time: t, Valid: true}})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Badge < out[j].Badge })
	return out, nil
}

var user = &auth.User{ID: uuid.New(), Email: "u@example.com"}

type env struct {
	f   *fakeStore
	h   http.Handler
	now time.Time
}

func newEnv() *env {
	e := &env{f: newFake(), now: time.Date(2031, 6, 15, 12, 0, 0, 0, location)}
	h := &Handler{Store: e.f, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: func() time.Time { return e.now }}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-Anon") == "" {
				req = req.WithContext(auth.WithUser(req.Context(), user))
			}
			next.ServeHTTP(w, req)
		})
	})
	r.With(auth.RequireUser).Get("/me/progress", h.get)
	r.With(auth.RequireUser).Put("/me/progress/{item}", h.put)
	r.With(auth.RequireUser).Post("/me/checkin", h.checkin)
	e.h = r
	return e
}

func (e *env) do(method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

func (e *env) overview(t *testing.T, rec *httptest.ResponseRecorder) Overview {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	var ov Overview
	if err := json.Unmarshal(rec.Body.Bytes(), &ov); err != nil {
		t.Fatal(err)
	}
	return ov
}

func (e *env) put(item string, n int) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]int{"substepsDone": n})
	return e.do(http.MethodPut, "/me/progress/"+item, string(body))
}

func date(y int, m time.Month, d int) pgtype.Date {
	return pgtype.Date{Time: time.Date(y, m, d, 0, 0, 0, 0, time.UTC), Valid: true}
}

func TestComputeStreak(t *testing.T) {
	today := time.Date(2031, 6, 15, 0, 0, 0, 0, time.UTC)
	d := func(back int) pgtype.Date {
		return pgtype.Date{Time: today.AddDate(0, 0, -back), Valid: true}
	}
	cases := []struct {
		name string
		days []pgtype.Date
		want Streak
	}{
		{"none", nil, Streak{}},
		{"today only", []pgtype.Date{d(0)}, Streak{1, 1, true}},
		{"yesterday keeps streak alive", []pgtype.Date{d(1), d(2)}, Streak{2, 2, false}},
		{"missed a day resets", []pgtype.Date{d(2), d(3), d(4)}, Streak{0, 3, false}},
		{"gap then today", []pgtype.Date{d(0), d(2), d(3), d(4)}, Streak{1, 3, true}},
		{"best beats current", []pgtype.Date{d(0), d(1), d(5), d(6), d(7), d(8)}, Streak{2, 4, true}},
		{"unordered input", []pgtype.Date{d(2), d(0), d(1)}, Streak{3, 3, true}},
		{"month boundary", []pgtype.Date{date(2031, 5, 31), date(2031, 6, 1)}, Streak{0, 2, false}},
	}
	for _, c := range cases {
		if got := ComputeStreak(c.days, today); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestDayOfUsesHoChiMinh(t *testing.T) {
	// 18:30 UTC on 14 June is 01:30 on 15 June in Vietnam.
	got := dayOf(time.Date(2031, 6, 14, 18, 30, 0, 0, time.UTC))
	if want := time.Date(2031, 6, 15, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("dayOf = %v, want %v", got, want)
	}
}

func TestRequiresUser(t *testing.T) {
	e := newEnv()
	req := httptest.NewRequest(http.MethodGet, "/me/progress", nil)
	req.Header.Set("X-Anon", "1")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("status = %d, want 401", rec.Code)
	}
}

func TestProgressMonotonicIdempotent(t *testing.T) {
	e := newEnv()
	if rec := e.put("setup_2", 3); rec.Code != http.StatusOK {
		t.Fatalf("put = %d %s", rec.Code, rec.Body)
	}
	e.put("setup_2", 1) // lower value must not regress
	e.put("setup_2", 3) // repeat is a no-op
	ov := e.overview(t, e.do(http.MethodGet, "/me/progress", ""))
	if len(ov.Items) != 1 || ov.Items[0].SubstepsDone != 3 || ov.Items[0].Completed {
		t.Fatalf("items = %+v", ov.Items)
	}
	e.put("setup_2", 4)
	ov = e.overview(t, e.do(http.MethodGet, "/me/progress", ""))
	if !ov.Items[0].Completed {
		t.Errorf("item should be completed: %+v", ov.Items)
	}
	e.put("setup_2", 0)
	ov = e.overview(t, e.do(http.MethodGet, "/me/progress", ""))
	if ov.Items[0].SubstepsDone != 4 || !ov.Items[0].Completed {
		t.Errorf("completion must not regress: %+v", ov.Items)
	}
}

func TestPutValidation(t *testing.T) {
	e := newEnv()
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"unknown item": e.put("nope", 1),
		"negative":     e.put("setup_1", -1),
		"too large":    e.put("setup_1", 99),
		"missing":      e.do(http.MethodPut, "/me/progress/setup_1", `{}`),
		"bad json":     e.do(http.MethodPut, "/me/progress/setup_1", `x`),
	} {
		want := http.StatusBadRequest
		if name == "unknown item" {
			want = http.StatusNotFound
		}
		if rec.Code != want {
			t.Errorf("%s: status = %d, want %d", name, rec.Code, want)
		}
	}
	if len(e.f.progress) != 0 {
		t.Errorf("invalid requests wrote rows: %+v", e.f.progress)
	}
}

func TestBadgesFromProgress(t *testing.T) {
	e := newEnv()
	e.put("setup_1", 3)
	e.put("setup_2", 4)
	if _, ok := e.f.badges[BadgeBinReady]; ok {
		t.Fatal("bin_ready awarded too early")
	}
	e.put("setup_3", 3)
	e.put("setup_3", 3)
	if _, ok := e.f.badges[BadgeBinReady]; !ok {
		t.Fatal("bin_ready not awarded")
	}
	for item, n := range map[string]int{"faq_1": 4, "faq_2": 3, "faq_3": 3, "faq_4": 2} {
		e.put(item, n)
	}
	if _, ok := e.f.badges[BadgeFAQExplorer]; ok {
		t.Fatal("faq_explorer awarded with 4 of 5 FAQs")
	}
	e.put("faq_5", 3)
	ov := e.overview(t, e.do(http.MethodGet, "/me/progress", ""))
	if len(ov.Badges) != 2 {
		t.Errorf("badges = %+v, want bin_ready and faq_explorer once each", ov.Badges)
	}
}

func TestCheckinIdempotentAndBadges(t *testing.T) {
	e := newEnv()
	ov := e.overview(t, e.do(http.MethodPost, "/me/checkin", ""))
	if ov.Streak != (Streak{1, 1, true}) {
		t.Fatalf("streak = %+v", ov.Streak)
	}
	first := e.f.badges[BadgeFirstCheckin]
	ov = e.overview(t, e.do(http.MethodPost, "/me/checkin", ""))
	if ov.Streak != (Streak{1, 1, true}) || len(e.f.days) != 1 {
		t.Errorf("double check-in changed state: %+v, %d days", ov.Streak, len(e.f.days))
	}
	if !e.f.badges[BadgeFirstCheckin].Equal(first) || len(ov.Badges) != 1 {
		t.Errorf("badge re-awarded: %+v", ov.Badges)
	}
}

func TestWeekStreakAndReset(t *testing.T) {
	e := newEnv()
	start := e.now
	for i := 0; i < 7; i++ {
		e.now = start.AddDate(0, 0, i)
		e.do(http.MethodPost, "/me/checkin", "")
		_, got := e.f.badges[BadgeWeekStreak]
		if got != (i == 6) {
			t.Fatalf("day %d: week_streak awarded = %v", i+1, got)
		}
	}
	// Skip a day: the streak resets but best and the badge stay.
	e.now = start.AddDate(0, 0, 8)
	ov := e.overview(t, e.do(http.MethodGet, "/me/progress", ""))
	if ov.Streak != (Streak{0, 7, false}) {
		t.Errorf("streak = %+v, want reset with best 7", ov.Streak)
	}
	if _, ok := e.f.badges[BadgeWeekStreak]; !ok {
		t.Error("badge must not be revoked")
	}
}

func TestDisabledUserBlocked(t *testing.T) {
	e := newEnv()
	e.f.disabled = true
	if rec := e.put("setup_1", 1); rec.Code != http.StatusForbidden {
		t.Errorf("put = %d, want 403", rec.Code)
	}
	if rec := e.do(http.MethodPost, "/me/checkin", ""); rec.Code != http.StatusForbidden {
		t.Errorf("checkin = %d, want 403", rec.Code)
	}
	if len(e.f.progress) != 0 || len(e.f.days) != 0 || len(e.f.badges) != 0 {
		t.Error("disabled user wrote rows")
	}
	if rec := e.do(http.MethodGet, "/me/progress", ""); rec.Code != http.StatusOK {
		t.Errorf("get = %d, want 200", rec.Code)
	}
}
