package recommendations

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
)

const (
	// RefreshJobName is the name of the nightly slate job (recs.refresh-slates).
	RefreshJobName = "recs.refresh-slates"

	// ArmTreatment and ArmHoldout are the rec_arm.arm values.
	ArmTreatment = "treatment"
	ArmHoldout   = "holdout"

	// BasisHoldout is the rec_slate.basis of a holdout learner's slate.
	BasisHoldout = "holdout"

	// SurfaceHome is the surface the nightly job writes slates for.
	SurfaceHome = "home"

	// HoldoutPercent is the share of learners (bucket < HoldoutPercent) in holdout.
	HoldoutPercent = 10
	// ActiveWindowDays is how far back step or FAQ activity makes a learner active.
	ActiveWindowDays = 14
	// SlateTTL is how long a slate lives past generated_at.
	SlateTTL = 24 * time.Hour

	// MaxAttempts and BaseBackoff are the retry policy: 3 attempts, 3000 ms,
	// doubling after each failure.
	MaxAttempts = 3
	BaseBackoff = 3000 * time.Millisecond

	// refreshLockKey is the advisory lock id of the refresh job.
	refreshLockKey int64 = 0x524543534c4154
)

// ErrNoHoldoutSalt is returned when REC_HOLDOUT_SALT is unset; the job refuses
// to run, since an arm assigned under an empty salt could never be reproduced.
var ErrNoHoldoutSalt = errors.New("REC_HOLDOUT_SALT is not set")

// HoldoutBucket is the first 4 bytes of SHA-256(userID || salt), big-endian,
// mod 100.
func HoldoutBucket(userID, salt string) int {
	sum := sha256.Sum256([]byte(userID + salt))
	return int(binary.BigEndian.Uint32(sum[:4]) % 100)
}

// AssignArm is the deterministic arm of userID under salt.
func AssignArm(userID, salt string) string {
	if HoldoutBucket(userID, salt) < HoldoutPercent {
		return ArmHoldout
	}
	return ArmTreatment
}

// Backoff is the wait after the given failed attempt (1-based): 3 s, 6 s, ...
func Backoff(attempt int) time.Duration {
	return BaseBackoff << (attempt - 1)
}

// Ranker orders the personalised slate of the given learners. It runs inside
// the job's transaction and returns items per learner; a learner it omits gets
// the non-personalised slate.
type Ranker func(ctx context.Context, tx pgx.Tx, now time.Time, users []string, cands []Item) (map[string][]Item, error)

