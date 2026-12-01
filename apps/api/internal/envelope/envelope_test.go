package envelope

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/events"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// mutate returns the step-completed fixture with edits applied; a nil value
// deletes the key.
func mutate(t *testing.T, edits map[string]any) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(fixture(t, "step-completed.json"), &doc); err != nil {
		t.Fatal(err)
	}
	for k, v := range edits {
		if v == nil {
			delete(doc, k)
		} else {
			doc[k] = v
		}
	}
	b, _ := json.Marshal(doc)
	return b
}

func TestFixtures(t *testing.T) {
	for _, name := range []string{"step-completed.json", "retry-same-event-id.json", "page-view.json"} {
		t.Run(name, func(t *testing.T) {
			if _, err := Validate(fixture(t, name)); err != nil {
				t.Fatalf("want valid, got %v", err)
			}
		})
	}

	// EI-20: the original and its retry carry the same event id and are both valid envelopes.
	a, errA := Validate(fixture(t, "step-completed.json"))
	b, errB := Validate(fixture(t, "retry-same-event-id.json"))
	if errA != nil || errB != nil || a.EventID != b.EventID {
		t.Fatalf("EI-20: retry must validate with the same eventId: %v %v", errA, errB)
	}
	if a.EventName != events.EventStepComplete {
		t.Fatalf("event name = %q", a.EventName)
	}
}

func TestInvalidFixtureMissingTimezone(t *testing.T) { // EI-21
	_, err := Validate(fixture(t, "invalid-missing-tz.json"))
	var errs Errors
	if e, ok := err.(Errors); ok {
		errs = e
	}
	if len(errs) != 1 || errs[0].Field != "timezone" || errs[0].Rule != RuleRequired {
		t.Fatalf("want a single timezone/required error, got %v", err)
	}
}

func TestTimezoneIANA(t *testing.T) { // EI-22, EI-23
	if !timezonePattern.MatchString("Mars/Olympus") {
		t.Fatal("precondition: shape pattern alone must accept Mars/Olympus")
	}
	if IsIANAZone("Mars/Olympus") {
		t.Fatal("EI-22: Mars/Olympus must fail the IANA membership check")
	}
	_, err := Validate(mutate(t, map[string]any{"timezone": "Mars/Olympus"}))
	errs, _ := err.(Errors)
	if len(errs) != 1 || errs[0].Rule != RuleIANA {
		t.Fatalf("EI-23: want timezone/iana error, got %v", err)
	}
	for _, ok := range []string{"UTC", "Asia/Ho_Chi_Minh", "America/Argentina/Buenos_Aires", "Etc/GMT+5"} {
		if !IsIANAZone(ok) {
			t.Errorf("%s should be a valid zone", ok)
		}
	}
	for _, bad := range []string{"", "Local", "utc", "Asia/Saigon/../x"} {
		if IsIANAZone(bad) {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestInvalidCases(t *testing.T) {
	cases := []struct {
		name  string
		edits map[string]any
		field string
		rule  string
	}{
		{"missing eventId", map[string]any{"eventId": nil}, "eventId", RuleRequired},
		{"eventId not a uuid", map[string]any{"eventId": "not-a-uuid"}, "eventId", RulePattern},
		{"eventId wrong type", map[string]any{"eventId": 42}, "eventId", RuleType},
		{"unknown event name", map[string]any{"eventName": "made_up"}, "eventName", RuleEnum},
		{"target not allowed for event", map[string]any{"featureTarget": "FAQ_1_Smell"}, "featureTarget", RuleEnum},
		{"missing required target", map[string]any{"featureTarget": nil}, "featureTarget", RuleEnum},
		{"occurredAt without offset", map[string]any{"occurredAt": "2026-03-14T08:30:00"}, "occurredAt", RulePattern},
		{"occurredAt impossible date", map[string]any{"occurredAt": "2026-13-45T08:30:00Z"}, "occurredAt", RulePattern},
		{"timezone wrong shape", map[string]any{"timezone": "+07:00"}, "timezone", RulePattern},
		{"missing sessionId", map[string]any{"sessionId": nil}, "sessionId", RuleRequired},
		{"short sessionId", map[string]any{"sessionId": "abc"}, "sessionId", RulePattern},
		{"unsupported schemaVersion", map[string]any{"schemaVersion": "2"}, "schemaVersion", RuleEnum},
		{"unknown field", map[string]any{"email": "a@b.c"}, "email", RuleUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Validate(mutate(t, tc.edits))
			errs, ok := err.(Errors)
			if !ok {
				t.Fatalf("want Errors, got %v", err)
			}
			for _, fe := range errs {
				if fe.Field == tc.field && fe.Rule == tc.rule {
					return
				}
			}
			t.Fatalf("want %s/%s, got %v", tc.field, tc.rule, errs)
		})
	}
}

func TestMalformedJSON(t *testing.T) {
	for _, in := range []string{"", "{", "[]", "null"} {
		if _, err := Validate([]byte(in)); err == nil || strings.Contains(err.Error(), "<nil>") {
			t.Errorf("%q should be rejected", in)
		}
	}
}
