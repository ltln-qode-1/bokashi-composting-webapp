package gamification

import (
	"strings"
	"testing"
)

func TestValidateBodyRejects(t *testing.T) {
	const base = `"id":"r","version":1,"dsl":"1","kind":"badge","event":"e",` +
		`"condition":{"type":"count","metric":"count","min":1},` +
		`"reward":{"type":"badge","badgeId":"b"},"repeatability":"once"`
	tests := []struct {
		name, body, pointer, msg string
	}{
		{"V1 unknown kind", `{"id":"r","dsl":"1","kind":"x","event":"e","condition":{"type":"count","metric":"count","min":1},"reward":{"type":"badge","badgeId":"b"},"repeatability":"once"}`, "/kind", "unknown kind"},
		{"V2 unknown field", `{` + base + `,"extra":1}`, "", "unknown field"},
		{"V3 window reversed", `{"id":"r","version":1,"dsl":"1","kind":"challenge","event":"e","condition":{"type":"count","metric":"count","min":1},"window":{"startsAt":"2026-02-01T00:00:00Z","endsAt":"2026-01-01T00:00:00Z"},"reward":{"type":"badge","badgeId":"b"},"repeatability":"once"}`, "/window", "after startsAt"},
		{"V3 window too long", `{"id":"r","version":1,"dsl":"1","kind":"challenge","event":"e","condition":{"type":"count","metric":"count","min":1},"window":{"startsAt":"2026-01-01T00:00:00Z","endsAt":"2027-02-01T00:00:00Z"},"reward":{"type":"badge","badgeId":"b"},"repeatability":"once"}`, "/window", "at most 366"},
		{"V4 tag lost on step", `{"id":"r","version":1,"dsl":"1","kind":"badge","filter":{"tags":["t"]},"condition":{"type":"sequence","steps":[{"event":"a","filter":{"tags":["t"]}},{"event":"b"}]},"reward":{"type":"badge","badgeId":"b"},"repeatability":"once"}`, "/filter/tags", "tag filter"},
		{"V5 nested composite", `{"id":"r","version":1,"dsl":"1","kind":"badge","event":"e","condition":{"type":"all","children":[{"type":"any","children":[{"type":"count","metric":"count","min":1}]}]},"reward":{"type":"badge","badgeId":"b"},"repeatability":"once"}`, "/condition/children", "nested"},
		{"V6 once_per_window badge", `{"id":"r","version":1,"dsl":"1","kind":"badge","event":"e","condition":{"type":"count","metric":"count","min":1},"reward":{"type":"badge","badgeId":"b"},"repeatability":"once_per_window"}`, "/repeatability", "once_per_window"},
		{"V7 points range", `{"id":"r","version":1,"dsl":"1","kind":"badge","event":"e","condition":{"type":"count","metric":"count","min":1},"reward":{"type":"points","points":0},"repeatability":"once"}`, "/reward/points", "points"},
		{"V8 dsl other than 1", `{"id":"r","version":1,"dsl":"2","kind":"badge","event":"e","condition":{"type":"count","metric":"count","min":1},"reward":{"type":"badge","badgeId":"b"},"repeatability":"once"}`, "/dsl", "unsupported dsl"},
		{"V9 freezes deferred", `{"id":"r","version":1,"dsl":"1","kind":"streak","event":"e","condition":{"type":"consecutive_days","days":3,"grace":{"mode":"pre_equipped_token"}},"streak":{"graceHours":0,"tzSource":"account"},"reward":{"type":"points","points":1},"repeatability":"once_per_window"}`, "/condition/grace", "freezes deferred"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stored, vs := ValidateBody([]byte(tc.body))
			if stored != nil || len(vs) != 1 {
				t.Fatalf("stored=%s violations=%+v", stored, vs)
			}
			if vs[0].Pointer != tc.pointer || !strings.Contains(vs[0].Message, tc.msg) {
				t.Fatalf("got %+v, want pointer %q msg %q", vs[0], tc.pointer, tc.msg)
			}
		})
	}
}

func TestValidateBodyStripsAuthoringKeys(t *testing.T) {
	body := `{"_source":"s","_notes":"n","id":"first-tutorial-badge","version":1,"dsl":"1","kind":"badge","event":"e",` +
		`"condition":{"type":"count","metric":"count","min":1},"reward":{"type":"badge","badgeId":"b"},"repeatability":"once"}`
	stored, vs := ValidateBody([]byte(body))
	if len(vs) != 0 {
		t.Fatalf("violations = %+v", vs)
	}
	if strings.Contains(string(stored), "_source") || strings.Contains(string(stored), "_notes") {
		t.Fatalf("stored = %s", stored)
	}
}

func TestV4KeepsTagOnEveryStep(t *testing.T) {
	r := lifeboatRule(0)
	r.Filter = &Filter{Tags: []string{"t"}}
	for i := range r.Condition.Steps {
		r.Condition.Steps[i].Filter.Tags = []string{"t"}
	}
	if err := Validate(r); err != nil {
		t.Fatalf("tagged steps: %v", err)
	}
}
