package analyticsread

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const fixturePath = "../../../../packages/contracts/fixtures/analytics-responses.json"

// strictDecode fails on a field the type does not declare.
func strictDecode(t *testing.T, name string, raw json.RawMessage, into any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// missingKeys lists the json-tagged fields of v's type that raw does not carry.
func missingKeys(t *testing.T, raw json.RawMessage, v any) []string {
	t.Helper()
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		t.Fatal(err)
	}
	var missing []string
	rt := reflect.TypeOf(v)
	for i := 0; i < rt.NumField(); i++ {
		tag := rt.Field(i).Tag.Get("json")
		if _, ok := keys[tag]; !ok {
			missing = append(missing, tag)
		}
	}
	return missing
}

func TestFixtureMatchesHandlerTypes(t *testing.T) {
	data, err := os.ReadFile(filepath.FromSlash(fixturePath))
	if err != nil {
		t.Fatal(err)
	}
	var parts map[string]json.RawMessage
	if err := json.Unmarshal(data, &parts); err != nil {
		t.Fatal(err)
	}

	var funnel Funnel
	var dropoff DropOff
	var segments SegmentCounts
	cases := []struct {
		name string
		into any
		typ  any
	}{
		{"funnel", &funnel, Funnel{}},
		{"dropoff", &dropoff, DropOff{}},
		{"segments", &segments, SegmentCounts{}},
	}
	for _, c := range cases {
		raw, ok := parts[c.name]
		if !ok {
			t.Fatalf("fixture has no %q response", c.name)
		}
		strictDecode(t, c.name, raw, c.into)
		if m := missingKeys(t, raw, c.typ); len(m) > 0 {
			t.Errorf("%s: fixture is missing fields %v", c.name, m)
		}
	}

	var steps, rows []json.RawMessage
	_ = json.Unmarshal(mustField(t, parts["funnel"], "steps"), &steps)
	_ = json.Unmarshal(mustField(t, parts["dropoff"], "rows"), &rows)
	for i, raw := range steps {
		if m := missingKeys(t, raw, StepRow{}); len(m) > 0 {
			t.Errorf("funnel.steps[%d]: missing fields %v", i, m)
		}
	}
	for i, raw := range rows {
		if m := missingKeys(t, raw, DropOffRow{}); len(m) > 0 {
			t.Errorf("dropoff.rows[%d]: missing fields %v", i, m)
		}
	}

	for i, s := range funnel.Steps {
		if s.Completed > s.Entered {
			t.Errorf("funnel.steps[%d]: completed above entered", i)
		}
		if s.Conversion != nil && (*s.Conversion < 0 || *s.Conversion > 1) {
			t.Errorf("funnel.steps[%d]: conversion outside 0..1", i)
		}
	}
	for _, name := range Segments {
		if _, ok := segments.Counts[name]; !ok {
			t.Errorf("segments.counts: %q missing", name)
		}
	}
	for key := range segments.DayBasisCounts {
		known := false
		for _, b := range DayBases {
			known = known || b == key
		}
		if !known {
			t.Errorf("segments.dayBasisCounts: unknown day basis %q", key)
		}
	}
}

func mustField(t *testing.T, raw json.RawMessage, name string) json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m[name]
}
