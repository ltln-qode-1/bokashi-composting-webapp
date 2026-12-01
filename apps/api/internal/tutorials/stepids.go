package tutorials

import (
	"crypto/rand"
	"fmt"
	"regexp"
)

const (
	stepIDPrefix = "stp_"
	stepIDLen    = 16
	alphanumeric = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

// generatedStepIDRe is the shape of an id this hook assigns: stp_ plus 8 to
// 32 alphanumerics.
var generatedStepIDRe = regexp.MustCompile(`^stp_[A-Za-z0-9]{8,32}$`)

// IsGeneratedStepID reports whether id has the shape of an assigned stepId.
func IsGeneratedStepID(id string) bool { return generatedStepIDRe.MatchString(id) }

// newStepID returns a fresh random stp_ id.
func newStepID() (string, error) {
	b := make([]byte, stepIDLen)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("tutorials: generate stepId: %w", err)
	}
	out := make([]byte, stepIDLen)
	for i, v := range b {
		out[i] = alphanumeric[int(v)%len(alphanumeric)]
	}
	return stepIDPrefix + string(out), nil
}

// PrepareSteps is the pre-validation hook for a version's steps. prev is the
// steps list of the version being edited (nil for a new tutorial) and next is
// the submitted list. It:
//   - assigns a stp_ id to every step submitted without one; ids already
//     present are never rewritten, so a reorder changes position only;
//   - rejects a duplicate stepId inside the list (ErrInvalid);
//   - keeps retired steps: a step in prev that is absent from next comes back
//     at the end of the list with Retired set, never dropped.
func PrepareSteps(prev, next []Step) ([]Step, error) {
	return prepareSteps(prev, next, newStepID)
}

func prepareSteps(prev, next []Step, gen func() (string, error)) ([]Step, error) {
	out := make([]Step, 0, len(next)+len(prev))
	seen := make(map[string]bool, len(next)+len(prev))
	kept := make(map[string]bool, len(next))
	for _, s := range next {
		if s.StepID == "" {
			continue
		}
		if seen[s.StepID] {
			return nil, fmt.Errorf("%w: duplicate stepId %q", ErrInvalid, s.StepID)
		}
		seen[s.StepID] = true
		kept[s.StepID] = true
	}
	for _, p := range prev {
		seen[p.StepID] = true
	}
	for _, s := range next {
		if s.StepID == "" {
			id, err := gen()
			for err == nil && seen[id] {
				id, err = gen()
			}
			if err != nil {
				return nil, err
			}
			seen[id] = true
			s.StepID = id
		}
		out = append(out, s)
	}
	for _, p := range prev {
		if !kept[p.StepID] {
			p.Retired = true
			out = append(out, p)
		}
	}
	return out, nil
}
