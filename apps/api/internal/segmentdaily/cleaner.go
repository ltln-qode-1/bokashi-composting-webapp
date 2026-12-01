package segmentdaily

import (
	"context"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
)

// Execer is the subset of *pgxpool.Pool and pgx.Tx the deletion helper uses.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// DeleteForUser removes every segment row of userID, whatever the rule
// version. It is idempotent.
func DeleteForUser(ctx context.Context, db Execer, userID string) (int64, error) {
	tag, err := db.Exec(ctx, `DELETE FROM user_engagement_segment WHERE user_id = $1`, userID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// Cleaner plugs into the consent side-effects worker (its AudienceCleaner). It
// deletes the user's segment rows only when the segmentation consent is not
// currently granted, since the worker also calls it for users who merely lack
// marketing consent.
type Cleaner struct {
	DB   Execer
	Gate consent.GateReader
}

// DeleteAudienceRows deletes userID's segment rows unless consent is granted.
func (c Cleaner) DeleteAudienceRows(ctx context.Context, userID string) error {
	ok, err := consent.Allowed(ctx, c.Gate, userID, Purpose)
	if err != nil || ok {
		return err
	}
	_, err = DeleteForUser(ctx, c.DB, userID)
	return err
}
