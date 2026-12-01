// Package awards is the idempotent award writer. One (user, rule, award_key)
// is stored at most once: the insert is ON CONFLICT DO NOTHING RETURNING id,
// and gam_user_totals moves, in the same transaction, only when a row came
// back. The rule version is provenance only and never part of the key; the
// reward body is snapshotted at award time and never updated, so editing or
// soft-deleting a rule cannot re-award or remove an earned award.
package awards

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

// Rule kinds and repeatability values from the rule body.
const (
	KindBadge     = "badge"
	KindChallenge = "challenge"
	KindStreak    = "streak"

	RepeatOnce          = "once"
	RepeatOncePerWindow = "once_per_window"
	RepeatUnlimited     = "unlimited"
)

// Reward types.
const (
	RewardBadge  = "badge"
	RewardPoints = "points"
)

// Reward is the reward body copied into reward_snapshot at award time.
type Reward struct {
	Type    string `json:"type"`
	BadgeID string `json:"badgeId,omitempty"`
	Points  int    `json:"points,omitempty"`
}

func (r Reward) validate() error {
	switch r.Type {
	case RewardBadge:
		if r.BadgeID == "" {
			return errors.New("awards: badge reward needs badgeId")
		}
	case RewardPoints:
		if r.Points < 1 {
			return errors.New("awards: points reward needs points >= 1")
		}
	default:
		return fmt.Errorf("awards: unknown reward type %q", r.Type)
	}
	return nil
}

// KeyInput is what award_key derivation reads. Only the fields of the rule's
// repeatability and kind are used.
type KeyInput struct {
	Kind          string
	Repeatability string
	WindowStart   time.Time // challenge once_per_window
	RunStartDay   string    // streak once_per_window, YYYY-MM-DD
	Days          int       // streak once_per_window
	SourceEventID uuid.UUID // unlimited
}

// AwardKey derives the award_key. The rule version is deliberately absent.
func AwardKey(in KeyInput) (string, error) {
	switch in.Repeatability {
	case RepeatOnce:
		return "once", nil
	case RepeatOncePerWindow:
		switch in.Kind {
		case KindChallenge:
			if in.WindowStart.IsZero() {
				return "", errors.New("awards: challenge window needs a start")
			}
			return "window:" + in.WindowStart.UTC().Format("2006-01-02T15:04:05Z"), nil
		case KindStreak:
			if _, err := time.Parse("2006-01-02", in.RunStartDay); err != nil {
				return "", fmt.Errorf("awards: streak run start day: %w", err)
			}
			if in.Days < 1 {
				return "", errors.New("awards: streak days must be >= 1")
			}
			return fmt.Sprintf("streak:%s:%d", in.RunStartDay, in.Days), nil
		}
		return "", fmt.Errorf("awards: once_per_window is not valid for kind %q", in.Kind)
	case RepeatUnlimited:
		if in.SourceEventID == uuid.Nil {
			return "", errors.New("awards: unlimited award needs a source event id")
		}
		return "event:" + in.SourceEventID.String(), nil
	}
	return "", fmt.Errorf("awards: unknown repeatability %q", in.Repeatability)
}

// Award is one award to write.
type Award struct {
	UserID        string
	RuleID        uuid.UUID
	RuleVersionID uuid.UUID // provenance only
	Kind          string
	AwardKey      string
	SourceEventID uuid.UUID // zero when there is none
	Reward        Reward
	AwardedAt     time.Time
	ReplayRunID   uuid.UUID // zero for a live award
	Days          int       // streak length, for the totals
}

// Writer writes awards through Postgres.
type Writer struct {
	DB interface {
		Begin(ctx context.Context) (pgx.Tx, error)
	}
	NewID func() uuid.UUID
}

// Write stores the award once. It reports true only when this call created the
// row; false means it was already earned and nothing changed.
func (w Writer) Write(ctx context.Context, a Award) (bool, error) {
	if a.UserID == "" || a.AwardKey == "" {
		return false, errors.New("awards: user id and award key are required")
	}
	if err := a.Reward.validate(); err != nil {
		return false, err
	}
	snapshot, err := json.Marshal(a.Reward)
	if err != nil {
		return false, err
	}
	newID := w.NewID
	if newID == nil {
		newID = uuid.New
	}
	tx, err := w.DB.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := store.New(tx)
	_, err = q.InsertGamAward(ctx, store.InsertGamAwardParams{
		ID:             newID(),
		UserID:         a.UserID,
		RuleID:         a.RuleID,
		RuleVersionID:  a.RuleVersionID,
		AwardKey:       a.AwardKey,
		SourceEventID:  uuid.NullUUID{UUID: a.SourceEventID, Valid: a.SourceEventID != uuid.Nil},
		RewardSnapshot: snapshot,
		AwardedAt:      pgtype.Timestamptz{Time: a.AwardedAt, Valid: true},
		ReplayRunID:    uuid.NullUUID{UUID: a.ReplayRunID, Valid: a.ReplayRunID != uuid.Nil},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("awards: insert: %w", err)
	}
	t := store.AddGamUserTotalsParams{UserID: a.UserID}
	switch a.Kind {
	case KindBadge:
		t.BadgesEarned = 1
	case KindChallenge:
		t.ChallengesCompleted = 1
	case KindStreak:
		t.CurrentStreakMax = int32(a.Days)
	}
	if err := q.AddGamUserTotals(ctx, t); err != nil {
		return false, fmt.Errorf("awards: totals: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}
