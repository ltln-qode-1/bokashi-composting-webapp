package novusync

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestTriggerRequestShape(t *testing.T) {
	var gotKey, gotAuth, gotPath string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey, gotAuth, gotPath = r.Header.Get("Idempotency-Key"), r.Header.Get("Authorization"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"data":{"status":"processed"}}`))
	}))
	defer srv.Close()
	n := &HTTPNotifier{BaseURL: srv.URL, APIKey: os.Getenv("NOVU_TEST_KEY")}
	res, err := n.Trigger(context.Background(), TriggerRequest{
		ReminderID: "rem-1", SubscriberID: "u1", WorkflowID: "reminder-generic", Kind: "step", DeepLink: "/setup",
	})
	if err != nil || res.Outcome != TriggerAccepted {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if gotPath != "/v1/events/trigger" || gotKey != "rem-1" || gotAuth != "ApiKey "+os.Getenv("NOVU_TEST_KEY") {
		t.Fatalf("path=%q key=%q auth=%q", gotPath, gotKey, gotAuth)
	}
	if body["transactionId"] != "rem-1" || body["name"] != "reminder-generic" {
		t.Fatalf("body=%v", body)
	}
	payload, ok := body["payload"].(map[string]any)
	if !ok || len(payload) != 2 || payload["kind"] != "step" || payload["deepLink"] != "/setup" {
		t.Fatalf("payload=%v", body["payload"])
	}
}

func TestClassifyTrigger(t *testing.T) {
	now := time.Now()
	cases := []struct {
		status int
		ra     string
		body   string
		want   TriggerOutcome
		after  time.Duration
	}{
		{201, "", `{"data":{"status":"processed"}}`, TriggerAccepted, 0},
		{201, "", `{"data":{"status":"error"}}`, TriggerRejectedRetryable, 0},
		{400, "", "", TriggerRejectedFinal, 0},
		{404, "", "", TriggerRejectedFinal, 0},
		{405, "", "", TriggerRejectedFinal, 0},
		{413, "", "", TriggerRejectedFinal, 0},
		{414, "", "", TriggerRejectedFinal, 0},
		{415, "", "", TriggerRejectedFinal, 0},
		{422, "", "", TriggerRejectedFinal, 0},
		{401, "", "", TriggerHaltQueue, 0},
		{403, "", "", TriggerHaltQueue, 0},
		{409, "", "", TriggerRequeue, 5 * time.Minute},
		{429, "7", "", TriggerRetry, 7 * time.Second},
		{429, "", "", TriggerRetry, 0},
		{500, "", "", TriggerRetry, 0},
		{503, "", "", TriggerRetry, 0},
	}
	for _, c := range cases {
		got := classifyTrigger(c.status, c.ra, []byte(c.body), now)
		if got.Outcome != c.want || got.RetryAfter != c.after {
			t.Errorf("status %d: got %+v, want %s after %s", c.status, got, c.want, c.after)
		}
	}
}

func TestRetryReusesIdempotencyKey(t *testing.T) {
	var keys []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	n := &HTTPNotifier{BaseURL: srv.URL, APIKey: os.Getenv("NOVU_TEST_KEY")}
	req := TriggerRequest{ReminderID: "rem-9", SubscriberID: "u", WorkflowID: "w"}
	for i := 0; i < 2; i++ {
		if res, _ := n.Trigger(context.Background(), req); res.Outcome != TriggerRetry {
			t.Fatalf("outcome %s", res.Outcome)
		}
	}
	if len(keys) != 2 || keys[0] != "rem-9" || keys[1] != "rem-9" {
		t.Fatalf("keys=%v", keys)
	}
}

func TestBackoffAndStub(t *testing.T) {
	if Backoff(1) != 30*time.Second || Backoff(3) != 2*time.Minute || Backoff(20) != 10*time.Minute {
		t.Fatal("unexpected backoff")
	}
	if res, err := (StubTrigger{}).Trigger(context.Background(), TriggerRequest{}); err != nil || res.Outcome != TriggerAccepted {
		t.Fatal("stub must accept")
	}
}
