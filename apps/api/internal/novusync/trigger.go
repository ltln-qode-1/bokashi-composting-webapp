package novusync

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// MaxTriggerAttempts is how many times one reminder is tried on 5xx or a timeout.
const MaxTriggerAttempts = 5

// ConflictRetryDelay is how long a 409 waits before the reminder is queued again.
const ConflictRetryDelay = 5 * time.Minute

// TriggerOutcome is what the send worker does next with a reminder.
type TriggerOutcome string

const (
	// TriggerAccepted: Novu took the event (2xx with no error status).
	TriggerAccepted TriggerOutcome = "accepted"
	// TriggerRejectedRetryable: Novu accepted the call but reported status
	// error; retry with the same Idempotency-Key.
	TriggerRejectedRetryable TriggerOutcome = "rejected_retryable"
	// TriggerRejectedFinal: a request error that a retry cannot fix.
	TriggerRejectedFinal TriggerOutcome = "rejected_final"
	// TriggerHaltQueue: 401/403, the key is bad; halt the reminders queue and alert.
	TriggerHaltQueue TriggerOutcome = "halt_queue"
	// TriggerRequeue: 409, re-enqueue after RetryAfter.
	TriggerRequeue TriggerOutcome = "requeue"
	// TriggerRetry: 429, 5xx or a timeout; retry after RetryAfter.
	TriggerRetry TriggerOutcome = "retry"
)

// TriggerRequest is one reminder send. ReminderID doubles as the Idempotency-Key
// and the Novu transactionId, so a retry repeats the same key. The payload
// carries no personal data.
type TriggerRequest struct {
	ReminderID   string
	SubscriberID string
	WorkflowID   string
	Kind         string
	DeepLink     string
}

// TriggerResult is the classified answer of one trigger call.
type TriggerResult struct {
	Outcome    TriggerOutcome
	HTTPStatus int
	// RetryAfter is set for TriggerRequeue and TriggerRetry; zero on a retry
	// means the caller backs off with Backoff.
	RetryAfter time.Duration
}

// Trigger is the seam to Novu's event trigger.
type Trigger interface {
	Trigger(ctx context.Context, req TriggerRequest) (TriggerResult, error)
}

// StubTrigger is the default Trigger: it accepts every call and sends nothing.
type StubTrigger struct{}

// Trigger accepts the reminder without sending it.
func (StubTrigger) Trigger(context.Context, TriggerRequest) (TriggerResult, error) {
	return TriggerResult{Outcome: TriggerAccepted}, nil
}

// TriggerFromEnv returns the Novu trigger when NOVU_API_URL and NOVU_API_KEY
// are both set, and the StubTrigger otherwise.
func TriggerFromEnv() Trigger {
	if n, ok := FromEnv().(*HTTPNotifier); ok {
		return n
	}
	return StubTrigger{}
}

// Backoff is the wait before retry number attempt (1-based): 30s doubling,
// capped at 10 minutes.
func Backoff(attempt int) time.Duration {
	d := 30 * time.Second
	for i := 1; i < attempt && d < 10*time.Minute; i++ {
		d *= 2
	}
	if d > 10*time.Minute {
		d = 10 * time.Minute
	}
	return d
}

type triggerBody struct {
	Name          string            `json:"name"`
	To            map[string]string `json:"to"`
	Payload       map[string]string `json:"payload"`
	TransactionID string            `json:"transactionId"`
}

// Trigger posts one reminder to the Novu event trigger endpoint. Transport
// failures and timeouts come back as an error and count as a server fault.
func (n *HTTPNotifier) Trigger(ctx context.Context, req TriggerRequest) (TriggerResult, error) {
	if req.ReminderID == "" || req.WorkflowID == "" {
		return TriggerResult{}, errors.New("novu trigger: reminder id and workflow id are required")
	}
	raw, err := json.Marshal(triggerBody{
		Name:          req.WorkflowID,
		To:            map[string]string{"subscriberId": req.SubscriberID},
		Payload:       map[string]string{"kind": req.Kind, "deepLink": req.DeepLink},
		TransactionID: req.ReminderID,
	})
	if err != nil {
		return TriggerResult{}, err
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, n.BaseURL+"/v1/events/trigger", bytes.NewReader(raw))
	if err != nil {
		return TriggerResult{}, err
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("Authorization", "ApiKey "+n.APIKey)
	hr.Header.Set("Idempotency-Key", req.ReminderID)
	c := n.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(hr)
	if err != nil {
		return TriggerResult{}, fmt.Errorf("novu trigger: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return classifyTrigger(resp.StatusCode, resp.Header.Get("Retry-After"), body, time.Now()), nil
}

// classifyTrigger maps a Novu response to what the worker does next.
func classifyTrigger(status int, retryAfter string, body []byte, now time.Time) TriggerResult {
	res := TriggerResult{HTTPStatus: status}
	switch {
	case status/100 == 2:
		var out struct {
			Data struct {
				Status string `json:"status"`
			} `json:"data"`
		}
		if json.Unmarshal(body, &out) == nil && out.Data.Status == "error" {
			res.Outcome = TriggerRejectedRetryable
		} else {
			res.Outcome = TriggerAccepted
		}
	case status == 400, status == 404, status == 405, status == 413, status == 414, status == 415, status == 422:
		res.Outcome = TriggerRejectedFinal
	case status == 401, status == 403:
		res.Outcome = TriggerHaltQueue
	case status == 409:
		res.Outcome = TriggerRequeue
		res.RetryAfter = ConflictRetryDelay
	case status == 429:
		res.Outcome = TriggerRetry
		res.RetryAfter = parseRetryAfter(retryAfter, now)
	default:
		res.Outcome = TriggerRetry
	}
	return res
}

// parseRetryAfter reads delta-seconds or an HTTP date; zero means the header
// was missing or unusable.
func parseRetryAfter(v string, now time.Time) time.Duration {
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}
