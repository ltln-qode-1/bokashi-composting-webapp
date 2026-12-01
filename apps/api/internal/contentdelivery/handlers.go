// Package contentdelivery serves published content to learners: the bundle,
// tutorials and FAQs under /api/content. The routes are public and read no
// user id, cookie or consent. Every caller is treated as a learner, so the
// role guard's rule for reads (published only) always applies, and drafts,
// scheduled and archived versions never leave this package.
package contentdelivery

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentbundle"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentguard"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/faqs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
)

// DefaultLocale is the locale served when none is requested.
const DefaultLocale = "en"

// Locales are the locales a learner may ask for.
var Locales = map[string]bool{"en": true, "vi": true}

// Handler serves the learner content routes.
type Handler struct {
	Store Store
	Log   *slog.Logger
}

// Register mounts the routes on the /api router.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if d.DB != nil { // keep the interface nil, not a typed nil pointer
		h.Store = PgStore{DB: d.DB}
	}
	h.Routes(r)
}

func (h *Handler) Routes(r chi.Router) {
	r.Get("/content/bundle", h.bundle)
	r.Get("/content/tutorials", h.tutorials)
	r.Get("/content/tutorials/{slug}", h.tutorial)
	r.Get("/content/faqs", h.faqs)
	r.Get("/content/faqs/{slug}", h.faq)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, ErrNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if h.Log != nil {
		h.Log.ErrorContext(r.Context(), "content delivery request failed", "err", err)
	}
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
}

// ready answers 503 when no database is configured.
func (h *Handler) ready(w http.ResponseWriter) bool {
	if h.Store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "content unavailable"})
		return false
	}
	return true
}

// guard applies the role guard's read rule for an anonymous caller. A
// non-published-only answer would mean the rule changed under us, so it is
// refused rather than served.
func guard(w http.ResponseWriter, c contentguard.Collection) bool {
	a := contentguard.Rule(contentguard.RoleLearner, c, contentguard.ActionRead)
	if !a.Allowed || !a.PublishedOnly {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": contentguard.CodeForbiddenRole})
		return false
	}
	return true
}

// locale reads ?locale=, defaulting to DefaultLocale. It answers 400 itself
// when the value is not a supported locale.
func locale(w http.ResponseWriter, r *http.Request) (string, bool) {
	q := r.URL.Query()
	if !q.Has("locale") {
		return DefaultLocale, true
	}
	l := q.Get("locale")
	if !Locales[l] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown locale"})
		return "", false
	}
	return l, true
}

// etagMatches reports whether an If-None-Match header names etag, using the
// weak comparison If-None-Match calls for.
func etagMatches(header, etag string) bool {
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "*" || strings.TrimPrefix(part, "W/") == etag {
			return true
		}
	}
	return false
}

func (h *Handler) bundle(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) {
		return
	}
	loc, ok := locale(w, r)
	if !ok {
		return
	}
	b, err := h.Store.LatestBundle(r.Context(), loc)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	etag := contentbundle.Built{Checksum: b.Checksum}.ETag()
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b.Body)
}

func (h *Handler) tutorials(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) || !guard(w, contentguard.CollectionTutorials) {
		return
	}
	if _, ok := locale(w, r); !ok {
		return
	}
	vs, err := h.Store.Tutorials(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := contentbundle.FromVersions(vs, nil).Tutorials
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) tutorial(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) || !guard(w, contentguard.CollectionTutorials) {
		return
	}
	if _, ok := locale(w, r); !ok {
		return
	}
	v, err := h.Store.Tutorial(r.Context(), chi.URLParam(r, "slug"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := contentbundle.FromVersions([]tutorials.Version{v}, nil).Tutorials
	if len(items) == 0 {
		h.fail(w, r, ErrNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, items[0])
}

func (h *Handler) faqs(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) || !guard(w, contentguard.CollectionFAQs) {
		return
	}
	if _, ok := locale(w, r); !ok {
		return
	}
	vs, err := h.Store.FAQs(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := contentbundle.FromVersions(nil, vs).FAQs
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) faq(w http.ResponseWriter, r *http.Request) {
	if !h.ready(w) || !guard(w, contentguard.CollectionFAQs) {
		return
	}
	if _, ok := locale(w, r); !ok {
		return
	}
	v, err := h.Store.FAQ(r.Context(), chi.URLParam(r, "slug"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	items := contentbundle.FromVersions(nil, []faqs.Version{v}).FAQs
	if len(items) == 0 {
		h.fail(w, r, ErrNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-cache")
	writeJSON(w, http.StatusOK, items[0])
}