// RefreshJob writes the nightly slates.
type RefreshJob struct {
	Pool    TxBeginner
	Catalog Catalog
	Log     *slog.Logger
	// HoldoutSalt is REC_HOLDOUT_SALT.
	HoldoutSalt string
	// Hour and Minute are the UTC time of day a run starts.
	Hour, Minute int
	// Rank personalises treatment learners; nil defaults to ScoreRanker.
	Rank Ranker
	Now  func() time.Time
	// Sleep waits between attempts; nil means a context-aware timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

// TxBeginner is the subset of *pgxpool.Pool the job uses.
type TxBeginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// RefreshResult is what one run did.
type RefreshResult struct {
	// Skipped is true when another instance held the lock.
	Skipped bool
	// Slates is how many slates were written; Holdout is how many of them
	// were holdout slates.
	Slates, Holdout int
}

func (j *RefreshJob) now() time.Time {
	if j.Now != nil {
		return j.Now().UTC()
	}
	return time.Now().UTC()
}

// RunOnce writes the slates for the UTC day of now in one transaction under an
// advisory lock. A learner who already has a slate that day is left alone, so
// a second run changes nothing.
func (j *RefreshJob) RunOnce(ctx context.Context) (RefreshResult, error) {
	var res RefreshResult
	if j.HoldoutSalt == "" {
		return res, ErrNoHoldoutSalt
	}
	now := j.now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	cands, err := j.Catalog.Candidates(ctx)
	if err != nil {
		return res, fmt.Errorf("catalog: %w", err)
	}

	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var locked bool
	if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, refreshLockKey).Scan(&locked); err != nil {
		return res, err
	}
	if !locked {
		res.Skipped = true
		return res, nil
	}

	// Active learners with a standing personalisation grant and no profiling
	// objection, who have no slate yet today. Everyone else is skipped: the
	// request path answers them the non-personalised slate, and no
	// personalised data is derived for them here.
	users, err := stringColumn(ctx, tx, `SELECT c.user_id FROM consent_current c
		WHERE c.purpose = $1 AND c.decision = $2
		  AND NOT EXISTS (SELECT 1 FROM marketing_objection o WHERE o.user_id = c.user_id)
		  AND EXISTS (SELECT 1 FROM event_store e
		      WHERE e.user_id = c.user_id AND e.event_name IN ('view_3d_step','click_faq_3d')
		        AND e.event_ts >= $3 AND e.event_ts <= $4)
		  AND NOT EXISTS (SELECT 1 FROM rec_slate s
		      WHERE s.user_id = c.user_id AND s.surface = $5 AND s.generated_at >= $6)
		ORDER BY c.user_id`,
		consent.PurposePersonalization, consent.Granted,
		now.AddDate(0, 0, -ActiveWindowDays), now, SurfaceHome, day)
	if err != nil {
		return res, err
	}
	if len(users) == 0 {
		return res, tx.Commit(ctx)
	}

	// An arm is written once and never moves, even if the salt changes later.
	wanted := make([]string, len(users))
	for i, u := range users {
		wanted[i] = AssignArm(u, j.HoldoutSalt)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO rec_arm (user_id, arm)
		SELECT u, a FROM unnest($1::text[], $2::text[]) AS t(u, a)
		ON CONFLICT (user_id) DO NOTHING`, users, wanted); err != nil {
		return res, err
	}
	arms, err := armsOf(ctx, tx, users)
	if err != nil {
		return res, err
	}

	var treatment []string
	for _, u := range users {
		if arms[u] != ArmHoldout {
			treatment = append(treatment, u)
		}
	}
	rank := j.Rank
	if rank == nil {
		rank = ScoreRanker
	}
	ranked, err := rank(ctx, tx, now, treatment, cands)
	if err != nil {
		return res, fmt.Errorf("rank: %w", err)
	}

	for _, u := range users {
		basis, items := BasisHoldout, nonPersonalised(cands, true).Items
		if arms[u] != ArmHoldout {
			if r := ranked[u]; len(r) > 0 {
				basis, items = BasisPersonalised, r
			} else {
				basis = BasisNonPersonalised
			}
		}
		if err := writeSlate(ctx, tx, u, basis, items, now); err != nil {
			return res, fmt.Errorf("slate %s: %w", u, err)
		}
		res.Slates++
		if basis == BasisHoldout {
			res.Holdout++
		}
	}
	return res, tx.Commit(ctx)
}

func writeSlate(ctx context.Context, tx pgx.Tx, userID, basis string, items []Item, now time.Time) error {
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO rec_slate (user_id, surface, basis, generated_at, expires_at)
		VALUES ($1, $2, $3, $4, $5) RETURNING slate_id::text`,
		userID, SurfaceHome, basis, now, now.Add(SlateTTL)).Scan(&id); err != nil {
		return err
	}
	for i, it := range items {
		reason := it.ReasonCode
		if basis != BasisPersonalised {
			reason = ReasonNonPersonalised
		}
		if _, err := tx.Exec(ctx, `INSERT INTO rec_slate_item
			(slate_id, user_id, content_type, content_id, content_version, slot_rank, reason_code)
			VALUES ($1::uuid, $2, $3, $4, $5, $6, $7)`,
			id, userID, it.ContentType, it.ContentID, it.ContentVersion, i+1, reason); err != nil {
			return err
		}
	}
	return nil
}

func armsOf(ctx context.Context, tx pgx.Tx, users []string) (map[string]string, error) {
	rows, err := tx.Query(ctx, `SELECT user_id, arm FROM rec_arm WHERE user_id = ANY($1)`, users)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]string, len(users))
	for rows.Next() {
		var u, a string
		if err := rows.Scan(&u, &a); err != nil {
			return nil, err
		}
		out[u] = a
	}
	return out, rows.Err()
}

