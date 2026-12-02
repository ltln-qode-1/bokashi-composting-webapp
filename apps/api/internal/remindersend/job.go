package remindersend

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/consent"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/novusync"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminders"
)

const (
	defaultInterval = 30 * time.Second
	defaultBatch    = 50
	// pollLockKey is the advisory lock id of the polling loop.
	pollLockKey int64 = 0x52454d53454e44
	// capLockClass namespaces the per-user cap lock, the first int of the pair.
	capLockClass = 0x52454d43

	auditAction       = "reminder.send_step"
	auditResourceType = "pending_reminder"
)

// Pool is the subset of *pgxpool.Pool the job uses.
type Pool interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// Ready is a reminder that cleared every step and waits for the vendor call.
type Ready struct {
	ReminderID  string
	UserID      string
	Channel     string
	TemplateKey string
	Attempt     int
}

// Result is what one run decided.
type Result struct {
	ReminderID string
	Outcome    string
	// Ready is set only for OutcomeReady.
	Ready *Ready
}

// Job is the send worker core.
type Job struct {
	Pool     Pool
	Log      *slog.Logger
	Interval time.Duration
	Batch    int
	Now      func() time.Time
	// Handoff, when set, receives each ready reminder after its transaction
	// commits. The vendor call lives behind it.
	Handoff func(ctx context.Context, r Ready) error
}

type row struct {
	userID, ruleID, category, status, template, preferred string
	ruleEnabled                                           bool
	attempts                                              int
}

func (j *Job) now() time.Time {
	if j.Now != nil {
		return j.Now()
	}
	return time.Now()
}

// ProcessOne runs the send steps for one reminder in one transaction.
func (j *Job) ProcessOne(ctx context.Context, reminderID string) (Result, error) {
	now := j.now()
	tx, err := j.Pool.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	res, userID, detail, err := j.steps(ctx, tx, reminderID, now)
	if err != nil {
		return Result{}, err
	}
	if res.Outcome == "" {
		return Result{ReminderID: reminderID, Outcome: "not_found"}, nil
	}
	detail["outcome"] = res.Outcome
	detail["userId"] = userID
	if err := audit.WriteAudit(ctx, tx, audit.Entry{
		ActorID: ActorID, Action: auditAction, ResourceType: auditResourceType,
		ResourceID: reminderID, Outcome: audit.OutcomeSuccess, Reason: res.Outcome, Detail: detail,
	}); err != nil {
		return Result{}, fmt.Errorf("remindersend: audit: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Result{}, err
	}
	return res, nil
}

func (j *Job) steps(ctx context.Context, tx pgx.Tx, id string, now time.Time) (Result, string, map[string]any, error) {
	detail := map[string]any{}
	res := func(outcome string) Result { return Result{ReminderID: id, Outcome: outcome} }

	// 1. Load and status guard.
	var r row
	err := tx.QueryRow(ctx, `SELECT p.user_id, p.rule_id, p.category, p.status, p.attempts,
			s.template_key, s.channel, rr.enabled
		FROM pending_reminder p
		JOIN reminder_sequence s ON s.rule_id = p.rule_id AND s.version = p.rule_version AND s.seq_no = p.seq_no
		JOIN reminder_rule rr ON rr.rule_id = p.rule_id
		WHERE p.reminder_id = $1`, id).
		Scan(&r.userID, &r.ruleID, &r.category, &r.status, &r.attempts, &r.template, &r.preferred, &r.ruleEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{}, "", nil, nil
	}
	if err != nil {
		return Result{}, "", nil, err
	}
	detail["status"] = r.status
	if r.status != "pending" && r.status != "deferred" {
		return res(OutcomeSkippedStatus), r.userID, detail, nil
	}

	// 2. Rule switch.
	if !r.ruleEnabled {
		if err := j.cancel(ctx, tx, id, "rule_disabled", now); err != nil {
			return Result{}, "", nil, err
		}
		return res(OutcomeCancelledRule), r.userID, detail, nil
	}

	// 3. Consent and channel.
	prefs, err := reminders.LoadPrefs(ctx, tx, r.userID)
	if err != nil {
		return Result{}, "", nil, err
	}
	gate := store.New(tx)
	pushOK, err := consent.Allowed(ctx, gate, r.userID, purposePush)
	if err != nil {
		return Result{}, "", nil, err
	}
	emailOK, err := consent.Allowed(ctx, gate, r.userID, purposeEmail)
	if err != nil {
		return Result{}, "", nil, err
	}
	channel := ChooseChannel(prefs, r.category, r.preferred, pushOK, emailOK)
	detail["channel"] = channel
	if channel == novusync.ChannelSkippedConsent {
		if err := j.cancel(ctx, tx, id, "no_consent", now); err != nil {
			return Result{}, "", nil, err
		}
		return res(OutcomeNoConsent), r.userID, detail, nil
	}

	// 4. Quiet hours.
	if prefs.QuietMode == reminders.QuietCustom && prefs.QuietStart != nil && prefs.QuietEnd != nil {
		w, err := reminders.ParseWindow(*prefs.QuietStart, *prefs.QuietEnd)
		if err != nil {
			return Result{}, "", nil, err
		}
		until, _, err := reminders.DeferUntil(now, &prefs.Timezone, w)
		switch {
		case errors.Is(err, reminders.ErrNoWindow):
			return res(OutcomeNoWindow), r.userID, detail, nil
		case err != nil:
			return Result{}, "", nil, err
		case until.After(now):
			if _, err := tx.Exec(ctx, `UPDATE pending_reminder SET status = 'deferred', due_at = $2, updated_at = $3
				WHERE reminder_id = $1 AND status IN ('pending','deferred')`, id, until, now); err != nil {
				return Result{}, "", nil, err
			}
			detail["deferredUntil"] = until.UTC().Format(time.RFC3339)
			return res(OutcomeDeferred), r.userID, detail, nil
		}
	}

	// 5. Cap lock, held until commit, so two workers for one user queue up.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, capLockClass, r.userID); err != nil {
		return Result{}, "", nil, err
	}

	// 6. Claim.
	tag, err := tx.Exec(ctx, `UPDATE pending_reminder SET status = 'sending', attempts = attempts + 1, updated_at = $2
		WHERE reminder_id = $1 AND status IN ('pending','deferred')`, id, now)
	if err != nil {
		return Result{}, "", nil, err
	}
	if tag.RowsAffected() == 0 {
		return res(OutcomeClaimLost), r.userID, detail, nil
	}

	// 7. Stop rule and 8. cap, both inside the lock.
	var unanswered, accepted int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM reminder_delivery d
		WHERE d.user_id = $1 AND d.outcome = 'sent'
		  AND d.attempted_at > COALESCE((SELECT last_engaged_at FROM reminder_engagement WHERE user_id = $1), '-infinity')`,
		r.userID).Scan(&unanswered); err != nil {
		return Result{}, "", nil, err
	}
	detail["unanswered"] = unanswered
	if StopReached(unanswered) {
		if err := j.finish(ctx, tx, id, "exhausted", now); err != nil {
			return Result{}, "", nil, err
		}
		return res(OutcomeExhausted), r.userID, detail, nil
	}
	// Accepted deliveries in the trailing window, plus other claims still in
	// flight, which have taken a slot but have no delivery row yet.
	if err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM reminder_delivery WHERE user_id = $1 AND outcome = 'sent'
		   AND attempted_at > $2::timestamptz - make_interval(days => $3))
		+ (SELECT count(*) FROM pending_reminder WHERE user_id = $1 AND status = 'sending' AND reminder_id <> $4
		   AND updated_at > $2::timestamptz - make_interval(mins => $5))`,
		r.userID, now, CapWindowDays, id, inFlightMinutes).Scan(&accepted); err != nil {
		return Result{}, "", nil, err
	}
	detail["accepted"] = accepted
	if CapReached(accepted) {
		if err := j.finish(ctx, tx, id, "dropped_cap", now); err != nil {
			return Result{}, "", nil, err
		}
		return res(OutcomeDroppedCap), r.userID, detail, nil
	}

	// 9. Ready for the vendor call.
	out := res(OutcomeReady)
	out.Ready = &Ready{ReminderID: id, UserID: r.userID, Channel: channel, TemplateKey: r.template, Attempt: r.attempts + 1}
	return out, r.userID, detail, nil
}

