// Package consent serves GET and PUT /api/me/consent and the consent gate
// helper. Writes append consent_event rows and upsert consent_current in one
// transaction; a decision that does not change writes nothing.
package consent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
)

const maxBodyBytes = 1 << 10

// Purposes in the order they are written.
var Purposes = []string{"analytics", "personalization", "marketing_email", "marketing_push"}

// PurposePersonalization is the purpose that gates recommendation personalisation.
const PurposePersonalization = "personalization"

// Decision values stored in consent_event and consent_current.
const (
	Granted   = "granted"
	Rejected  = "rejected"
	Withdrawn = "withdrawn"
)

const sourceAPI = "api"

var (
	validDecisions = map[string]bool{Granted: true, Rejected: true, Withdrawn: true}
	validSources   = map[string]bool{"onboarding": true, "settings": true, "banner": true, sourceAPI: true}
)

func validPurpose(p string) bool {
	for _, q := range Purposes {
		if p == q {
			return true
		}
	}
	return false
}

// Entry is the stored decision for one purpose.
type Entry struct {
	Purpose       string
	Decision      string
	PolicyVersion string
	UpdatedAt     time.Time
}

// Change is one purpose whose decision has to be written.
type Change struct {
	Purpose  string
	Decision string
}

// Plan returns the changes needed to move current to desired under policy.
// A purpose already holding the desired decision under the same policy
// version yields no change, which is what makes a repeat PUT a no-op.
func Plan(current []Entry, desired map[string]string, policy string) []Change {
	have := make(map[string]Entry, len(current))
	for _, e := range current {
		have[e.Purpose] = e
	}
	var out []Change
	for _, p := range Purposes {
		d, ok := desired[p]
		if !ok {
			continue
		}
		if e, found := have[p]; found && e.Decision == d && e.PolicyVersion == policy {
			continue
		}
		out = append(out, Change{Purpose: p, Decision: d})
	}
	return out
}

// Repo is the persistence the handlers use.
type Repo interface {
	List(ctx context.Context, userID string) ([]Entry, error)
	// Apply writes the changes planned against the stored state, all in one
	// transaction, and returns how many purposes changed.
	Apply(ctx context.Context, userID, source, policy string, desired map[string]string) (int, error)
}

// Handler serves the /api/me/consent routes.
type Handler struct {
	Repo          Repo          // nil means no database: answer 503
	Objections    ObjectionRepo // nil means no database: answer 503
	PolicyVersion string
	Log           *slog.Logger
}

// Item is one recorded decision in the response.
type Item struct {
	Purpose       string `json:"purpose"`
	Decision      string `json:"decision"`
	PolicyVersion string `json:"policyVersion"`
	UpdatedAt     string `json:"updatedAt"`
}

// State is the GET and PUT response.
type State struct {
	PolicyVersion string `json:"policyVersion"`
	Consents      []Item `json:"consents"`
}

type putBody struct {
	PolicyVersion string            `json:"policyVersion"`
	Source        string            `json:"source"`
	AcceptAll     bool              `json:"acceptAll"`
	RejectAll     bool              `json:"rejectAll"`
	Decisions     map[string]string `json:"decisions"`
}

// Register mounts the consent routes on r, which is the /api sub-router.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{PolicyVersion: d.Config.ConsentPolicyVersion, Log: d.Logger}
	if d.DB != nil && d.Queries != nil {
		h.Repo = NewPgRepo(d.DB, d.Queries)
		h.Objections = NewPgObjectionRepo(d.DB, d.Queries)
	}
	if h.Log == nil {
		h.Log = slog.Default()
	}
	r.With(auth.RequireUser).Get("/me/consent", h.get)
	r.With(auth.RequireUser).Put("/me/consent", h.put)
	r.With(auth.RequireUser).Post("/me/objections", h.createObjection)
	r.With(auth.RequireUser).Delete("/me/objections", h.liftObjection)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Repo == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	h.respond(w, r, u.ID.String())
}

func (h *Handler) put(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Repo == nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	var body putBody
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	if body.PolicyVersion == "" {
		writeError(w, http.StatusBadRequest, "policyVersion required")
		return
	}
	source := body.Source
	if source == "" {
		source = sourceAPI
	}
	if !validSources[source] {
		writeError(w, http.StatusBadRequest, "invalid source")
		return
	}
	desired, msg := h.desired(body)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if body.PolicyVersion != h.PolicyVersion {
		writeError(w, http.StatusConflict, "policy_version_mismatch")
		return
	}
	if _, err := h.Repo.Apply(r.Context(), u.ID.String(), source, h.PolicyVersion, desired); err != nil {
		h.fail(w, r, err)
		return
	}
	h.respond(w, r, u.ID.String())
}

// desired turns the request into purpose -> decision, or returns why it is invalid.
// Exactly one of acceptAll, rejectAll and decisions must be given.
func (h *Handler) desired(b putBody) (map[string]string, string) {
	modes := 0
	if b.AcceptAll {
		modes++
	}
	if b.RejectAll {
		modes++
	}
	if len(b.Decisions) > 0 {
		modes++
	}
	if modes != 1 {
		return nil, "give exactly one of acceptAll, rejectAll or decisions"
	}
	out := map[string]string{}
	switch {
	case b.AcceptAll, b.RejectAll:
		d := Granted
		if b.RejectAll {
			d = Rejected
		}
		for _, p := range Purposes {
			out[p] = d
		}
	default:
		for p, d := range b.Decisions {
			if !validPurpose(p) {
				return nil, "unknown purpose"
			}
			if !validDecisions[d] {
				return nil, "invalid decision"
			}
			out[p] = d
		}
	}
	return out, ""
}

func (h *Handler) respond(w http.ResponseWriter, r *http.Request, userID string) {
	entries, err := h.Repo.List(r.Context(), userID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	st := State{PolicyVersion: h.PolicyVersion, Consents: make([]Item, 0, len(entries))}
	for _, e := range entries {
		st.Consents = append(st.Consents, Item{
			Purpose:       e.Purpose,
			Decision:      e.Decision,
			PolicyVersion: e.PolicyVersion,
			UpdatedAt:     e.UpdatedAt.UTC().Format(time.RFC3339),
		})
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	h.Log.Error("consent", "path", r.URL.Path, "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
