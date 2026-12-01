// Package bundle serves GET /api/config/bundle: the live content bundle with a
// strong ETag, schemaVersion and minClientVersion. It answers 304 on a
// matching If-None-Match, refuses clients below minClientVersion with 426,
// rate-limits each client address to one fetch per polling floor, and serves
// the last activated version when the live one cannot be loaded.
package bundle

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/configver"
)

const (
	// ConfigKey is the config_versions key that holds the client bundle.
	ConfigKey = "content_bundle"
	// DefaultPollFloor is the starting polling floor (inferred, not confirmed).
	DefaultPollFloor = time.Hour

	// ClientVersionHeader carries the client's own version; the clientVersion
	// query parameter is accepted as an alternative.
	ClientVersionHeader = "X-Client-Version"
	// SourceHeader says which version served the response: live or last-activated.
	SourceHeader = "X-Config-Source"

	SourceLive          = "live"
	SourceLastActivated = "last-activated"

	maxTracked = 10000
)

// Bundle is one activated config version, already parsed.
type Bundle struct {
	Version          int
	SchemaVersion    int
	MinClientVersion string
	Content          json.RawMessage
}

// Source loads bundles. Live returns the version currently live;
// LastActivated returns the most recently activated one, live or archived.
// Both return ErrNotFound when there is no such version.
type Source interface {
	Live(ctx context.Context) (Bundle, error)
	LastActivated(ctx context.Context) (Bundle, error)
}

var (
	ErrNotFound   = errors.New("bundle: no such version")
	ErrBadBundle  = errors.New("bundle: body is not a valid bundle")
	ErrBadVersion = errors.New("bundle: not a dotted numeric version")
)

// Parse reads schemaVersion and minClientVersion out of a stored body.
// schemaVersion must be a positive integer; minClientVersion is optional and
// defaults to 0.0.0 (every client).
func Parse(version int, body []byte) (Bundle, error) {
	var head struct {
		SchemaVersion    int    `json:"schemaVersion"`
		MinClientVersion string `json:"minClientVersion"`
	}
	if err := json.Unmarshal(body, &head); err != nil || head.SchemaVersion < 1 {
		return Bundle{}, ErrBadBundle
	}
	min := head.MinClientVersion
	if min == "" {
		min = "0.0.0"
	}
	if _, err := ParseVersion(min); err != nil {
		return Bundle{}, ErrBadBundle
	}
	return Bundle{Version: version, SchemaVersion: head.SchemaVersion, MinClientVersion: min, Content: body}, nil
}

// ParseVersion reads "1", "1.2" or "1.2.3" into [major, minor, patch].
func ParseVersion(s string) ([3]int, error) {
	var out [3]int
	parts := strings.Split(strings.TrimSpace(s), ".")
	if len(parts) > 3 {
		return out, ErrBadVersion
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p != strconv.Itoa(n) {
			return out, ErrBadVersion
		}
		out[i] = n
	}
	return out, nil
}

// Below reports whether client is older than min. Both must parse.
func Below(client, min string) (bool, error) {
	c, err := ParseVersion(client)
	if err != nil {
		return false, err
	}
	m, err := ParseVersion(min)
	if err != nil {
		return false, err
	}
	for i := range c {
		if c[i] != m[i] {
			return c[i] < m[i], nil
		}
	}
	return false, nil
}

// response is the wire body. Field order is fixed so the ETag is stable.
type response struct {
	Version          int             `json:"version"`
	SchemaVersion    int             `json:"schemaVersion"`
	MinClientVersion string          `json:"minClientVersion"`
	Content          json.RawMessage `json:"content"`
}

// ETag returns the strong validator of a bundle: the SHA-256 of the exact
// response body, quoted.
func ETag(body []byte) string { return `"` + configver.HashBody(body) + `"` }

// Handler serves the bundle endpoint.
type Handler struct {
	Source Source
	Log    *slog.Logger
	// PollFloor is the minimum gap between two fetches from one client
	// address. Zero or negative falls back to DefaultPollFloor.
	PollFloor time.Duration
	Now       func() time.Time

	mu   sync.Mutex
	last map[string]time.Time
}

