package segmentdaily

import "time"

// Segment names and thresholds live here and nowhere else. The names are a
// subset of the user_engagement_segment.segment check constraint.
const (
	SegmentEngaged = "engaged"
	SegmentAtRisk  = "at_risk"
	SegmentDormant = "dormant"

	// RuleVersion keys the rows; bump it when the thresholds change.
	RuleVersion = 1

	// EngagedMaxDays is the most local days since the last activity for a
	// learner to count as engaged.
	EngagedMaxDays = 7
	// AtRiskMaxDays is the most local days since the last activity for a
	// learner to count as at risk; beyond it, or with no activity, dormant.
	AtRiskMaxDays = 30

	dayLayout = "2006-01-02"
)

// Classify returns the segment for a learner whose last activity fell on local
// day lastDay (YYYY-MM-DD, empty for none) when today is local day today. Both
// days are in the learner's own zone, so a day boundary is theirs, not UTC's.
func Classify(lastDay, today string) string {
	days, ok := daysSince(lastDay, today)
	switch {
	case !ok:
		return SegmentDormant
	case days <= EngagedMaxDays:
		return SegmentEngaged
	case days <= AtRiskMaxDays:
		return SegmentAtRisk
	default:
		return SegmentDormant
	}
}

// daysSince is the whole calendar days from last to today, clamped at zero.
func daysSince(last, today string) (int, bool) {
	if last == "" {
		return 0, false
	}
	l, err := time.Parse(dayLayout, last)
	if err != nil {
		return 0, false
	}
	t, err := time.Parse(dayLayout, today)
	if err != nil {
		return 0, false
	}
	d := int(t.Sub(l).Hours() / 24)
	if d < 0 {
		d = 0
	}
	return d, true
}
