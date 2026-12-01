package ingest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/envelope"
)

// fakeStore mimics the store: rows keyed by event_id, one per id.
type fakeStore struct {
	rows map[string]envelope.Envelope
	fail error
}

func (f *fakeStore) Write(_ context.Context, _ string, env envelope.Envelope) (WriteOutcome, error) {
	if f.fail != nil {
		return Conflict, f.fail
	}
	if f.rows == nil {
		f.rows = map[string]envelope.Envelope{}
	}
	old, ok := f.rows[env.EventID]
	switch {
	case !ok:
		f.rows[env.EventID] = env
		return Inserted, nil
	case old == env:
		return Duplicate, nil
	}
	return Conflict, nil
}

// fakeQueue is the intake: dedups on event id, can be made to fail.
type fakeQueue struct {
	jobs  map[uuid.UUID]bool
	calls int
	fail  error
}

func (q *fakeQueue) enqueue(_ context.Context, _ string, id uuid.UUID, _ time.Time) (bool, error) {
	q.calls++
	if q.fail != nil {
		return false, q.fail
	}
	if q.jobs == nil {
		q.jobs = map[uuid.UUID]bool{}
	}
	if q.jobs[id] {
		return false, nil
	}
	q.jobs[id] = true
	return true, nil
}

type fakeLimiter struct {
	limit, hits int
	fail        error
}

func (l *fakeLimiter) Allow(context.Context, string, time.Time) (bool, time.Duration, error) {
	if l.fail != nil {
		return false, 0, l.fail
	}
	l.hits++
	if l.hits > l.limit {
		return false, 17 * time.Second, nil
	}
	return true, 0, nil
}

func writeHandler(st *fakeStore, q *fakeQueue, l *fakeLimiter) *Ingest {
	return &Ingest{
		Now:     func() time.Time { return ingestNow },
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Consent: func(context.Context, string, string) (bool, error) { return true, nil },
		Store:   st, Queue: q.enqueue, Limiter: l,
	}
}

func itemWith(id, name, userID string, at time.Time) string {
	return fmt.Sprintf(`{"schemaVersion":"1","eventId":%q,"eventName":%q,"occurredAt":%q,"timezone":"UTC","sessionId":"session-12345","userId":%q}`,
		id, name, at.Format(time.RFC3339), userID)
}

func TestIngestWriteStep(t *testing.T) {
	me := ingestUser.String()
	id := uuid.NewString()
	first := itemWith(id, "step_complete", me, ingestNow)
	tests := []struct {
		name         string
		bodies       []string // one request per entry
		queueFailOn  int      // 1-based request number whose enqueue fails, 0 never
		want         []ItemResult
		wantRows     int
		wantEnqueues int // calls that created a job
	}{
		{"new event stored and enqueued", []string{first}, 0,
			[]ItemResult{{Status: 202, Code: CodeAccepted}}, 1, 1},
		{"identical retry is a duplicate, one row, one job", []string{first, first}, 0,
			[]ItemResult{{Status: 202, Code: CodeAccepted}, {Status: 200, Code: CodeDuplicate}}, 1, 1},
		{"same id different timestamp conflicts", []string{first, itemWith(id, "step_complete", me, ingestNow.Add(-time.Minute))}, 0,
			[]ItemResult{{Status: 202, Code: CodeAccepted}, {Status: 409, Code: CodeEventIDConflict}}, 1, 1},
		{"same id same timestamp different payload conflicts", []string{first, itemWith(id, "checkin", me, ingestNow)}, 0,
			[]ItemResult{{Status: 202, Code: CodeAccepted}, {Status: 409, Code: CodeEventIDConflict}}, 1, 1},
		{"enqueue failure is pending and a resend completes it", []string{first, first}, 1,
			[]ItemResult{{Status: 202, Code: CodeAccepted, EnqueuePending: true}, {Status: 200, Code: CodeDuplicate}}, 1, 1},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			st, q, l := &fakeStore{}, &fakeQueue{}, &fakeLimiter{limit: RateLimit}
			h := writeHandler(st, q, l)
			for i, body := range tc.bodies {
				q.fail = nil
				if tc.queueFailOn == i+1 {
					q.fail = errors.New("intake down")
				}
				got := results(t, postIngest(http.HandlerFunc(h.serve), true, `{"events":[`+body+`]}`))
				w := tc.want[i]
				if len(got) != 1 || got[0].Status != w.Status || got[0].Code != w.Code || got[0].EnqueuePending != w.EnqueuePending {
					t.Fatalf("request %d: got %+v, want %+v", i+1, got, w)
				}
			}
			if len(st.rows) != tc.wantRows || len(q.jobs) != tc.wantEnqueues {
				t.Errorf("rows=%d jobs=%d, want %d and %d", len(st.rows), len(q.jobs), tc.wantRows, tc.wantEnqueues)
			}
		})
	}
}

func TestIngestRejectedItemsAreNotStored(t *testing.T) {
	st, q := &fakeStore{}, &fakeQueue{}
	h := writeHandler(st, q, &fakeLimiter{limit: RateLimit})
	body := `{"events":[` + item("step_complete", uuid.NewString(), ingestNow) + `]}`
	results(t, postIngest(http.HandlerFunc(h.serve), true, body))
	if len(st.rows) != 0 || q.calls != 0 {
		t.Errorf("rows=%d enqueue calls=%d, want none", len(st.rows), q.calls)
	}
}

func TestIngestRateLimitAndOutage(t *testing.T) {
	me := ingestUser.String()
	body := `{"events":[` + item("step_complete", me, ingestNow) + `]}`
	down := errors.New("db down")
	tests := []struct {
		name       string
		limiter    *fakeLimiter
		store      *fakeStore
		requests   int
		wantStatus int
		wantRetry  string
		wantRows   int
	}{
		{"120th request passes", &fakeLimiter{limit: RateLimit}, &fakeStore{}, RateLimit, 200, "", 1},
		{"121st request is rate limited", &fakeLimiter{limit: RateLimit}, &fakeStore{}, RateLimit + 1, 429, "17", 1},
		{"limiter storage outage", &fakeLimiter{fail: down}, &fakeStore{}, 1, 503, "1", 0},
		{"event store outage", &fakeLimiter{limit: RateLimit}, &fakeStore{fail: down}, 1, 503, "1", 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := writeHandler(tc.store, &fakeQueue{}, tc.limiter)
			var rec = postIngest(http.HandlerFunc(h.serve), true, body)
			for i := 1; i < tc.requests; i++ {
				rec = postIngest(http.HandlerFunc(h.serve), true, body)
			}
			if rec.Code != tc.wantStatus {
				t.Fatalf("status %d, want %d: %s", rec.Code, tc.wantStatus, rec.Body)
			}
			if got := rec.Header().Get("Retry-After"); got != tc.wantRetry {
				t.Errorf("Retry-After %q, want %q", got, tc.wantRetry)
			}
			if tc.wantStatus == 429 && !strings.Contains(rec.Body.String(), CodeRateLimited) {
				t.Errorf("body %s lacks %s", rec.Body, CodeRateLimited)
			}
			if len(tc.store.rows) != tc.wantRows {
				t.Errorf("rows = %d, want %d", len(tc.store.rows), tc.wantRows)
			}
		})
	}
}
