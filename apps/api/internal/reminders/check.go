package reminders

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

const maxCheckBodyBytes = 16 << 10

type checkRequest struct {
	Category string `json:"category"`
	Title    string `json:"title"`
	Body     string `json:"body"`
}

type checkResponse struct {
	Valid      bool            `json:"valid"`
	Violations []PushViolation `json:"violations"`
}

// Register mounts POST /api/admin/reminder-templates/check on r, which is the
// /api sub-router, behind auth.RequireAdmin.
func Register(r chi.Router, _ *app.Deps) {
	r.With(auth.RequireAdmin).Post("/admin/reminder-templates/check", checkTemplate)
}

func checkTemplate(w http.ResponseWriter, r *http.Request) {
	var req checkRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCheckBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad body"})
		return
	}
	v := ValidatePushText(req.Category, req.Title, req.Body)
	writeJSON(w, http.StatusOK, checkResponse{Valid: len(v) == 0, Violations: v})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
