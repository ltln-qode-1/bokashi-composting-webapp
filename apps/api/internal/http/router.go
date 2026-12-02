// Package http wires the chi router: shared middleware, /healthz, and the
// /api sub-router that each feature package fills through its Register func.
//
// Feature milestones should not need to edit this file: add routes in
// internal/auth, internal/events or internal/analytics instead.
package http

import (
	"encoding/json"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/analytics"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/analyticsread"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/bundle"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentdelivery"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentguard"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentpublish"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/events"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/gamification"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/ingest"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/learner"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/recevaluation"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/recommendations"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/novusync"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminders"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/segmentdaily"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/rolluphealth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/streakclose"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/faqs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/users"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/progress"
)

// NewRouter builds the HTTP handler for the API.
func NewRouter(d *app.Deps) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(requestLogger(d.Logger))
	r.Use(middleware.Recoverer)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})

	// The Next.js proxy forwards /api/* unchanged, so paths here match
	// packages/contracts/openapi.yaml.
	r.Route("/api", func(api chi.Router) {
		api.Use(auth.LoadSession(d))
		auth.Register(api, d)
		events.Register(api, d)
		ingest.Register(api, d)
		analytics.Register(api, d)
		users.Register(api, d)
		progress.Register(api, d)
		learner.Register(api, d)
		bundle.Register(api, d)
		consent.Register(api, d)
		recommendations.Register(api, d)
		recevaluation.Register(api, d)
		reminders.Register(api, d)
		reminders.RegisterRules(api, d)
		reminders.RegisterPrefs(api, d, novusync.AfterSave(d))
		streakclose.Register(api, d)
		gamification.RegisterAdmin(api, d)
		tutorials.Register(api, d)
		faqs.Register(api, d)
		contentdelivery.Register(api, d)
		if guarded := contentguard.Register(api, d); guarded != nil {
			tutorials.RegisterRollback(guarded, d)
			contentpublish.Register(guarded, d)
		}
		analyticsread.Register(api, d)
		rolluphealth.Register(api, d.RollupHealth, func(r *http.Request) bool {
			u, ok := auth.UserFrom(r.Context())
			return ok && u.IsAdmin
		})
	})

	segmentdaily.RegisterInternal(r, d)

	r.NotFound(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
	})

	return r
}
