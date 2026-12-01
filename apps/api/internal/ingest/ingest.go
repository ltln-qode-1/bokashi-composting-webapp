package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/envelope"
)

const (
	// MaxIngestItems is the largest number of items accepted by POST /api/v1/events.
	MaxIngestItems = 100
	// maxIngestBytes bounds the POST /api/v1/events body.
	maxIngestBytes = 256 << 10
	// futureSkew is how far past the server clock an occurredAt may be.
	futureSkew = 5 * time.Minute
	// essentialPrefix marks the events that need no consent: step_* names.
	essentialPrefix = "step_"
	// consentPurpose is the purpose every non-essential event needs granted.
	consentPurpose = "analytics"
)

// Per-item result codes.
const (
	CodeAccepted          = "accepted"
	CodeInvalidEnvelope   = "invalid_envelope"
	CodeUserMismatch      = "user_mismatch"
	CodeConsentRequired   = "consent_required"
	CodeEventTSOutOfRange = "event_ts_out_of_range"
	CodeConsentUnreadable = "consent_unavailable"
	CodeDuplicate         = "duplicate"
	CodeEventIDConflict   = "event_id_conflict"
	CodeRateLimited       = "rate_limited"
)

// IngestItem is one request item: the envelope fields plus the userId the
// client believes it is acting as.
type IngestItem struct {
	UserID string
	Env    envelope.Envelope
}

// ItemResult is the outcome of one item, at the same index as in the request.
// Status is the HTTP status the item would have earned on its own; 202 means
// it passed every check and is ready for the write step.
type ItemResult struct {
	Index   int      `json:"index"`
	EventID string   `json:"eventId,omitempty"`
	Status  int      `json:"status"`
	Code    string   `json:"code"`
	Fields  []string `json:"fields,omitempty"`
	// EnqueuePending is set when the event is stored but not yet handed to the
	// rule worker; resending the same event retries the hand-over.
	EnqueuePending bool `json:"enqueue_pending,omitempty"`
}

// IngestResponse is the POST /api/v1/events response body.
type IngestResponse struct {
	Results []ItemResult `json:"results"`
}

// ConsentGate reports whether userID has granted purpose.
type ConsentGate func(ctx context.Context, userID, purpose string) (bool, error)

// Ingest serves POST /api/v1/events up to the write step.
type Ingest struct {
	Consent ConsentGate // nil means no database: answer 503
	Store   EventWriter // nil means no database: answer 503
	Queue   Enqueuer
	Limiter Limiter
	Now     func() time.Time
	Log     *slog.Logger
}

type ingestBody struct {
	Events []json.RawMessage `json:"events"`
}

// WindowStart is the first instant of the previous UTC month relative to now.
func WindowStart(now time.Time) time.Time {
	y, m, _ := now.UTC().Date()
	return time.Date(y, m-1, 1, 0, 0, 0, 0, time.UTC)
}

// InWindow reports whether ts lies in [start of previous UTC month, now+skew].
func InWindow(ts, now time.Time) bool {
	return !ts.Before(WindowStart(now)) && !ts.After(now.Add(futureSkew))
}

// Essential reports whether an event name is exempt from the consent gate.
func Essential(name string) bool { return strings.HasPrefix(name, essentialPrefix) }

func (h *Ingest) serve(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		writeError(w, http.StatusUnauthorized, "unauthenticated")
		return
	}
	if h.Consent == nil || h.Store == nil || h.Queue == nil || h.Limiter == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	now := h.Now()
	allowed, wait, err := h.Limiter.Allow(r.Context(), "ingest:"+u.ID.String(), now)
	if err != nil {
		h.Log.ErrorContext(r.Context(), "ingest rate limit", "err", err)
		w.Header().Set("Retry-After", "1")
		writeError(w, http.StatusServiceUnavailable, "storage_unavailable")
		return
	}
	if !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
		writeError(w, http.StatusTooManyRequests, CodeRateLimited)
		return
	}

	var body ingestBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxIngestBytes)).Decode(&body); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if len(body.Events) == 0 {
		writeError(w, http.StatusBadRequest, "events: at least 1 item required")
		return
	}
	if len(body.Events) > MaxIngestItems {
		writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large")
		return
	}

	userID := u.ID.String()
	granted := map[string]bool{}
	results := make([]ItemResult, len(body.Events))
	for i, raw := range body.Events {
		res, item, err := h.check(r.Context(), raw, userID, now, granted)
		res.Index = i
		if err != nil {
			h.Log.ErrorContext(r.Context(), "ingest consent read", "err", err)
			res.Status, res.Code = http.StatusServiceUnavailable, CodeConsentUnreadable
		} else if res.Status == http.StatusAccepted {
			var werr error
			if res, werr = h.write(r.Context(), res, item, userID); werr != nil {
				// Items before this one are stored; resending the batch finds
				// them as duplicates, so nothing reported as accepted is lost.
				h.Log.ErrorContext(r.Context(), "ingest store write", "err", werr)
				w.Header().Set("Retry-After", "1")
				writeError(w, http.StatusServiceUnavailable, "storage_unavailable")
				return
			}
		}
		results[i] = res
	}
	writeJSON(w, http.StatusOK, IngestResponse{Results: results})
}