func (j *Job) cancel(ctx context.Context, tx pgx.Tx, id, reason string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE pending_reminder SET status = 'cancelled', cancel_reason = $2, updated_at = $3
		WHERE reminder_id = $1 AND status IN ('pending','deferred')`, id, reason, now)
	return err
}

func (j *Job) finish(ctx context.Context, tx pgx.Tx, id, status string, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE pending_reminder SET status = $2, updated_at = $3
		WHERE reminder_id = $1 AND status = 'sending'`, id, status, now)
	return err
}

// RecordEngagement resets the unanswered counter for a user. It cancels nothing.
func RecordEngagement(ctx context.Context, db audit.Execer, userID string, at time.Time) error {
	_, err := db.Exec(ctx, `INSERT INTO reminder_engagement (user_id, last_engaged_at) VALUES ($1, $2)
		ON CONFLICT (user_id) DO UPDATE SET last_engaged_at = GREATEST(reminder_engagement.last_engaged_at, EXCLUDED.last_engaged_at)`,
		userID, at)
	return err
}

// RunOnce processes one batch of due reminders under the polling lock and
// reports what each run decided. It reports nothing when another instance
// holds the lock.
func (j *Job) RunOnce(ctx context.Context) ([]Result, error) {
	lock, err := j.Pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = lock.Rollback(ctx) }()
	var locked bool
	if err := lock.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, pollLockKey).Scan(&locked); err != nil || !locked {
		return nil, err
	}
	batch := j.Batch
	if batch <= 0 {
		batch = defaultBatch
	}
	rows, err := lock.Query(ctx, `SELECT reminder_id::text FROM pending_reminder
		WHERE status IN ('pending','deferred') AND due_at <= $1 ORDER BY due_at LIMIT $2`, j.now(), batch)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Result
	for _, id := range ids {
		r, err := j.ProcessOne(ctx, id)
		if err != nil {
			j.logger().ErrorContext(ctx, "reminder send step", "reminderId", id, "err", err)
			continue
		}
		if r.Ready != nil && j.Handoff != nil {
			if err := j.Handoff(ctx, *r.Ready); err != nil {
				j.logger().ErrorContext(ctx, "reminder hand-off", "reminderId", id, "err", err)
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func (j *Job) logger() *slog.Logger {
	if j.Log != nil {
		return j.Log
	}
	return slog.Default()
}

// Run calls RunOnce every Interval until ctx ends.
func (j *Job) Run(ctx context.Context) {
	iv := j.Interval
	if iv <= 0 {
		iv = defaultInterval
	}
	tick := func() {
		if _, err := j.RunOnce(ctx); err != nil {
			j.logger().ErrorContext(ctx, "reminder send poll", "err", err)
		}
	}
	tick()
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tick()
		}
	}
}
