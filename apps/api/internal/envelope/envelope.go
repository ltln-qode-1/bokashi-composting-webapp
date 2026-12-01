// Package envelope validates the event envelope used by ingestion. It is pure:
// no database, no HTTP, no clock.
//
// JSON Schema treats "format" as an annotation by default, so every string
// rule here is an explicit pattern that is asserted. The timezone additionally
// has to be a real IANA zone: the shape pattern alone accepts "Mars/Olympus".
package envelope

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata" // embed the zone database so the IANA check does not depend on the host

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/events"
)

// Rule names reported in FieldError.Rule.
const (
	RuleRequired = "required"
	RuleType     = "type"
	RulePattern  = "pattern"
	RuleEnum     = "enum"
	RuleIANA     = "iana"
	RuleUnknown  = "unknown_field"
)

// SchemaVersion is the only envelope version accepted.
const SchemaVersion = "1"

var (
	eventIDPattern   = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	occurredPattern  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})$`)
	sessionPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	versionPattern   = regexp.MustCompile(`^[0-9]+$`)
	timezonePattern  = regexp.MustCompile(`^(UTC|[A-Z][A-Za-z_]+(/[A-Za-z0-9_+-]+){1,2})$`)
	knownFieldsOrder = []string{"schemaVersion", "eventId", "eventName", "featureTarget", "occurredAt", "timezone", "sessionId"}
)

// FieldError is one violated rule on one envelope field.
type FieldError struct {
	Field string
	Rule  string
	Msg   string
}

func (e FieldError) Error() string { return fmt.Sprintf("%s: %s (%s)", e.Field, e.Msg, e.Rule) }

// Errors collects every violation found in one envelope.
type Errors []FieldError

func (e Errors) Error() string {
	parts := make([]string, len(e))
	for i, fe := range e {
		parts[i] = fe.Error()
	}
	return strings.Join(parts, "; ")
}

// Has reports whether a violation exists on field.
func (e Errors) Has(field string) bool {
	for _, fe := range e {
		if fe.Field == field {
			return true
		}
	}
	return false
}

// Envelope is a validated event envelope.
type Envelope struct {
	SchemaVersion string
	EventID       string
	EventName     events.EventType
	FeatureTarget string
	OccurredAt    time.Time
	Timezone      string
	SessionID     string
}

// Validate checks one JSON envelope. On failure the error is an Errors value
// listing every violated field; malformed JSON returns a plain error.
func Validate(raw []byte) (Envelope, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return Envelope{}, fmt.Errorf("envelope: invalid JSON: %w", err)
	}
	if doc == nil {
		return Envelope{}, errors.New("envelope: body must be a JSON object")
	}

	var errs Errors
	fail := func(field, rule, msg string) { errs = append(errs, FieldError{field, rule, msg}) }

	for k := range doc {
		if !contains(knownFieldsOrder, k) {
			fail(k, RuleUnknown, "field is not part of the envelope")
		}
	}

	// str returns the string value of a field and whether it is usable.
	str := func(field string, required bool) (string, bool) {
		v, ok := doc[field]
		if !ok || v == nil {
			if required {
				fail(field, RuleRequired, "field is required")
			}
			return "", false
		}
		s, isStr := v.(string)
		if !isStr {
			fail(field, RuleType, "must be a string")
			return "", false
		}
		return s, true
	}
	pattern := func(field string, re *regexp.Regexp, s string) bool {
		if !re.MatchString(s) {
			fail(field, RulePattern, "does not match "+re.String())
			return false
		}
		return true
	}

	var env Envelope

	if s, ok := str("schemaVersion", true); ok && pattern("schemaVersion", versionPattern, s) {
		if s != SchemaVersion {
			fail("schemaVersion", RuleEnum, "unsupported version "+s)
		}
		env.SchemaVersion = s
	}
	if s, ok := str("eventId", true); ok && pattern("eventId", eventIDPattern, s) {
		env.EventID = s
	}
	if s, ok := str("eventName", true); ok {
		if contains(eventNames(), s) {
			env.EventName = events.EventType(s)
		} else {
			fail("eventName", RuleEnum, "unknown event name "+s)
		}
	}
	if s, ok := str("featureTarget", false); ok {
		env.FeatureTarget = s
	}
	// The event/target pairing is the contract in events.json.
	if env.EventName != "" && !errs.Has("featureTarget") && !events.Valid(string(env.EventName), env.FeatureTarget) {
		fail("featureTarget", RuleEnum, "target not allowed for event "+string(env.EventName))
	}
	if s, ok := str("occurredAt", true); ok && pattern("occurredAt", occurredPattern, s) {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			fail("occurredAt", RulePattern, "not a real timestamp")
		} else {
			env.OccurredAt = t
		}
	}
	if s, ok := str("timezone", true); ok && pattern("timezone", timezonePattern, s) {
		if !IsIANAZone(s) {
			fail("timezone", RuleIANA, s+" is not an IANA time zone")
		} else {
			env.Timezone = s
		}
	}
	if s, ok := str("sessionId", true); ok && pattern("sessionId", sessionPattern, s) {
		env.SessionID = s
	}

	if len(errs) > 0 {
		return Envelope{}, errs
	}
	return env, nil
}

// IsIANAZone reports whether name is a zone in the IANA database. It rejects
// the special names time.LoadLocation would otherwise accept ("" and "Local").
func IsIANAZone(name string) bool {
	if name == "" || name == "Local" {
		return false
	}
	_, err := time.LoadLocation(name)
	return err == nil
}

func eventNames() []string {
	names := make([]string, len(events.EventTypes))
	for i, t := range events.EventTypes {
		names[i] = string(t)
	}
	return names
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
