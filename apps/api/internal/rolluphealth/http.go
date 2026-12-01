package rolluphealth

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

// Register mounts GET /health/rollups on r, the /api sub-router.
func Register(r chi.Router, d *app.Deps) {
	r.Get("/health/rollups", Handler(d.RollupHealth))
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
func Handler(m *Monitor) http.HandlerFunc {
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
		u, ok := auth.UserFrom(r.Context())
		admin := ok && u.IsAdmin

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
