package bundle

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type fakeSource struct {
	live, last       Bundle
	liveErr, lastErr error
}

func (f *fakeSource) Live(context.Context) (Bundle, error)          { return f.live, f.liveErr }
func (f *fakeSource) LastActivated(context.Context) (Bundle, error) { return f.last, f.lastErr }

func mk(version int, min string) Bundle {
	return Bundle{Version: version, SchemaVersion: 1, MinClientVersion: min, Content: json.RawMessage(`{"schemaVersion":1,"tutorials":["a"]}`)}
}

func TestParseVersionAndBelow(t *testing.T) {
	tests := []struct {
		client, min string
		below       bool
		err         bool
	}{
		{"1.2.3", "1.2.3", false, false},
		{"1.2.2", "1.2.3", true, false},
		{"1.10.0", "1.9.9", false, false},
		{"2", "1.9.9", false, false},
		{"0.9", "1.0.0", true, false},
		{"1.0.0", "0.0.0", false, false},
		{"abc", "1.0.0", false, true},
		{"1.2.3.4", "1.0.0", false, true},
		{"01.2.3", "1.0.0", false, true},
		{"-1.0.0", "1.0.0", false, true},
	}
	for _, tt := range tests {
		got, err := Below(tt.client, tt.min)
		if (err != nil) != tt.err || got != tt.below {
			t.Errorf("Below(%q,%q) = %v, %v; want %v, err=%v", tt.client, tt.min, got, err, tt.below, tt.err)
		}
	}
}

func TestParse(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		wantMin string
		wantErr bool
	}{
		{"defaults min", `{"schemaVersion":2}`, "0.0.0", false},
		{"explicit min", `{"schemaVersion":2,"minClientVersion":"1.4.0"}`, "1.4.0", false},
		{"missing schema", `{"minClientVersion":"1.4.0"}`, "", true},
		{"bad min", `{"schemaVersion":1,"minClientVersion":"x"}`, "", true},
		{"not an object", `[1]`, "", true},
	}
	for _, tt := range tests {
		b, err := Parse(3, []byte(tt.body))
		if (err != nil) != tt.wantErr || (err == nil && b.MinClientVersion != tt.wantMin) {
			t.Errorf("%s: got %+v, %v", tt.name, b, err)
		}
	}
}

func TestServe(t *testing.T) {
	good := mk(5, "1.0.0")
	old := mk(4, "1.0.0")
	probe := &Handler{Source: &fakeSource{live: good}}
	rec := httptest.NewRecorder()
	probe.ServeHTTP(rec, req("1.0.0", ""))
	goodTag := rec.Header().Get("ETag")

	tests := []struct {
		name        string
		src         *fakeSource
		client      string
		inm         string
		wantStatus  int
		wantSource  string
		wantVersion int
	}{
		{"live 200", &fakeSource{live: good}, "1.0.0", "", 200, SourceLive, 5},
		{"matching etag 304", &fakeSource{live: good}, "1.0.0", goodTag, 304, SourceLive, 0},
		{"weak etag 304", &fakeSource{live: good}, "1.0.0", "W/" + goodTag, 304, SourceLive, 0},
		{"star 304", &fakeSource{live: good}, "1.0.0", "*", 304, SourceLive, 0},
		{"list with match 304", &fakeSource{live: good}, "1.0.0", `"x", ` + goodTag, 304, SourceLive, 0},
		{"stale etag 200", &fakeSource{live: good}, "1.0.0", `"stale"`, 200, SourceLive, 5},
		{"client below min 426", &fakeSource{live: mk(5, "2.0.0")}, "1.9.9", "", 426, "", 0},
		{"below min beats matching etag", &fakeSource{live: good}, "0.9.0", goodTag, 426, "", 0},
		{"missing client version 400", &fakeSource{live: good}, "", "", 400, "", 0},
		{"bad client version 400", &fakeSource{live: good}, "nope", "", 400, "", 0},
		{"live missing falls back", &fakeSource{liveErr: ErrNotFound, last: old}, "1.0.0", "", 200, SourceLastActivated, 4},
		{"live broken falls back", &fakeSource{liveErr: ErrBadBundle, last: old}, "1.0.0", "", 200, SourceLastActivated, 4},
		{"live db error falls back", &fakeSource{liveErr: errors.New("db down"), last: old}, "1.0.0", "", 200, SourceLastActivated, 4},
		{"fallback min enforced", &fakeSource{liveErr: ErrNotFound, last: mk(4, "3.0.0")}, "1.0.0", "", 426, "", 0},
		{"nothing to serve 503", &fakeSource{liveErr: ErrNotFound, lastErr: ErrNotFound}, "1.0.0", "", 503, "", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &Handler{Source: tt.src}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req(tt.client, tt.inm))
			if rec.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tt.wantStatus, rec.Body)
			}
			if tt.wantSource != "" && rec.Header().Get(SourceHeader) != tt.wantSource {
				t.Errorf("source = %q, want %q", rec.Header().Get(SourceHeader), tt.wantSource)
			}
			if tt.wantStatus == 200 {
				var got response
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				if got.Version != tt.wantVersion || got.SchemaVersion != 1 || got.MinClientVersion == "" {
					t.Errorf("body = %+v", got)
				}
				if rec.Header().Get("ETag") != ETag(rec.Body.Bytes()) {
					t.Errorf("ETag %q is not the hash of the body", rec.Header().Get("ETag"))
				}
			}
			if tt.wantStatus == 304 && rec.Body.Len() != 0 {
				t.Errorf("304 carried a body: %q", rec.Body)
			}
			if tt.wantStatus == 426 {
				var got map[string]string
				_ = json.Unmarshal(rec.Body.Bytes(), &got)
				if got["minClientVersion"] == "" {
					t.Errorf("426 body = %v", got)
				}
			}
		})
	}
}

