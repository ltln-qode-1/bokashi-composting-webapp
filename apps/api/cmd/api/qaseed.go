package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/config"
)

// qaSeed makes the QA user an admin so signed-in scenarios can reach /api/admin/*.
// Like qaMint it is a command-line entry point and only accepts qa+* identities.
// It prints one JSON object of ids for QA_SEED_CMD.
func qaSeed(ctx context.Context, cfg config.Config, out io.Writer, args []string) error {
	if len(args) != 1 {
		return errors.New("usage: api qa-seed <qa+...@host>")
	}
	email := strings.TrimSpace(args[0])
	if !strings.HasPrefix(strings.ToLower(email), qaEmailPrefix) {
		return fmt.Errorf("refusing %q: qa-seed only serves %s* identities", email, qaEmailPrefix)
	}
	if cfg.DatabaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	defer pool.Close()

	var id string
	err = pool.QueryRow(ctx,
		`INSERT INTO users (google_sub, email, name, is_admin)
		 VALUES ($1, $2, 'QA', true)
		 ON CONFLICT (google_sub) DO UPDATE SET is_admin = true
		 RETURNING id::text`,
		"qa:"+strings.ToLower(email), email).Scan(&id)
	if err != nil {
		return fmt.Errorf("promote user: %w", err)
	}
	_, err = fmt.Fprintf(out, "{\"admin_id\":\"%s\"}\n", id)
	return err
}
