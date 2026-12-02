// Package recommendations serves GET /api/me/recommendations. A learner who has
// granted personalisation and has no open profiling objection may get a slate
// ranked from their activity; everyone else gets the non-personalised slate
// built from content-level signals only. The branch is read on every request,
// so a consent change takes effect on the next one. Content delivery and
// progress routes must never import this package (see import_test.go).
package recommendations

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/bundle"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

const slateSize = 5

// Item is one slot of a slate.
type Item struct {
	ContentType    string `json:"contentType"`
	ContentID      string `json:"contentId"`
	ContentVersion int    `json:"contentVersion"`
	SlotRank       int    `json:"slotRank"`
	ReasonCode     string `json:"reasonCode"`
}

// ConsentView is the consent the slate was decided under.
type ConsentView struct {
	Personalisation bool `json:"personalisation"`
}

// Slate is the GET /api/me/recommendations body.
type Slate struct {
	Basis      string      `json:"basis"`
	Consent    ConsentView `json:"consent"`
	Arm        string      `json:"arm"`
	ReasonCode string      `json:"reasonCode"`
	Items      []Item      `json:"items"`
}

// Catalog lists content-level candidates in editorial order. It carries no
// learner data.
type Catalog interface {
	Candidates(ctx context.Context) ([]Item, error)
}

// StateReader is what the branch decision reads: the consent gate and the
// standing objection, the same reads the consent jobs use.
type StateReader interface {
	consent.GateReader
	GetMarketingObjection(ctx context.Context, userID string) (store.GetMarketingObjectionRow, error)
}

// Personaliser ranks candidates from the learner's activity. It is only ever
// called on the personalised branch. Nil means no ranker is wired yet, and the
// service answers the non-personalised slate.
type Personaliser interface {
	Rank(ctx context.Context, userID string, candidates []Item) ([]Item, string, error)
}

// ScorePersonaliser is the Personaliser over ScoreRanker, so the request path
// and the nightly job rank and assign arms identically.
type ScorePersonaliser struct {
	Pool TxBeginner
	// Salt is REC_HOLDOUT_SALT; the arm is assigned with AssignArm and stored
	// once in rec_arm, never moved.
	Salt string
	Now  func() time.Time
}