func stringColumn(ctx context.Context, tx pgx.Tx, sql string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ScoreRanker ranks each learner with Score over the catalog and the learner's
// step events and completions in the cold-start window.
func ScoreRanker(ctx context.Context, tx pgx.Tx, now time.Time, users []string, cands []Item) (map[string][]Item, error) {
	out := make(map[string][]Item, len(users))
	if len(users) == 0 {
		return out, nil
	}
	var tuts []Tutorial
	var faqs []FAQ
	for _, c := range cands {
		switch c.ContentType {
		case "tutorial":
			tuts = append(tuts, Tutorial{ID: c.ContentID, Version: c.ContentVersion})
		case "faq":
			faqs = append(faqs, FAQ{ID: c.ContentID, Version: c.ContentVersion})
		}
	}
	rows, err := tx.Query(ctx, `SELECT user_id, event_name, event_ts,
			COALESCE(properties->>'tutorialId',''), COALESCE(properties->>'stepId','')
		FROM event_store
		WHERE user_id = ANY($1) AND event_ts >= $2 AND event_ts <= $3
		  AND event_name IN ('view_3d_step','step_complete')`,
		users, now.AddDate(0, 0, -ColdStartDays), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	inputs := make(map[string]*ScoreInput, len(users))
	for _, u := range users {
		inputs[u] = &ScoreInput{
			Now: now, Tutorials: tuts, FAQs: faqs, Fallback: nonPersonalised(cands, true).Items,
			CompletedTutorials: map[string]bool{}, CompletedSteps: map[string]bool{},
		}
	}
	for rows.Next() {
		var u, name, tut, step string
		var at time.Time
		if err := rows.Scan(&u, &name, &at, &tut, &step); err != nil {
			return nil, err
		}
		in := inputs[u]
		if in == nil || tut == "" {
			continue
		}
		if name == "step_complete" && step != "" {
			in.CompletedSteps[step] = true
		}
		in.Events = append(in.Events, Event{TutorialID: tut, StepID: step, At: at})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	done, err := tx.Query(ctx, `SELECT user_id, tutorial_id FROM learner_completions
		WHERE user_id = ANY($1) AND kind = 'tutorial_completed'`, users)
	if err != nil {
		return nil, err
	}
	defer done.Close()
	for done.Next() {
		var u, tut string
		if err := done.Scan(&u, &tut); err != nil {
			return nil, err
		}
		if in := inputs[u]; in != nil {
			in.CompletedTutorials[tut] = true
		}
	}
	if err := done.Err(); err != nil {
		return nil, err
	}
	for u, in := range inputs {
		out[u] = Score(*in)
	}
	return out, nil
}

// NextRun is the first scheduled instant strictly after now (a nightly UTC
// pattern: minute Minute, hour Hour, every day).
func (j *RefreshJob) NextRun(now time.Time) time.Time {
	now = now.UTC()
	next := time.Date(now.Year(), now.Month(), now.Day(), j.Hour, j.Minute, 0, 0, time.UTC)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

// RunWithRetry calls RunOnce up to MaxAttempts times, waiting Backoff between
// failures. A missing salt is not retried.
func (j *RefreshJob) RunWithRetry(ctx context.Context) (RefreshResult, error) {
	var res RefreshResult
	var err error
	for attempt := 1; attempt <= MaxAttempts; attempt++ {
		res, err = j.RunOnce(ctx)
		if err == nil || errors.Is(err, ErrNoHoldoutSalt) || attempt == MaxAttempts {
			return res, err
		}
		if j.log() != nil {
			j.log().WarnContext(ctx, RefreshJobName+" attempt failed", "attempt", attempt, "err", err)
		}
		if serr := j.sleep(ctx, Backoff(attempt)); serr != nil {
			return res, serr
		}
	}
	return res, err
}

func (j *RefreshJob) log() *slog.Logger {
	if j.Log != nil {
		return j.Log
	}
	return slog.Default()
}

func (j *RefreshJob) sleep(ctx context.Context, d time.Duration) error {
	if j.Sleep != nil {
		return j.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Run waits for each scheduled time and calls RunWithRetry until ctx ends.
// Without a holdout salt it logs an error and returns at once.
func (j *RefreshJob) Run(ctx context.Context) {
	log := j.log()
	if j.HoldoutSalt == "" {
		log.ErrorContext(ctx, RefreshJobName+" not scheduled", "err", ErrNoHoldoutSalt)
		return
	}
	for {
		wait := time.NewTimer(time.Until(j.NextRun(j.now())))
		select {
		case <-ctx.Done():
			wait.Stop()
			return
		case <-wait.C:
		}
		res, err := j.RunWithRetry(ctx)
		if err != nil {
			log.ErrorContext(ctx, RefreshJobName, "err", err)
			continue
		}
		log.InfoContext(ctx, RefreshJobName, "skipped", res.Skipped, "slates", res.Slates, "holdout", res.Holdout)
	}
}
