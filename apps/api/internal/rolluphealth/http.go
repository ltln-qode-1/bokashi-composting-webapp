package rolluphealth

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

// IsAdmin reports whether the request comes from a signed-in admin. It is
// injected so this package does not depend on auth (auth imports app, and app
// imports this package).
type IsAdmin func(r *http.Request) bool

// Register mounts GET /health/rollups on r, the /api sub-router.
func Register(r chi.Router, m *Monitor, isAdmin IsAdmin) {
	r.Get("/health/rollups", Handler(m, isAdmin))
}

type jobBody struct {
	Job            string     `json:"job"`
	Status         Status     `json:"status"`
	LastSuccessDay *time.Time `json:"lastSuccessDay,omitempty"`
	Error          string     `json:"error,omitempty"`
}

// Handler answers with the status of every job. Error text and the last
// success day are included only for a signed-in admin; anonymous callers see
// the job name and status alone. The response is 200 whatever the status, so
// a stale job never fails a container probe.
func Handler(m *Monitor, isAdmin IsAdmin) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if m == nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "database unavailable"})
			return
		}
		statuses, err := m.Check(r.Context())
		if err != nil {
			m.log().ErrorContext(r.Context(), "rollup health route", "err", err)
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "internal"})
			return
		}
		admin := isAdmin != nil && isAdmin(r)

		overall := Healthy
		jobs := make([]jobBody, 0, len(statuses))
		for _, s := range statuses {
			if s.Status == Failing || (s.Status == Stale && overall == Healthy) {
				overall = s.Status
			}
			b := jobBody{Job: s.Job, Status: s.Status}
			if admin {
				b.LastSuccessDay, b.Error = s.LastSuccessDay, s.Error
			}
			jobs = append(jobs, b)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": overall, "jobs": jobs})
	}
}
