package reminders

import (
	"strings"
	"testing"
)

func TestValidatePushText(t *testing.T) {
	cases := []struct {
		name            string
		category        string
		title, body     string
		wantCodes       []string
		wantPlaceholder string
	}{
		{"incomplete step ok", CategoryIncompleteStep, "Tiếp tục thiết lập", "Chào {{first_name}}, còn bước {{step_name}}.", nil, ""},
		{"inactivity ok, spaced placeholder", CategoryInactivity, "Nhớ thùng ủ", "{{ first_name }} ơi, quay lại nhé.", nil, ""},
		{"no placeholders ok", CategoryInactivity, "Nhớ thùng ủ", "Quay lại nhé.", nil, ""},
		{"unknown placeholder in body", CategoryInactivity, "Chào", "Email {{email}}", []string{ViolationNonAllowlistedPlaceholder}, "email"},
		{"unknown placeholder in title", CategoryInactivity, "{{user_id}}", "ok", []string{ViolationNonAllowlistedPlaceholder}, "user_id"},
		{"old fixture category", "tutorial_progress", "Chào", "ok", []string{ViolationInvalidCategory}, ""},
		{"empty category", "", "Chào", "ok", []string{ViolationInvalidCategory}, ""},
		{"empty body", CategoryInactivity, "Chào", "  ", []string{ViolationEmptyText}, ""},
		{"exactly at limit", CategoryInactivity, "a", strings.Repeat("b", MaxPushBytes-1), nil, ""},
		{"one byte over", CategoryInactivity, "a", strings.Repeat("b", MaxPushBytes), []string{ViolationTextTooLong}, ""},
		{"limit counts bytes not runes", CategoryInactivity, "t", strings.Repeat("ế", 400), []string{ViolationTextTooLong}, ""},
		{"several problems", "x", "{{a}}", strings.Repeat("b", MaxPushBytes), []string{ViolationInvalidCategory, ViolationTextTooLong, ViolationNonAllowlistedPlaceholder}, "a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ValidatePushText(tc.category, tc.title, tc.body)
			if len(got) != len(tc.wantCodes) {
				t.Fatalf("got %+v, want codes %v", got, tc.wantCodes)
			}
			for i, c := range tc.wantCodes {
				if got[i].Code != c {
					t.Errorf("violation %d = %q, want %q", i, got[i].Code, c)
				}
			}
			if tc.wantPlaceholder != "" && got[len(got)-1].Detail != tc.wantPlaceholder {
				t.Errorf("placeholder detail = %q, want %q", got[len(got)-1].Detail, tc.wantPlaceholder)
			}
		})
	}
}