// write stores an accepted item and hands only a newly stored event to the rule
// worker. A duplicate is handed over again too: the intake dedups on the event,
// so that only creates a job when the earlier hand-over never happened. An
// error is returned only when the store itself fails.
func (h *Ingest) write(ctx context.Context, res ItemResult, item IngestItem, userID string) (ItemResult, error) {
	out, err := h.Store.Write(ctx, userID, item.Env)
	if err != nil {
		return res, err
	}
	if out == Conflict {
		res.Status, res.Code = http.StatusConflict, CodeEventIDConflict
		return res, nil
	}
	if out == Duplicate {
		res.Status, res.Code = http.StatusOK, CodeDuplicate
	}
	id, _ := uuid.Parse(item.Env.EventID)
	if _, qerr := h.Queue(ctx, userID, id, item.Env.OccurredAt.UTC().Truncate(time.Microsecond)); qerr != nil {
		h.Log.ErrorContext(ctx, "ingest enqueue", "err", qerr, "eventId", item.Env.EventID)
		res.EnqueuePending = true
	}
	return res, nil
}

// check runs every per-item rule in order: envelope, user, timestamp window,
// consent. granted caches the consent read for the length of one request.
func (h *Ingest) check(ctx context.Context, raw json.RawMessage, userID string, now time.Time, granted map[string]bool) (ItemResult, IngestItem, error) {
	item, fields := parseItem(raw)
	if len(fields) > 0 {
		return ItemResult{Status: http.StatusUnprocessableEntity, Code: CodeInvalidEnvelope, Fields: fields}, item, nil
	}
	res := ItemResult{EventID: item.Env.EventID}
	switch {
	case item.UserID != userID:
		res.Status, res.Code = http.StatusForbidden, CodeUserMismatch
	case !InWindow(item.Env.OccurredAt, now):
		res.Status, res.Code = http.StatusUnprocessableEntity, CodeEventTSOutOfRange
	case Essential(string(item.Env.EventName)):
		res.Status, res.Code = http.StatusAccepted, CodeAccepted
	default:
		ok, seen := granted[userID]
		if !seen {
			var err error
			if ok, err = h.Consent(ctx, userID, consentPurpose); err != nil {
				return res, item, err
			}
			granted[userID] = ok
		}
		if ok {
			res.Status, res.Code = http.StatusAccepted, CodeAccepted
		} else {
			res.Status, res.Code = http.StatusForbidden, CodeConsentRequired
		}
	}
	return res, item, nil
}

// parseItem splits userId off an item and validates the rest as an envelope.
// The returned fields name every violated field when the item is invalid.
func parseItem(raw json.RawMessage) (IngestItem, []string) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(raw, &doc); err != nil || doc == nil {
		return IngestItem{}, []string{"body"}
	}
	var fields []string
	var userID string
	if v, ok := doc["userId"]; !ok || json.Unmarshal(v, &userID) != nil || userID == "" {
		fields = append(fields, "userId")
	}
	delete(doc, "userId")
	rest, _ := json.Marshal(doc)
	env, err := envelope.Validate(rest)
	var errs envelope.Errors
	if errors.As(err, &errs) {
		for _, fe := range errs {
			fields = append(fields, fe.Field)
		}
	} else if err != nil {
		fields = append(fields, "body")
	}
	if len(fields) > 0 {
		return IngestItem{}, fields
	}
	return IngestItem{UserID: userID, Env: env}, nil
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// newIngest builds the handler over the shared consent gate.
func newIngest(d *app.Deps) *Ingest {
	h := &Ingest{Now: time.Now, Log: d.Logger}
	if h.Log == nil {
		h.Log = slog.Default()
	}
	if d.DB != nil {
		st := pgStore{pool: d.DB}
		h.Store, h.Limiter, h.Queue = st, st, pgEnqueue(d.DB)
	}
	if d.Queries != nil {
		q := d.Queries
		h.Consent = func(ctx context.Context, userID, purpose string) (bool, error) {
			return consent.Allowed(ctx, q, userID, purpose)
		}
	}
	return h
}

// Register mounts POST /v1/events on r, which is the /api sub-router. The route
// answers its own 401 ("unauthenticated") and is mounted without the shared
// rate limiter: it applies its own per-user limit of RateLimit per RateWindow.
func Register(r chi.Router, d *app.Deps) {
	r.Post("/v1/events", newIngest(d).serve)
}