func TestETagTracksContent(t *testing.T) {
	etag := func(b Bundle) string {
		rec := httptest.NewRecorder()
		(&Handler{Source: &fakeSource{live: b}}).ServeHTTP(rec, req("9.9.9", ""))
		return rec.Header().Get("ETag")
	}
	base := mk(1, "1.0.0")
	changed := mk(1, "1.0.0")
	changed.Content = json.RawMessage(`{"schemaVersion":1,"tutorials":["b"]}`)
	tests := []struct {
		name string
		a, b Bundle
		same bool
	}{
		{"identical", base, mk(1, "1.0.0"), true},
		{"content changed", base, changed, false},
		{"min changed", base, mk(1, "1.1.0"), false},
		{"version changed", base, mk(2, "1.0.0"), false},
	}
	for _, tt := range tests {
		a, b := etag(tt.a), etag(tt.b)
		if a == "" || (a == b) != tt.same {
			t.Errorf("%s: %q vs %q, same=%v", tt.name, a, b, tt.same)
		}
		if len(a) != 66 || a[0] != '"' {
			t.Errorf("%s: ETag %q is not a quoted sha256", tt.name, a)
		}
	}
}

func TestPollingFloor(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	tests := []struct {
		name    string
		floor   time.Duration
		advance time.Duration
		other   bool
		want    int
		retry   string
	}{
		{"immediate repeat blocked", time.Hour, time.Second, false, 429, "3599"},
		{"just before floor blocked", time.Hour, time.Hour - time.Minute, false, 429, "60"},
		{"at floor allowed", time.Hour, time.Hour, false, 200, ""},
		{"zero floor uses default", 0, 59 * time.Minute, false, 429, "60"},
		{"other address unaffected", time.Hour, time.Second, true, 200, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clock := now
			h := &Handler{Source: &fakeSource{live: mk(1, "1.0.0")}, PollFloor: tt.floor, Now: func() time.Time { return clock }}
			first := httptest.NewRecorder()
			h.ServeHTTP(first, req("1.0.0", ""))
			if first.Code != 200 {
				t.Fatalf("first fetch = %d", first.Code)
			}
			clock = now.Add(tt.advance)
			r := req("1.0.0", "")
			if tt.other {
				r.RemoteAddr = "198.51.100.9:4000"
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, r)
			if rec.Code != tt.want || rec.Header().Get("Retry-After") != tt.retry {
				t.Errorf("status=%d retry=%q, want %d %q", rec.Code, rec.Header().Get("Retry-After"), tt.want, tt.retry)
			}
		})
	}
}

func TestRejectedRequestsDoNotConsumeFloor(t *testing.T) {
	src := &fakeSource{live: mk(1, "2.0.0")}
	h := &Handler{Source: src, Now: func() time.Time { return time.Unix(1000, 0) }}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req("1.0.0", ""))
	if rec.Code != 426 {
		t.Fatalf("status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req("2.0.0", ""))
	if rec.Code != 200 {
		t.Errorf("after upgrade status = %d, want 200", rec.Code)
	}
}

func TestPollFloorHeaders(t *testing.T) {
	tests := []struct {
		name  string
		src   *fakeSource
		cache string
	}{
		{"live caches for the floor", &fakeSource{live: mk(1, "0.0.0")}, "private, max-age=7200"},
		{"fallback is never cached", &fakeSource{liveErr: ErrNotFound, last: mk(1, "0.0.0")}, "no-cache"},
	}
	for _, tt := range tests {
		rec := httptest.NewRecorder()
		(&Handler{Source: tt.src, PollFloor: 2 * time.Hour}).ServeHTTP(rec, req("1.0.0", ""))
		if got := rec.Header().Get("Cache-Control"); got != tt.cache {
			t.Errorf("%s: Cache-Control = %q, want %q", tt.name, got, tt.cache)
		}
	}
}

func req(client, inm string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/api/config/bundle", nil)
	r.RemoteAddr = "203.0.113.7:5555"
	if client != "" {
		r.Header.Set(ClientVersionHeader, client)
	}
	if inm != "" {
		r.Header.Set("If-None-Match", inm)
	}
	return r
}
