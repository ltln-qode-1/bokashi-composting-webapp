package reminders

// Lifecycle thresholds. Every tunable number lives here so the segment
// definitions can change without touching classification code.
const (
	// ActivationSteps is the distinct setup steps needed to count as activated.
	ActivationSteps = 3
	// NewUserMaxAgeDays: accounts aged up to this many days are new.
	NewUserMaxAgeDays = 7
	// ActivationWindowDays: steps count only if completed within this many days of signup.
	ActivationWindowDays = 14
	// ResurrectedWindowDays: a return counts as resurrected for this many days.
	ResurrectedWindowDays = 14
	// ResurrectedGapDays: minimum inactivity gap before the return.
	ResurrectedGapDays = 21
	// CurrentMaxSilentDays: silent for fewer days than this is current.
	CurrentMaxSilentDays = 7
	// AtRiskMaxSilentDays: silent up to this many days is at risk.
	AtRiskMaxSilentDays = 21
	// DormantMaxSilentDays: silent up to this many days is dormant (22-90).
	DormantMaxSilentDays = 90
)
