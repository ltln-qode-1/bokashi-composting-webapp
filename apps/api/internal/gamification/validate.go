package gamification

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// ErrInvalidRule wraps every validation failure.
var ErrInvalidRule = errors.New("invalid gamification rule")

// ErrBufferFull is returned when a windowed count would exceed
// MaxBufferEntries; the buffer is never silently truncated.
var ErrBufferFull = errors.New("windowed buffer full")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidRule, fmt.Sprintf(format, args...))
}

// Validate checks a rule against DSL v1 and fails closed on anything unknown.
func Validate(r Rule) error {
	if r.DSL != DSLVersion {
		return invalid("unsupported dsl %q", r.DSL)
	}
	if r.ID == "" {
		return invalid("id is required")
	}
	if !slices.Contains([]string{KindBadge, KindChallenge, KindStreak}, r.Kind) {
		return invalid("unknown kind %q", r.Kind)
	}
	if err := validateFilter(r.Filter); err != nil {
		return err
	}
	if err := validateCondition(r, r.Condition, false); err != nil {
		return err
	}
	if r.Kind == KindStreak && r.Condition.Type != CondConsecutiveDays {
		return invalid("streak rule needs a consecutive_days condition")
	}
	switch r.Reward.Type {
	case RewardBadge:
		if r.Reward.BadgeID == "" {
			return invalid("badge reward needs badgeId")
		}
	case RewardPoints:
		if r.Reward.Points < 1 || r.Reward.Points > MaxPoints {
			return invalid("points must be 1..%d", MaxPoints)
		}
	default:
		return invalid("unknown reward type %q", r.Reward.Type)
	}
	if r.Kind == KindChallenge && r.Window != nil && !r.Window.EndsAt.After(r.Window.StartsAt) {
		return invalid("window endsAt must be after startsAt")
	}
	if r.Window != nil && r.Window.EndsAt.Sub(r.Window.StartsAt) > MaxWindowDays*24*time.Hour {
		return invalid("window must be at most %d days", MaxWindowDays)
	}
	if err := validateTagBadge(r); err != nil {
		return err
	}
	if r.Kind == KindStreak && r.Streak != nil {
		if r.Streak.GraceHours < 0 || r.Streak.GraceHours > MaxGraceHours {
			return invalid("graceHours must be 0..%d", MaxGraceHours)
		}
		if r.Streak.TZSource != "account" {
			return invalid("tzSource must be account")
		}
	}
	switch r.Repeatability {
	case RepeatOnce, RepeatUnlimited:
	case RepeatOncePerWindow:
		if r.Kind == KindChallenge && r.Window == nil {
			return invalid("once_per_window challenge needs a window")
		}
		if r.Kind == KindBadge {
			return invalid("once_per_window is not valid for a badge")
		}
	default:
		return invalid("unknown repeatability %q", r.Repeatability)
	}
	return nil
}

func validateFilter(f *Filter) error {
	if f == nil {
		return nil
	}
	if len(f.Tags) > MaxFilterTags || len(f.Categories) > MaxFilterCategories {
		return invalid("filter tags/categories exceed %d", MaxFilterTags)
	}
	if len(f.FieldPredicates) > MaxFieldPredicates {
		return invalid("filter has more than %d field predicates", MaxFieldPredicates)
	}
	for _, p := range f.FieldPredicates {
		if p.Field == "" || !slices.Contains([]string{"lte", "gte", "lt", "gt", "eq", "neq"}, p.Op) {
			return invalid("bad field predicate %q %q", p.Field, p.Op)
		}
	}
	return nil
}

func validateCondition(r Rule, c Condition, nested bool) error {
	switch c.Type {
	case CondCount:
		if c.Metric != MetricCount && c.Metric != MetricSum {
			return invalid("count metric must be count or sum")
		}
		if c.Metric == MetricSum && c.Field == "" {
			return invalid("sum metric needs a field")
		}
		if c.WithinSeconds < 0 || c.WithinSeconds > MaxWithinSeconds {
			return invalid("withinSeconds must be 1..%d", MaxWithinSeconds)
		}
		limit := int64(MaxCountUnwindowed)
		if c.WithinSeconds > 0 {
			limit = MaxBufferEntries
		}
		if c.Min < 1 || c.Min > limit {
			return invalid("count min must be 1..%d", limit)
		}
		if r.Event == "" {
			return invalid("event is required")
		}
	case CondSequence:
		if len(c.Steps) < MinSequenceSteps || len(c.Steps) > MaxSequenceSteps {
			return invalid("sequence needs %d..%d steps", MinSequenceSteps, MaxSequenceSteps)
		}
		if c.WithinSeconds < 0 || c.WithinSeconds > MaxWithinSeconds {
			return invalid("withinSeconds must be 1..%d", MaxWithinSeconds)
		}
		for _, s := range c.Steps {
			if s.Event == "" {
				return invalid("sequence step needs an event")
			}
			if err := validateFilter(s.Filter); err != nil {
				return err
			}
		}
	case CondConsecutiveDays:
		if c.Days < 1 || c.Days > MaxConsecutiveDays {
			return invalid("days must be 1..%d", MaxConsecutiveDays)
		}
		if c.Grace != nil {
			switch c.Grace.Mode {
			case "", GraceNone:
			case GracePreEquipped:
				return invalid("grace.mode pre_equipped_token: freezes deferred")
			default:
				return invalid("unknown grace.mode %q", c.Grace.Mode)
			}
		}
		if r.Event == "" {
			return invalid("event is required")
		}
	case CondAll, CondAny:
		if nested {
			return invalid("%s cannot be nested", c.Type)
		}
		if len(c.Children) < 1 || len(c.Children) > MaxCompositeChildren {
			return invalid("%s needs 1..%d children", c.Type, MaxCompositeChildren)
		}
		for _, ch := range c.Children {
			if err := validateCondition(r, ch, true); err != nil {
				return err
			}
		}
	default:
		return invalid("unknown condition type %q", c.Type)
	}
	return nil
}

// validateTagBadge enforces V4: on a badge whose filter lists tags, every
// sequence step (at the top level or under all/any) keeps those tags in its
// own filter, so a step cannot widen the badge past its tag.
func validateTagBadge(r Rule) error {
	if r.Kind != KindBadge || r.Filter == nil || len(r.Filter.Tags) == 0 {
		return nil
	}
	conds := []Condition{r.Condition}
	if r.Condition.Type == CondAll || r.Condition.Type == CondAny {
		conds = r.Condition.Children
	}
	for _, c := range conds {
		for _, s := range c.Steps {
			for _, tag := range r.Filter.Tags {
				if s.Filter == nil || !slices.Contains(s.Filter.Tags, tag) {
					return invalid("tag filter %q must be kept on every step of a tag badge", tag)
				}
			}
		}
	}
	return nil
}
