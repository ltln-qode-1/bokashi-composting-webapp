package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/auth"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/config"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

const qaEmailPrefix = "qa+"

// qaMint creates (or reuses) the QA user and writes a fresh session id to out,
// the value the app itself puts in its session cookie. It is a command-line
// entry point, not an HTTP route, and only accepts qa+* identities. The QA user
// is made an admin so suites can drive the admin API.
func qaMint(ctx context.Context, cfg config.Config, out io.Writer, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: api qa-mint <qa+...@host>")
	}
	email := strings.TrimSpace(args[0])
	if !strings.HasPrefix(strings.ToLower(email), qaEmailPrefix) {
		return fmt.Errorf("refusing %q: qa-mint only serves %s* identities", email, qaEmailPrefix)
	}
	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	defer pool.Close()
	q := store.New(pool)

	user, err := q.UpsertUserByGoogleSub(ctx, store.UpsertUserByGoogleSubParams{
		GoogleSub: "qa:" + strings.ToLower(email),
		Email:     email,
		Name:      pgtype.Text{String: "QA", Valid: true},
	})
	if err != nil {
		return fmt.Errorf("upsert user: %w", err)
	}
	if _, err := pool.Exec(ctx, "UPDATE users SET is_admin = true WHERE id = $1", user.ID); err != nil {
		return fmt.Errorf("grant admin: %w", err)
	}
	sid, err := auth.NewSessionID()
	if err != nil {
		return err
	}
	if err := q.CreateSession(ctx, store.CreateSessionParams{
		ID:        sid,
		UserID:    user.ID,
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(auth.SessionTTL), Valid: true},
	}); err != nil {
		return fmt.Errorf("create session: %w", err)
	}
	_, err = fmt.Fprintln(out, sid)
	return err
}
