package gamification

import (
	"encoding/json"
	"strings"
)

// Violation is one validation failure with an RFC 6901 JSON Pointer into the
// rule body.
type Violation struct {
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

// authoringKeys are documentation-only top-level keys that fixtures carry and
// that are never stored.
var authoringKeys = []string{"_source", "_notes"}

// StripAuthoring removes _source and _notes from a rule body before storage.
func StripAuthoring(raw []byte) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	for _, k := range authoringKeys {
		delete(m, k)
	}
	return json.Marshal(m)
}

// ValidateBody strips authoring keys, decodes the body strictly and validates
// it (V1-V9), returning the stored form and RFC 6901 pointers for failures.
func ValidateBody(raw []byte) ([]byte, []Violation) {
	clean, err := StripAuthoring(raw)
	if err != nil {
		return nil, []Violation{{Pointer: "", Message: "body is not a JSON object"}}
	}
	if _, ce := ParseRuleBody(clean); ce != nil {
		out := make([]Violation, 0, len(ce.Details))
		for _, d := range ce.Details {
			out = append(out, Violation{Pointer: pointerOf(d.Path), Message: d.Message})
		}
		return nil, out
	}
	return clean, nil
}

// pointerOf converts a "body.a.b" path to the RFC 6901 pointer "/a/b".
func pointerOf(path string) string {
	path = strings.TrimPrefix(path, "body")
	if path == "" {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(path, "."), ".")
	for i, p := range parts {
		p = strings.ReplaceAll(p, "~", "~0")
		parts[i] = strings.ReplaceAll(p, "/", "~1")
	}
	return "/" + strings.Join(parts, "/")
}
