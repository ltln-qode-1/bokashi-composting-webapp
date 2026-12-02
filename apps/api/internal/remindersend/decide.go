// Package remindersend is the send worker core: it polls pending_reminder and
// runs the send steps up to, but not including, the vendor call. A reminder
// that clears every step is left in status sending with outcome ready for the
// vendor hand-off. Each run writes one audit row.
package remindersend

import (
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/novusync"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/reminders"
)

// Send policy.
const (
	// CapPerWindow is the most reminders a user receives per CapWindowDays.
	CapPerWindow  = 2
	CapWindowDays = 7
	// MaxUnanswered is the unanswered sends after which the next step is exhausted.
	MaxUnanswered = 3
	// inFlightMinutes bounds how long a claimed row counts against the cap
	// before its delivery is recorded.
	inFlightMinutes = 15
)

// Outcomes of one run.
const (
	OutcomeSkippedStatus = "skipped_status"
	OutcomeCancelledRule = "cancelled_rule_disabled"
	OutcomeNoConsent     = "cancelled_no_consent"
	OutcomeDeferred      = "deferred_quiet_hours"
	OutcomeNoWindow      = "left_pending_no_window"
	OutcomeClaimLost     = "claim_lost"
	OutcomeExhausted     = "exhausted"
	OutcomeDroppedCap    = "dropped_cap"
	OutcomeReady         = "ready"
)

// ActorID is the audit actor of every row the worker writes.
const ActorID = "system:reminder-scheduler"

// CapReached reports whether accepted deliveries leave no slot.
func CapReached(accepted int) bool { return accepted >= CapPerWindow }

// StopReached reports whether the unanswered counter ends the sequence.
func StopReached(unanswered int) bool { return unanswered >= MaxUnanswered }

// ChooseChannel picks the channel for a reminder whose sequence step prefers
// preferred. Email needs marketing_email consent and an enabled row; push needs
// marketing_push consent. When push is unavailable the reminder falls back to
// in_app. The result is novusync.ChannelSkippedConsent when nothing is allowed.
func ChooseChannel(p reminders.Prefs, category, preferred string, pushConsent, emailConsent bool) string {
	if preferred == "email" && p.NotificationsEnabled && emailConsent && emailOn(p, category) {
		return "email"
	}
	return novusync.Select(p, category, preferred != "in_app" && pushConsent)
}

func emailOn(p reminders.Prefs, category string) bool {
	for _, r := range p.Preferences {
		if r.Category == category && r.Channel == "email" {
			return r.Enabled
		}
	}
	return true
}

// Purposes the channels depend on.
const (
	purposePush  = "marketing_push"
	purposeEmail = "marketing_email"
)
