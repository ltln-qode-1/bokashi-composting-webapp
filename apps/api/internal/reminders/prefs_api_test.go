package reminders

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

// fakePrefsStore keeps one state per user id and counts audit rows.
type fakePrefsStore struct {
	byUser    map[string]Prefs
	audits    int
	silenced  []string
	optedOut  int
	lastActor string
}

func (f *fakePrefsStore) Get(_ context.Context, id string) (Prefs, error) {
	if p, ok := f.byUser[id]; ok {
		return p, nil
	}
	return DefaultPrefs(), nil
}

func (f *fakePrefsStore) Save(ctx context.Context, id string, u PrefsUpdate) (Prefs, error) {
	cur, _ := f.Get(ctx, id)
	merged := Merge(cur, u)
	f.byUser[id] = merged
	f.silenced = append(f.silenced, SilencedCategories(merged, u)...)
	if !merged.NotificationsEnabled {
		f.optedOut++
	}
	f.audits++
	f.lastActor = id
	return merged, nil
}

var prefsUser = &auth.User{ID: uuid.New()}

func prefsServer(store PrefsStore) http.Handler {
	h := &PrefsHandler{Store: store, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Header.Get("X-Anon") == "" {
				req = req.WithContext(auth.WithUser(req.Context(), prefsUser))
			}
			next.ServeHTTP(w, req)
		})
	})
	r.With(auth.RequireUser).Get("/me/notification-preferences", h.get)
	r.With(auth.RequireUser).Put("/me/notification-preferences", h.put)
	return r
}

func putPrefs(h http.Handler, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/me/notification-preferences", strings.NewReader(body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body %q: %v", rec.Body.String(), err)
	}
	return out["error"]
}

func TestPutRejectsWithCodes(t *testing.T) {
	cases := map[string]struct{ body, code string }{
		"category":    {`{"preferences":[{"category":"nope","channel":"push","enabled":true}]}`, CodeInvalidCategory},
		"promotional": {`{"preferences":[{"category":"promotional","channel":"email","enabled":false}]}`, CodeCategoryNotSettableHere},
		"channel":     {`{"preferences":[{"category":"inactivity","channel":"sms","enabled":true}]}`, CodeInvalidChannel},
		"duplicate": {`{"preferences":[{"category":"inactivity","channel":"push","enabled":true},
			{"category":"inactivity","channel":"push","enabled":false}]}`, CodeDuplicatePreferenceRow},
		"timezone":   {`{"timezone":"Mars/Olympus"}`, CodeInvalidTimezone},
		"empty":      {`{"quietMode":"custom","quietStart":"22:00","quietEnd":"22:00"}`, CodeQuietHoursEmptyWindow},
		"mode":       {`{"quietMode":"weekends"}`, CodeInvalidQuietMode},
		"no window":  {`{"quietMode":"custom"}`, CodeInvalidQuietMode},
		"bad clock":  {`{"quietMode":"custom","quietStart":"25:00","quietEnd":"07:00"}`, CodeInvalidQuietMode},
		"bad json":   {`{`, CodeInvalidRequest},
		"unknown":    {`{"foo":1}`, CodeInvalidRequest},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			store := &fakePrefsStore{byUser: map[string]Prefs{}}
			rec := putPrefs(prefsServer(store), c.body)
			if rec.Code != http.StatusBadRequest || errCode(t, rec) != c.code {
				t.Fatalf("got %d %s, want 400 %s", rec.Code, rec.Body.String(), c.code)
			}
			if store.audits != 0 {
				t.Fatal("a rejected PUT must not write")
			}
		})
	}
}

func TestPutSavesAndAuditsOncePerCall(t *testing.T) {
	store := &fakePrefsStore{byUser: map[string]Prefs{}}
	h := prefsServer(store)
	body := `{"timezone":"Asia/Ho_Chi_Minh","quietMode":"custom","quietStart":"22:00","quietEnd":"07:00",
		"preferences":[{"category":"inactivity","channel":"email","enabled":false}]}`
	rec := putPrefs(h, body)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	putPrefs(h, `{"notificationsEnabled":true}`)
	if store.audits != 2 {
		t.Fatalf("audits = %d, want 2", store.audits)
	}
	req := httptest.NewRequest(http.MethodGet, "/me/notification-preferences", nil)
	get := httptest.NewRecorder()
	h.ServeHTTP(get, req)
	var p Prefs
	if err := json.Unmarshal(get.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Timezone != "Asia/Ho_Chi_Minh" || p.QuietMode != QuietCustom || len(p.Preferences) != 1 {
		t.Fatalf("unexpected state %+v", p)
	}
}

func TestOnlyOwnRowIsTouched(t *testing.T) {
	store := &fakePrefsStore{byUser: map[string]Prefs{"someone-else": {NotificationsEnabled: true, Timezone: "UTC", QuietMode: QuietOff}}}
	h := prefsServer(store)
	putPrefs(h, `{"notificationsEnabled":false}`)
	if store.lastActor != prefsUser.ID.String() {
		t.Fatalf("saved for %q", store.lastActor)
	}
	if !store.byUser["someone-else"].NotificationsEnabled {
		t.Fatal("another learner's row changed")
	}
}

func TestAnonymousIsRefused(t *testing.T) {
	h := prefsServer(&fakePrefsStore{byUser: map[string]Prefs{}})
	req := httptest.NewRequest(http.MethodGet, "/me/notification-preferences", nil)
	req.Header.Set("X-Anon", "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestNoDatabaseAnswers503(t *testing.T) {
	rec := putPrefs(prefsServer(nil), `{}`)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestSilencedCategoriesOnlyWhenAllChannelsOff(t *testing.T) {
	cur := Prefs{Preferences: []PrefRow{{"inactivity", "push", true}, {"inactivity", "email", true}}}
	off := PrefsUpdate{Preferences: []PrefRow{{"inactivity", "push", false}}}
	if got := SilencedCategories(Merge(cur, off), off); len(got) != 0 {
		t.Fatalf("one channel still on, got %v", got)
	}
	off2 := PrefsUpdate{Preferences: []PrefRow{{"inactivity", "push", false}, {"inactivity", "email", false}}}
	got := SilencedCategories(Merge(cur, off2), off2)
	if len(got) != 1 || got[0] != "inactivity" {
		t.Fatalf("got %v, want [inactivity]", got)
	}
	other := PrefsUpdate{Preferences: []PrefRow{{"incomplete_step", "push", true}}}
	if got := SilencedCategories(Merge(cur, other), other); len(got) != 0 {
		t.Fatalf("untouched category silenced: %v", got)
	}
}

func TestMasterOffIsRecorded(t *testing.T) {
	store := &fakePrefsStore{byUser: map[string]Prefs{}}
	rec := putPrefs(prefsServer(store), `{"notificationsEnabled":false}`)
	if rec.Code != http.StatusOK || store.optedOut != 1 {
		t.Fatalf("status %d optedOut %d", rec.Code, store.optedOut)
	}
}

func TestMergeQuietOffClearsWindow(t *testing.T) {
	s, e := "22:00", "07:00"
	cur := Prefs{QuietMode: QuietCustom, QuietStart: &s, QuietEnd: &e}
	off := QuietOff
	got := Merge(cur, PrefsUpdate{QuietMode: &off})
	if got.QuietStart != nil || got.QuietEnd != nil {
		t.Fatalf("window kept: %+v", got)
	}
}
