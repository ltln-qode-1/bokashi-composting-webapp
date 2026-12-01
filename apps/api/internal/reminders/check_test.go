package reminders

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckTemplateHandler(t *testing.T) {
	cases := []struct {
		name       string
		body       string
		wantStatus int
		wantSubstr string
	}{
		{"valid", `{"category":"inactivity","title":"Chào","body":"Hi {{first_name}}"}`, 200, `"valid":true`},
		{"violation", `{"category":"tutorial_progress","title":"a","body":"b"}`, 200, `"invalid_category"`},
		{"bad json", `{`, 400, "bad body"},
		{"unknown field", `{"category":"inactivity","x":1}`, 400, "bad body"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			checkTemplate(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body)))
			if rec.Code != tc.wantStatus || !strings.Contains(rec.Body.String(), tc.wantSubstr) {
				t.Fatalf("got %d %s", rec.Code, rec.Body.String())
			}
		})
	}
}
