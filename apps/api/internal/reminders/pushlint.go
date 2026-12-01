package reminders

import (
	"regexp"
	"sort"
	"strings"
)

// Push text limits and vocabulary. Every tunable lives here, next to the
// lifecycle thresholds in config.go.
const (
	// MaxPushBytes caps title plus body, in UTF-8 bytes.
	MaxPushBytes = 1024

	CategoryIncompleteStep = "incomplete_step"
	CategoryInactivity     = "inactivity"
)

// Violation codes returned by ValidatePushText.
const (
	ViolationInvalidCategory           = "invalid_category"
	ViolationNonAllowlistedPlaceholder = "non_allowlisted_placeholder"
	ViolationTextTooLong               = "text_too_long"
	ViolationEmptyText                 = "empty_text"
)

// pushCategories are the reminder categories a template may belong to.
var pushCategories = map[string]bool{
	CategoryIncompleteStep: true,
	CategoryInactivity:     true,
}

// lockScreenPlaceholders is the allowlist of {{placeholders}} that may appear
// in text shown on a locked screen: none of them carries personal data beyond
// a first name or reveals account state.
var lockScreenPlaceholders = map[string]bool{
	"first_name": true,
	"step_name":  true,
	"step_index": true,
	"app_name":   true,
}

var placeholderRe = regexp.MustCompile(`\{\{([^{}]*)\}\}`)

// PushViolation is one reason a push template was rejected.
type PushViolation struct {
	Code   string `json:"code"`
	Field  string `json:"field,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// ValidatePushText checks a push template and returns every violation found,
// in a stable order. An empty result means the template may be sent. It is a
// pure function: no I/O, no clock.
func ValidatePushText(category, title, body string) []PushViolation {
	out := []PushViolation{}

	if !pushCategories[category] {
		out = append(out, PushViolation{Code: ViolationInvalidCategory, Field: "category", Detail: category})
	}
	if strings.TrimSpace(title) == "" || strings.TrimSpace(body) == "" {
		out = append(out, PushViolation{Code: ViolationEmptyText})
	}
	if n := len(title) + len(body); n > MaxPushBytes {
		out = append(out, PushViolation{Code: ViolationTextTooLong, Detail: "title and body exceed the byte limit"})
	}

	bad := map[string]string{} // placeholder name -> first field it appears in
	for _, f := range []struct{ name, text string }{{"title", title}, {"body", body}} {
		for _, m := range placeholderRe.FindAllStringSubmatch(f.text, -1) {
			name := strings.TrimSpace(m[1])
			if _, seen := bad[name]; !lockScreenPlaceholders[name] && !seen {
				bad[name] = f.name
			}
		}
	}
	names := make([]string, 0, len(bad))
	for n := range bad {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		out = append(out, PushViolation{Code: ViolationNonAllowlistedPlaceholder, Field: bad[n], Detail: n})
	}
	return out
}
