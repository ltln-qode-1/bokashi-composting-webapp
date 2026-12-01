package segmentdaily

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
)

// Reason codes of a segment read.
const (
	ReasonOK                    = "ok"
	ReasonNoSegmentationConsent = "no_segmentation_consent"
	ReasonNoSegment             = "no_segment"
)

// RowReader is the subset of *pgxpool.Pool the read uses.
type RowReader interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Reader returns stored segments, but only for learners whose consent allows it.
type Reader struct {
	DB   RowReader
	Gate consent.GateReader
}

// Read returns userID's segment and a reason code. It fails closed: the segment
// is returned only when the current analytics decision is granted at read time.
// A missing, withdrawn or unreadable decision yields nil and
// ReasonNoSegmentationConsent; a stale row is never returned. It has no error
// result on purpose, so no failure path can carry data out.
func (r Reader) Read(ctx context.Context, userID string) (*string, string) {
	ok, err := consent.Allowed(ctx, r.Gate, userID, Purpose)
	if err != nil || !ok {
		return nil, ReasonNoSegmentationConsent
	}
	var seg string
	err = r.DB.QueryRow(ctx, `SELECT segment FROM user_engagement_segment
WHERE user_id = $1 AND segment_rule_version = $2`, userID, RuleVersion).Scan(&seg)
	if err != nil {
		return nil, ReasonNoSegment
	}
	return &seg, ReasonOK
}

// ValidUserID reports whether id is opaque text of 1..200 characters.
func ValidUserID(id string) bool {
	n := utf8.RuneCountInString(id)
	return n >= 1 && n <= 200 && utf8.ValidString(id)
}

type segmentResponse struct {
	UserID  string  `json:"userId"`
	Segment *string `json:"segment"`
	Reason  string  `json:"reason"`
}

// RegisterInternal mounts GET /internal/segments/{userId} on r, the root
// router (the Next.js proxy only forwards /api/*, so it is not public).
func RegisterInternal(r chi.Router, d *app.Deps) {
	var rd *Reader
	if d.DB != nil && d.Queries != nil {
		rd = &Reader{DB: d.DB, Gate: d.Queries}
	}
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	h := &internalHandler{reader: rd, token: d.Config.InternalServiceToken, log: log}
	r.Get("/internal/segments/{userId}", h.get)
}

type internalHandler struct {
	reader *Reader
	token  string
	log    *slog.Logger
}

func (h *internalHandler) authorized(r *http.Request) bool {
	if h.token == "" {
		return false
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return ok && subtle.ConstantTimeCompare([]byte(got), []byte(h.token)) == 1
}

func (h *internalHandler) get(w http.ResponseWriter, r *http.Request) {
	if !h.authorized(r) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthenticated"})
		return
	}
	id := chi.URLParam(r, "userId")
	if !ValidUserID(id) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_user_id"})
		return
	}
	resp := segmentResponse{UserID: id, Reason: ReasonNoSegmentationConsent}
	if h.reader != nil {
		resp.Segment, resp.Reason = h.reader.Read(r.Context(), id)
	} else if !errors.Is(r.Context().Err(), context.Canceled) {
		h.log.Warn("segments read without a database")
	}
	writeJSON(w, http.StatusOK, resp)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
