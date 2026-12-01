package store

import "context"

// StepRef identifies one step of one tutorial.
type StepRef struct {
	TutorialID string
	StepID     string
}

// CompletedSet is what a learner has already finished, for recommendation
// exclusion. It never depends on a consent grant.
type CompletedSet struct {
	TutorialIDs []string
	Steps       []StepRef
}

// LearnerCompletedSet returns the tutorial ids and (tutorial, step) pairs the
// user has completed, read from learner_completions only. A learner with no
// completions gets an empty set and no error.
func (q *Queries) LearnerCompletedSet(ctx context.Context, userID string) (CompletedSet, error) {
	rows, err := q.ListLearnerCompletions(ctx, userID)
	if err != nil {
		return CompletedSet{}, err
	}
	set := CompletedSet{TutorialIDs: []string{}, Steps: []StepRef{}}
	for _, r := range rows {
		switch r.Kind {
		case "tutorial_completed":
			set.TutorialIDs = append(set.TutorialIDs, r.TutorialID)
		case "step_completed":
			set.Steps = append(set.Steps, StepRef{TutorialID: r.TutorialID, StepID: r.StepID})
		}
	}
	return set, nil
}
