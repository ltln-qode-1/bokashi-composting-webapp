// Package novusync mirrors a learner's notification preferences to Novu and
// picks the channel a reminder goes out on. Postgres stays authoritative: the
// send path decides from our own rows, so a failed or skipped sync can never
// make a disabled category go out.
package novusync

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// MaxBulkItems is the most workflow preferences one bulk PATCH may carry.
const MaxBulkItems = 100

// WorkflowPref is one workflow's channel switches. Reminder workflows are
// never created as critical in Novu, so subscribers may change them.
type WorkflowPref struct {
	WorkflowID string
	Channels   map[string]bool
}

// Notifier is the seam to the notification vendor.
type Notifier interface {
	// BulkUpdatePreferences sets prefs on one subscriber; at most MaxBulkItems.
	BulkUpdatePreferences(ctx context.Context, subscriberID string, prefs []WorkflowPref) error
	// UpdateTimezone mirrors the subscriber's timezone.
	UpdateTimezone(ctx context.Context, subscriberID, timezone string) error
}

// Stub is the default Notifier: it accepts every call and sends nothing.
type Stub struct{}

// BulkUpdatePreferences does nothing.
func (Stub) BulkUpdatePreferences(context.Context, string, []WorkflowPref) error { return nil }

// UpdateTimezone does nothing.
func (Stub) UpdateTimezone(context.Context, string, string) error { return nil }

// HTTPNotifier talks to the Novu API.
type HTTPNotifier struct {
	BaseURL string
	APIKey  string
	Client  *http.Client
}

// FromEnv returns the Novu client when NOVU_API_URL and NOVU_API_KEY are both
// set, and the Stub otherwise.
func FromEnv() Notifier {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("NOVU_API_URL")), "/")
	key := strings.TrimSpace(os.Getenv("NOVU_API_KEY"))
	if base == "" || key == "" {
		return Stub{}
	}
	return &HTTPNotifier{BaseURL: base, APIKey: key, Client: &http.Client{Timeout: 10 * time.Second}}
}

type bulkItem struct {
	WorkflowID string          `json:"workflowId"`
	Channels   map[string]bool `json:"channels"`
}

// BulkUpdatePreferences calls PATCH /v2/subscribers/{id}/preferences/bulk.
func (n *HTTPNotifier) BulkUpdatePreferences(ctx context.Context, subscriberID string, prefs []WorkflowPref) error {
	if len(prefs) == 0 {
		return nil
	}
	if len(prefs) > MaxBulkItems {
		return fmt.Errorf("novu bulk preferences: %d items, max %d", len(prefs), MaxBulkItems)
	}
	items := make([]bulkItem, len(prefs))
	for i, p := range prefs {
		items[i] = bulkItem{WorkflowID: p.WorkflowID, Channels: p.Channels}
	}
	return n.patch(ctx, "/v2/subscribers/"+url.PathEscape(subscriberID)+"/preferences/bulk",
		map[string]any{"preferences": items})
}

// UpdateTimezone calls PATCH /v2/subscribers/{id}.
func (n *HTTPNotifier) UpdateTimezone(ctx context.Context, subscriberID, timezone string) error {
	return n.patch(ctx, "/v2/subscribers/"+url.PathEscape(subscriberID), map[string]any{"timezone": timezone})
}

func (n *HTTPNotifier) patch(ctx context.Context, path string, body any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, n.BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "ApiKey "+n.APIKey)
	c := n.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("novu PATCH %s: status %d", path, resp.StatusCode)
	}
	return nil
}
