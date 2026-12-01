package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

var (
	ingestNow  = time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ingestUser = uuid.MustParse("11111111-1111-4111-8111-111111111111")
)

func ingestHandler(grant bool, reads *int) http.Handler {
	h := &Ingest{
		Now:     func() time.Time { return ingestNow },
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Store:   &fakeStore{},
		Queue:   (&fakeQueue{}).enqueue,
		Limiter: &fakeLimiter{limit: RateLimit},
		Consent: func(context.Context, string, string) (bool, error) {
			*reads++
			return grant, nil
		},
	}
	return http.HandlerFunc(h.serve)
}

func item(name, userID string, at time.Time) string {
	return fmt.Sprintf(`{"schemaVersion":"1","eventId":"%s","eventName":%q,"occurredAt":%q,"timezone":"UTC","sessionId":"session-12345","userId":%q}`,
		uuid.NewString(), name, at.Format(time.RFC3339), userID)
}

func postIngest(h http.Handler, signedIn bool, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/events", strings.NewReader(body))
	if signedIn {
		req = req.WithContext(auth.WithUser(req.Context(), &auth.User{ID: ingestUser}))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func results(t *testing.T, rec *httptest.ResponseRecorder) []ItemResult {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	var out IngestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Results
}

func TestIngestRejectsBatchLevel(t *testing.T) {
	reads := 0
	h := ingestHandler(true, &reads)
	if rec := postIngest(h, false, `{"events":[]}`); rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "unauthenticated") {
		t.Errorf("anonymous: %d %s", rec.Code, rec.Body)
	}
	many := strings.TrimSuffix(strings.Repeat(`{},`, MaxIngestItems+1), ",")
	if rec := postIngest(h, true, `{"events":[`+many+`]}`); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("101 items: %d", rec.Code)
	}
	big := `{"events":[{"pad":"` + strings.Repeat("a", maxIngestBytes) + `"}]}`
	if rec := postIngest(h, true, big); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("over 256 KiB: %d", rec.Code)
	}
	exact := strings.TrimSuffix(strings.Repeat(item("step_complete", ingestUser.String(), ingestNow)+",", MaxIngestItems), ",")
	if rec := postIngest(h, true, `{"events":[`+exact+`]}`); rec.Code != http.StatusOK {
		t.Errorf("100 items: %d %s", rec.Code, rec.Body)
	}
}

func TestIngestPerItem(t *testing.T) {
	me := ingestUser.String()
	prevMonthStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name       string
		item       string
		grant      bool
		wantStatus int
		wantCode   string
		wantReads  int
	}{
		{"essential skips consent", item("step_complete", me, ingestNow), false, 202, CodeAccepted, 0},
		{"non-essential granted", item("page_view", me, ingestNow), true, 202, CodeAccepted, 1},
		{"non-essential without grant", item("page_view", me, ingestNow), false, 403, CodeConsentRequired, 1},
		{"user mismatch", item("step_complete", uuid.NewString(), ingestNow), true, 403, CodeUserMismatch, 0},
		{"window start inclusive", item("step_complete", me, prevMonthStart), true, 202, CodeAccepted, 0},
		{"before window", item("step_complete", me, prevMonthStart.Add(-time.Second)), true, 422, CodeEventTSOutOfRange, 0},
		{"future", item("step_complete", me, ingestNow.Add(time.Hour)), true, 422, CodeEventTSOutOfRange, 0},
		{"bad envelope", `{"eventName":"step_complete","userId":"` + me + `"}`, true, 422, CodeInvalidEnvelope, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			res := results(t, postIngest(ingestHandler(tc.grant, &reads), true, `{"events":[`+tc.item+`]}`))
			if len(res) != 1 || res[0].Status != tc.wantStatus || res[0].Code != tc.wantCode {
				t.Fatalf("got %+v, want %d %s", res, tc.wantStatus, tc.wantCode)
			}
			if reads != tc.wantReads {
				t.Errorf("consent reads = %d, want %d", reads, tc.wantReads)
			}
		})
	}
}

func TestIngestReadsConsentOncePerRequest(t *testing.T) {
	me := ingestUser.String()
	reads := 0
	body := `{"events":[` + item("page_view", me, ingestNow) + `,` + item("checkin", me, ingestNow) + `]}`
	res := results(t, postIngest(ingestHandler(true, &reads), true, body))
	if reads != 1 || res[0].Index != 0 || res[1].Index != 1 {
		t.Errorf("reads=%d results=%+v", reads, res)
	}
}

func TestWindowStartWrapsYear(t *testing.T) {
	got := WindowStart(time.Date(2027, 1, 3, 0, 0, 0, 0, time.UTC))
	if !got.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("WindowStart = %v", got)
	}
}