// Rank returns the learner's arm and, for a treatment learner, the slate
// ScoreRanker computes from their activity. A holdout learner gets no items.
func (p ScorePersonaliser) Rank(ctx context.Context, userID string, cands []Item) ([]Item, string, error) {
	now := time.Now().UTC()
	if p.Now != nil {
		now = p.Now().UTC()
	}
	tx, err := p.Pool.Begin(ctx)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO rec_arm (user_id, arm) VALUES ($1, $2)
		ON CONFLICT (user_id) DO NOTHING`, userID, AssignArm(userID, p.Salt)); err != nil {
		return nil, "", err
	}
	arms, err := armsOf(ctx, tx, []string{userID})
	if err != nil {
		return nil, "", err
	}
	arm := arms[userID]
	if arm == ArmHoldout {
		return nil, arm, tx.Commit(ctx)
	}
	ranked, err := ScoreRanker(ctx, tx, now, []string{userID}, cands)
	if err != nil {
		return nil, "", err
	}
	return ranked[userID], arm, tx.Commit(ctx)
}

// Service builds slates.
type Service struct {
	State        StateReader
	Catalog      Catalog
	Personaliser Personaliser
	// Slates, when set, serves the stored slate and persists a freshly
	// computed one when none is stored (the on-request fallback).
	Slates SlateStore
	Now    func() time.Time
}

// Build returns the stored unexpired slate for userID when it matches the
// branch the current consent allows; otherwise it computes one and stores it.
func (s *Service) Build(ctx context.Context, userID string) (Slate, error) {
	if s.Slates == nil {
		return s.compute(ctx, userID)
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	stored, ok, err := s.Slates.Latest(ctx, userID, now)
	if err != nil {
		return Slate{}, err
	}
	fresh, err := s.compute(ctx, userID)
	if err != nil {
		return Slate{}, err
	}
	if ok && (stored.Basis == fresh.Basis || (stored.Basis == BasisHoldout && fresh.Basis == BasisPersonalised)) {
		stored.Consent = fresh.Consent
		return stored, nil
	}
	if len(fresh.Items) > 0 || fresh.Basis == BasisHoldout {
		if err := s.Slates.Save(ctx, userID, fresh, now); err != nil {
			return Slate{}, err
		}
	}
	return fresh, nil
}

// compute decides the branch and ranks a slate for userID.
func (s *Service) compute(ctx context.Context, userID string) (Slate, error) {
	granted, err := consent.Allowed(ctx, s.State, userID, consent.PurposePersonalization)
	if err != nil {
		return Slate{}, err
	}
	objected := false
	if _, err := s.State.GetMarketingObjection(ctx, userID); err == nil {
		objected = true
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return Slate{}, err
	}
	cands, err := s.Catalog.Candidates(ctx)
	if err != nil {
		return Slate{}, err
	}
	if Decide(granted, objected) == BasisPersonalised && s.Personaliser != nil {
		items, arm, err := s.Personaliser.Rank(ctx, userID, cands)
		if err != nil {
			return Slate{}, err
		}
		if arm == ArmHoldout {
			return Slate{Basis: BasisHoldout, Consent: ConsentView{Personalisation: true}, Arm: arm, ReasonCode: "holdout", Items: []Item{}}, nil
		}
		if len(items) == 0 {
			// Same outcome as the nightly job: an unranked treatment learner
			// is stored with the non-personalised basis.
			np := nonPersonalised(cands, true)
			np.Arm = arm
			return np, nil
		}
		return Slate{Basis: BasisPersonalised, Consent: ConsentView{Personalisation: true}, Arm: arm, ReasonCode: "personalised", Items: items}, nil
	}
	return nonPersonalised(cands, granted && !objected), nil
}

// nonPersonalised ranks by catalog order only; completions are not read, since
// whether exclusion is essential is unconfirmed (T-recs-13).
func nonPersonalised(cands []Item, personalisation bool) Slate {
	n := len(cands)
	if n > slateSize {
		n = slateSize
	}
	items := make([]Item, 0, n)
	for i := 0; i < n; i++ {
		it := cands[i]
		it.SlotRank = i + 1
		it.ReasonCode = ReasonNonPersonalised
		items = append(items, it)
	}
	return Slate{
		Basis:      BasisNonPersonalised,
		Consent:    ConsentView{Personalisation: personalisation},
		Arm:        ArmNone,
		ReasonCode: ReasonNonPersonalised,
		Items:      items,
	}
}

// BundleCatalog reads candidates from the live content bundle's tutorials and
// faqs arrays; an entry is an id string or an object with id and version.
type BundleCatalog struct {
	Source bundle.Source
}

// Candidates returns tutorials then FAQs in bundle order.
func (c BundleCatalog) Candidates(ctx context.Context) ([]Item, error) {
	b, err := c.Source.Live(ctx)
	if errors.Is(err, bundle.ErrNotFound) {
		return []Item{}, nil
	}
	if err != nil {
		return nil, err
	}
	var content struct {
		Tutorials []json.RawMessage `json:"tutorials"`
		FAQs      []json.RawMessage `json:"faqs"`
	}
	if err := json.Unmarshal(b.Content, &content); err != nil {
		return nil, err
	}
	out := []Item{}
	for _, group := range []struct {
		kind string
		raw  []json.RawMessage
	}{{"tutorial", content.Tutorials}, {"faq", content.FAQs}} {
		for _, r := range group.raw {
			id, version := parseEntry(r)
			if id != "" {
				out = append(out, Item{ContentType: group.kind, ContentID: id, ContentVersion: version})
			}
		}
	}
	return out, nil
}

func parseEntry(r json.RawMessage) (string, int) {
	var id string
	if json.Unmarshal(r, &id) == nil {
		return id, 1
	}
	var obj struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	if json.Unmarshal(r, &obj) != nil {
		return "", 0
	}
	if obj.Version < 1 {
		obj.Version = 1
	}
	return obj.ID, obj.Version
}

// Handler serves the recommendations route.
type Handler struct {
	Svc *Service // nil means no database: answer 503
	Log *slog.Logger
}

// Register mounts the route on r, which is the /api sub-router.
func Register(r chi.Router, d *app.Deps) {
	h := &Handler{Log: d.Logger}
	if h.Log == nil {
		h.Log = slog.Default()
	}
	if d.DB != nil && d.Queries != nil {
		h.Svc = &Service{
			State:   d.Queries,
			Catalog: BundleCatalog{Source: &bundle.PgSource{DB: d.DB}},
			Slates:  PgSlateStore{DB: d.DB},
		}
		// Without the salt an arm cannot be reproduced (the nightly job
		// refuses too), so everyone keeps the non-personalised slate.
		if salt := os.Getenv("REC_HOLDOUT_SALT"); salt != "" {
			h.Svc.Personaliser = ScorePersonaliser{Pool: d.DB, Salt: salt}
		} else {
			h.Log.Warn("recommendations personalisation off", "err", ErrNoHoldoutSalt)
		}
	}
	r.With(auth.RequireUser).Get("/me/recommendations", h.get)
}

func (h *Handler) get(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	if h.Svc == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	slate, err := h.Svc.Build(r.Context(), u.ID.String())
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		h.Log.Error("recommendations", "path", r.URL.Path, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	writeJSON(w, http.StatusOK, slate)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
