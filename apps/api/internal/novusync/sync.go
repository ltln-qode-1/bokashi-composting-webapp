package novusync

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/app"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminders"
)

// Channel outcomes of Select.
const (
	ChannelPush           = "push"
	ChannelInApp          = "in_app"
	ChannelSkippedConsent = "skipped_consent"
)

// WorkflowIDs maps a settable category to its Novu workflow id.
var WorkflowIDs = map[string]string{
	"incomplete_step": "reminder-incomplete-step",
	"inactivity":      "reminder-inactivity",
}

// PrefsReader is the slice of reminders.PrefsStore the job reads.
type PrefsReader interface {
	Get(ctx context.Context, userID string) (reminders.Prefs, error)
}

// Job is the novu-sync-preferences job.
type Job struct {
	Notifier Notifier
	Prefs    PrefsReader
	Log      *slog.Logger
}

// BuildBulk turns the stored preferences into one workflow entry per settable
// category. A missing row means on; the master switch forces everything off.
func BuildBulk(p reminders.Prefs) []WorkflowPref {
	out := make([]WorkflowPref, 0, len(reminders.SettableCategories))
	for _, cat := range reminders.SettableCategories {
		ch := map[string]bool{}
		for _, c := range reminders.Channels {
			ch[c] = p.NotificationsEnabled && channelOn(p, cat, c)
		}
		out = append(out, WorkflowPref{WorkflowID: WorkflowIDs[cat], Channels: ch})
	}
	return out
}

func channelOn(p reminders.Prefs, category, channel string) bool {
	for _, r := range p.Preferences {
		if r.Category == category && r.Channel == channel {
			return r.Enabled
		}
	}
	return true
}

// Select picks the channel for a reminder: push, then in_app, then skipped.
// pushPermission is the browser or device permission the client reported.
// Our own rows decide, never Novu's copy.
func Select(p reminders.Prefs, category string, pushPermission bool) string {
	if !p.NotificationsEnabled {
		return ChannelSkippedConsent
	}
	if pushPermission && channelOn(p, category, "push") {
		return ChannelPush
	}
	if channelOn(p, category, "in_app") {
		return ChannelInApp
	}
	return ChannelSkippedConsent
}

// Run syncs one user and fails only when the bulk preferences call fails.
// The timezone mirror is best effort and a failure there is just logged.
func (j *Job) Run(ctx context.Context, userID string) error {
	if j.Prefs == nil || j.Notifier == nil {
		return errors.New("novusync: job not configured")
	}
	p, err := j.Prefs.Get(ctx, userID)
	if err != nil {
		return err
	}
	if err := j.Notifier.BulkUpdatePreferences(ctx, userID, BuildBulk(p)); err != nil {
		return err
	}
	if err := j.Notifier.UpdateTimezone(ctx, userID, p.Timezone); err != nil {
		log := j.Log
		if log == nil {
			log = slog.Default()
		}
		log.Warn("novu timezone sync", "err", err)
	}
	return nil
}

const hookTimeout = 15 * time.Second

// AfterSave returns the hook PrefsHandler runs after a save: it runs the sync
// job with the Notifier from the environment (the Stub unless Novu is
// configured). It returns nil when there is no database.
func AfterSave(d *app.Deps) func(ctx context.Context, userID string) {
	if d.DB == nil {
		return nil
	}
	job := &Job{Notifier: FromEnv(), Prefs: reminders.PgPrefsStore{DB: d.DB}, Log: d.Logger}
	log := d.Logger
	if log == nil {
		log = slog.Default()
	}
	return func(ctx context.Context, userID string) {
		ctx, cancel := context.WithTimeout(ctx, hookTimeout)
		defer cancel()
		if err := job.Run(ctx, userID); err != nil {
			log.Warn("novu preferences sync", "err", err)
		}
	}
}
