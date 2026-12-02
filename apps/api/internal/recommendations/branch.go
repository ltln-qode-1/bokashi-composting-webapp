package recommendations

// Basis names which branch produced a slate.
const (
	BasisPersonalised    = "personalised"
	BasisNonPersonalised = "non_personalised"
	BasisHoldout         = "holdout"
)

// ReasonNonPersonalised is the reasonCode on every non-personalised item and slate.
const ReasonNonPersonalised = "non_personalised"

// ArmNone is the arm reported when the learner is not in the experiment.
const ArmNone = "none"

// ArmHoldout is the arm whose learners get an empty slate.
const ArmHoldout = "holdout"

// Decide is the branch decision. Personalisation needs a standing grant and no
// open profiling objection; a missing record, a rejection or a withdrawal all
// reach it as granted=false, so the default is the non-personalised branch.
func Decide(granted, objected bool) string {
	if granted && !objected {
		return BasisPersonalised
	}
	return BasisNonPersonalised
}
