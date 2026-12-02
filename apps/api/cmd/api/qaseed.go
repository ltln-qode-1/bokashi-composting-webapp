package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/bundle"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/config"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/configver"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentbundle"
)

// qaSeed makes the QA user an admin so signed-in scenarios can reach /api/admin/*.
// Like qaMint it is a command-line entry point and only accepts qa+* identities.
// It also seeds learner content: a published tutorial, a tutorial already submitted for review by "qa-seed" (so the QA admin can approve it under four-eyes), draft-only tutorials (to schedule, review, edit and set recommendation fields on), a
// published FAQ related to the tutorial, and a built "en" bundle of everything
// published. It prints one JSON object of ids for QA_SEED_CMD.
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
	ids, err := seedContent(ctx, pool)
	if err != nil {
		return err
	}
	ids["admin_id"] = id
	enc, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s\n", enc)
	return err
}

// seedContent plants fresh, uniquely named content on every call and rebuilds
// the "en" bundle from what is published. It returns the ids the suites read.
func seedContent(ctx context.Context, pool *pgxpool.Pool) (map[string]string, error) {
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return nil, err
	}
	n := hex.EncodeToString(raw)
	pubTut, draftTut, schedTut, faq := "tut_qa_pub_"+n, "tut_qa_draft_"+n, "tut_qa_sched_"+n, "faq_qa_"+n
	reviewTut, editTut := "tut_qa_review_"+n, "tut_qa_edit_"+n
	recsEditTut, recsPubTut := "tut_qa_recs_edit_"+n, "tut_qa_recs_pub_"+n
	auditTut := "tut_qa_audit_" + n

	for _, t := range []struct{ id, status, title string }{
		{pubTut, "published", "QA published tutorial " + n},
		{draftTut, "in_review", "QA draft-only tutorial " + n},
		{schedTut, "draft", "QA schedule-only tutorial " + n},
		{reviewTut, "draft", "QA review-only tutorial " + n},
		{editTut, "draft", "QA edit-only tutorial " + n},
		{recsEditTut, "draft", "QA recommendation-fields edit tutorial " + n},
		{recsPubTut, "in_review", "QA recommendation-fields publish tutorial " + n},
		{auditTut, "in_review", "QA audit publish tutorial " + n},
	} {
		published := "NULL"
		if t.status == "published" {
			published = "1"
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO tutorials (id, published_version_no, created_by) VALUES ($1, `+published+`, 'qa-seed')`, t.id); err != nil {
			return nil, fmt.Errorf("seed tutorial: %w", err)
		}
		if _, err := pool.Exec(ctx,
			`INSERT INTO tutorial_versions (tutorial_id, version_no, status, title, steps, tag_ids, author_id, submitted_by)
			 VALUES ($1, 1, $2, $3, '[{"stepId":"stp_1","body":"QA step","retired":false}]', '{}', 'qa-seed',
			         CASE WHEN $2::text = 'in_review' THEN 'qa-seed' END)`,
			t.id, t.status, t.title); err != nil {
			return nil, fmt.Errorf("seed tutorial version: %w", err)
		}
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO faqs (id, published_version_no, created_by) VALUES ($1, 1, 'qa-seed')`, faq); err != nil {
		return nil, fmt.Errorf("seed faq: %w", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO faq_versions (faq_id, version_no, status, title, body, tag_ids, related_tutorial_ids, author_id)
		 VALUES ($1, 1, 'published', $2, 'QA answer', '{}', ARRAY[$3]::text[], 'qa-seed')`,
		faq, "QA published faq "+n, pubTut); err != nil {
		return nil, fmt.Errorf("seed faq version: %w", err)
	}

	content, err := contentbundle.PgSource{DB: pool}.Published(ctx)
	if err != nil {
		return nil, fmt.Errorf("read published content: %w", err)
	}
	built, err := contentbundle.Build(content)
	if err != nil {
		return nil, fmt.Errorf("build bundle: %w", err)
	}
	if _, _, err := (contentbundle.PgStore{DB: pool}).Save(ctx, "en", built); err != nil {
		return nil, fmt.Errorf("save bundle: %w", err)
	}
	if err := activateBundle(ctx, pool, built.Body); err != nil {
		return nil, err
	}
	return map[string]string{
		"published_tutorial_id": pubTut,
		"draft_tutorial_id":     draftTut,
		"schedule_tutorial_id":  schedTut,
		"review_tutorial_id":    reviewTut,
		"edit_tutorial_id":      editTut,
		"recs_edit_tutorial_id": recsEditTut,
		"recs_pub_tutorial_id":  recsPubTut,
		"audit_tutorial_id":     auditTut,
		"faq_id":                faq,
		"bundle_checksum":       built.Checksum,
	}, nil
}

// activateBundle makes the published content the live client bundle in
// config_versions, which is what GET /api/config/bundle and the recommendation
// catalog read. Any version that was live is archived first.
func activateBundle(ctx context.Context, pool *pgxpool.Pool, content []byte) error {
	var parts map[string]json.RawMessage
	if err := json.Unmarshal(content, &parts); err != nil {
		return fmt.Errorf("parse bundle content: %w", err)
	}
	parts["schemaVersion"] = json.RawMessage("1")
	parts["minClientVersion"] = json.RawMessage(`"0.0.0"`)
	body, err := json.Marshal(parts)
	if err != nil {
		return err
	}
	hash := configver.HashBody(body)

	tx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("activate bundle: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx,
		`SELECT pg_advisory_xact_lock(hashtext('config_versions:' || $1))`, bundle.ConfigKey); err != nil {
		return fmt.Errorf("activate bundle: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE config_versions SET state = 'archived', live_until = now(), updated_at = now()
		 WHERE config_key = $1 AND state = 'live'`, bundle.ConfigKey); err != nil {
		return fmt.Errorf("archive live bundle: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO config_versions (config_key, version_no, state, body, body_hash, author_id, approver_id, approved_hash, approved_at, live_from)
		 SELECT $1, COALESCE(MAX(version_no), 0) + 1, 'live', $2::jsonb, $3, 'qa-seed', 'qa-seed-approver', $3, now(), now()
		 FROM config_versions WHERE config_key = $1`,
		bundle.ConfigKey, string(body), hash); err != nil {
		return fmt.Errorf("activate bundle: %w", err)
	}
	return tx.Commit(ctx)
}
