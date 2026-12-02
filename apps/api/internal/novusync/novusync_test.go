package novusync

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminders"
)

func prefs(enabled bool, rows ...reminders.PrefRow) reminders.Prefs {
	return reminders.Prefs{NotificationsEnabled: enabled, Timezone: "Asia/Ho_Chi_Minh", Preferences: rows}
}

func TestSelect(t *testing.T) {
	off := func(ch string) reminders.PrefRow {
		return reminders.PrefRow{Category: "inactivity", Channel: ch, Enabled: false}
	}
	cases := []struct {
		name string
		p    reminders.Prefs
		perm bool
		want string
	}{
		{"push", prefs(true), true, ChannelPush},
		{"permission denied falls to in_app", prefs(true), false, ChannelInApp},
		{"push off falls to in_app", prefs(true, off("push")), true, ChannelInApp},
		{"all off", prefs(true, off("push"), off("in_app")), true, ChannelSkippedConsent},
		{"master off", prefs(false), true, ChannelSkippedConsent},
	}
	for _, c := range cases {
		if got := Select(c.p, "inactivity", c.perm); got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func TestBuildBulkMasterOff(t *testing.T) {
	for _, w := range BuildBulk(prefs(false)) {
		for ch, on := range w.Channels {
			if on {
				t.Errorf("%s/%s on with master off", w.WorkflowID, ch)
			}
		}
	}
	if n := len(BuildBulk(prefs(true))); n != 2 || n > MaxBulkItems {
		t.Errorf("items: %d", n)
	}
}

func TestHTTPNotifierShape(t *testing.T) {
	var path, method string
	var body map[string][]map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, method = r.URL.Path, r.Method
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &body)
	}))
	defer srv.Close()
	n := &HTTPNotifier{BaseURL: srv.URL, APIKey: os.Getenv("NOVU_TEST_KEY")}
	if err := n.BulkUpdatePreferences(context.Background(), "u1", BuildBulk(prefs(true))); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodPatch || path != "/v2/subscribers/u1/preferences/bulk" {
		t.Errorf("got %s %s", method, path)
	}
	if len(body["preferences"]) != 2 || body["preferences"][0]["workflowId"] == nil {
		t.Errorf("body: %v", body)
	}
	big := make([]WorkflowPref, MaxBulkItems+1)
	if err := n.BulkUpdatePreferences(context.Background(), "u1", big); err == nil {
		t.Error("want error over max items")
	}
}

type fakeReader struct{ p reminders.Prefs }

func (f fakeReader) Get(context.Context, string) (reminders.Prefs, error) { return f.p, nil }

type failTZ struct{ Stub }

func (failTZ) UpdateTimezone(context.Context, string, string) error { return errors.New("down") }

func TestRunTimezoneBestEffort(t *testing.T) {
	j := &Job{Notifier: failTZ{}, Prefs: fakeReader{prefs(true)}}
	if err := j.Run(context.Background(), "u1"); err != nil {
		t.Fatalf("timezone failure must not fail the job: %v", err)
	}
}

func TestFromEnvDefaultsToStub(t *testing.T) {
	t.Setenv("NOVU_API_URL", "")
	t.Setenv("NOVU_API_KEY", "")
	if _, ok := FromEnv().(Stub); !ok {
		t.Error("want Stub")
	}
}
