// Package reminders holds the pure lifecycle classification used to decide
// which reminder segment a user belongs to. It performs no I/O.
package reminders

// Segment is a lifecycle segment.
type Segment string

const (
	SegmentNew         Segment = "new"
	SegmentActivated   Segment = "activated"
	SegmentResurrected Segment = "resurrected"
	SegmentAtRisk      Segment = "at_risk"
	SegmentCurrent     Segment = "current"
	SegmentDormant     Segment = "dormant"
	SegmentChurned     Segment = "churned"
)

// Inputs are the as-of-day facts about one user.
type Inputs struct {
	// AgeDays is whole days since signup.
	AgeDays int
	// DistinctStepsFirst14d is distinct steps completed within ActivationWindowDays of signup.
	DistinctStepsFirst14d int
	// SilentDays is whole days since the last activity (0 = active today).
	SilentDays int
	// PriorGapDays is the inactivity gap that preceded the last activity
	// (0 when there was none).
	PriorGapDays int
}

// Classify returns the user's segment. Precedence, first match wins:
// new > activated > resurrected > at_risk > current > dormant > churned.
func Classify(in Inputs) Segment {
	switch {
	case in.AgeDays <= NewUserMaxAgeDays:
		return SegmentNew
	case in.DistinctStepsFirst14d >= ActivationSteps:
		return SegmentActivated
	case in.SilentDays <= ResurrectedWindowDays && in.PriorGapDays >= ResurrectedGapDays:
		return SegmentResurrected
	case in.SilentDays >= CurrentMaxSilentDays && in.SilentDays <= AtRiskMaxSilentDays:
		return SegmentAtRisk
	case in.SilentDays < CurrentMaxSilentDays:
		return SegmentCurrent
	case in.SilentDays <= DormantMaxSilentDays:
		return SegmentDormant
	default:
		return SegmentChurned
	}
}