// Register mounts GET /api/config/bundle. It is public: the bundle holds
// tutorial content, not user data, and the login screen needs it too.
func Register(api chi.Router, d *app.Deps) {
	if d.DB == nil {
		return
	}
	h := &Handler{Source: &PgSource{DB: d.DB}, Log: d.Logger, PollFloor: d.Config.BundlePollFloor}
	api.Get("/config/bundle", h.ServeHTTP)
}

func (h *Handler) floor() time.Duration {
	if h.PollFloor <= 0 {
		return DefaultPollFloor
	}
	return h.PollFloor
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// retryAfter returns how long key must still wait; zero means it may fetch.
func (h *Handler) retryAfter(key string, now time.Time) time.Duration {
	h.mu.Lock()
	defer h.mu.Unlock()
	if at, ok := h.last[key]; ok {
		if wait := h.floor() - now.Sub(at); wait > 0 {
			return wait
		}
	}
	return 0
}

func (h *Handler) record(key string, now time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == nil {
		h.last = map[string]time.Time{}
	}
	if len(h.last) >= maxTracked {
		for k, at := range h.last {
			if now.Sub(at) >= h.floor() {
				delete(h.last, k)
			}
		}
		if len(h.last) >= maxTracked {
			clear(h.last)
		}
	}
	h.last[key] = now
}

func clientKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// load returns the live bundle, or the last activated one when live is
// unavailable for any reason (missing, unreadable, malformed).
func (h *Handler) load(ctx context.Context) (Bundle, string, error) {
	b, err := h.Source.Live(ctx)
	if err == nil {
		return b, SourceLive, nil
	}
	if ctx.Err() != nil {
		return Bundle{}, "", ctx.Err()
	}
	if h.Log != nil {
		h.Log.Warn("live config bundle unavailable, serving last activated", "err", err)
	}
	b, err = h.Source.LastActivated(ctx)
	if err != nil {
		return Bundle{}, "", err
	}
	return b, SourceLastActivated, nil
}

// ServeHTTP implements the endpoint. Order: client version (400), polling
// floor (429), load (503), minClientVersion (426), If-None-Match (304), 200.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	client := r.Header.Get(ClientVersionHeader)
	if client == "" {
		client = r.URL.Query().Get("clientVersion")
	}
	if _, err := ParseVersion(client); client == "" || err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "client_version_required"})
		return
	}

	now := h.now()
	key := clientKey(r)
	if wait := h.retryAfter(key, now); wait > 0 {
		secs := int((wait + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "polling_too_fast"})
		return
	}

	b, source, err := h.load(r.Context())
	if err != nil {
		if h.Log != nil {
			h.Log.Error("config bundle unavailable", "err", err)
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "bundle_unavailable"})
		return
	}

	if below, err := Below(client, b.MinClientVersion); err != nil || below {
		writeJSON(w, http.StatusUpgradeRequired, map[string]string{
			"error":            "client_too_old",
			"minClientVersion": b.MinClientVersion,
		})
		return
	}

	body, err := json.Marshal(response{
		Version:          b.Version,
		SchemaVersion:    b.SchemaVersion,
		MinClientVersion: b.MinClientVersion,
		Content:          b.Content,
	})
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "bundle_unavailable"})
		return
	}
	etag := ETag(body)
	h.record(key, now)

	hd := w.Header()
	hd.Set("ETag", etag)
	hd.Set(SourceHeader, source)
	hd.Set("Vary", ClientVersionHeader)
	if source == SourceLive {
		hd.Set("Cache-Control", "private, max-age="+strconv.Itoa(int(h.floor()/time.Second)))
	} else {
		hd.Set("Cache-Control", "no-cache")
	}

	if matches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	hd.Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// matches implements If-None-Match's weak comparison against one ETag.
func matches(header, etag string) bool {
	for _, t := range strings.Split(header, ",") {
		t = strings.TrimPrefix(strings.TrimSpace(t), "W/")
		if t == "*" || t == etag {
			return true
		}
	}
	return false
}
