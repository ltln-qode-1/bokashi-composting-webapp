// Package gamification holds the pure rule evaluator for badges, challenges
// and streaks (DSL v1). It performs no I/O: the same Step function serves live
// intake (events per user in occurred_at order) and replay.
package gamification

import (
	"log/slog"
	"time"
)

// Rule and condition constants.
const (
	DSLVersion = "1"

	KindBadge     = "badge"
	KindChallenge = "challenge"
	KindStreak    = "streak"

	CondCount           = "count"
	CondSequence        = "sequence"
	CondConsecutiveDays = "consecutive_days"
	CondAll             = "all"
	CondAny             = "any"

	MetricCount = "count"
	MetricSum   = "sum"

	GraceNone        = "none"
	GracePreEquipped = "pre_equipped_token"

	RewardBadge  = "badge"
	RewardPoints = "points"

	RepeatOnce          = "once"
	RepeatOncePerWindow = "once_per_window"
	RepeatUnlimited     = "unlimited"
)

// Bounds enforced by Validate and Step.
const (
	MaxBufferEntries       = 10000
	MaxCountUnwindowed     = 1000000
	MaxWithinSeconds       = 31536000
	MaxFilterTags          = 20
	MaxFilterCategories    = 20
	MaxFieldPredicates     = 5
	MinSequenceSteps       = 2
	MaxSequenceSteps       = 5
	MaxConsecutiveDays     = 366
	MaxWindowDays          = 366
	MaxCompositeChildren   = 5
	MaxGraceHours          = 12
	MaxPoints              = 10000
	DefaultBudget          = 50 * time.Millisecond
	budgetCheckEveryLoopOp = 256
)

// Rule is one gamification rule body.
type Rule struct {
	ID            string     `json:"id"`
	Version       int        `json:"version"`
	DSL           string     `json:"dsl"`
	Kind          string     `json:"kind"`
	Event         string     `json:"event"`
	Filter        *Filter    `json:"filter,omitempty"`
	Condition     Condition  `json:"condition"`
	Window        *Window    `json:"window,omitempty"`
	Streak        *StreakCfg `json:"streak,omitempty"`
	Reward        Reward     `json:"reward"`
	Repeatability string     `json:"repeatability"`
}

// Filter narrows which events a rule (or a sequence step) looks at. A listed
// tags/categories set matches when the event carries at least one of them;
// every field predicate must hold.
type Filter struct {
	Tags            []string         `json:"tags,omitempty"`
	Categories      []string         `json:"categories,omitempty"`
	FieldPredicates []FieldPredicate `json:"fieldPredicates,omitempty"`
}

// FieldPredicate compares one event field with a constant. Op is one of
// lte, gte, lt, gt, eq, neq.
type FieldPredicate struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value any    `json:"value"`
}

// Condition is a leaf (count, sequence, consecutive_days) or a flat
// all/any composite of at most MaxCompositeChildren leaves.
type Condition struct {
	Type string `json:"type"`

	// count
	Metric        string `json:"metric,omitempty"`
	Field         string `json:"field,omitempty"`
	Min           int64  `json:"min,omitempty"`
	WithinSeconds int64  `json:"withinSeconds,omitempty"`

	// sequence
	Steps []SequenceStep `json:"steps,omitempty"`

	// consecutive_days
	Days  int    `json:"days,omitempty"`
	Grace *Grace `json:"grace,omitempty"`

	// all / any
	Children []Condition `json:"children,omitempty"`
}

// SequenceStep is one ordered step of a sequence condition.
type SequenceStep struct {
	Event  string  `json:"event"`
	Filter *Filter `json:"filter,omitempty"`
}

// Grace configures streak forgiveness. Only mode "none" is supported.
type Grace struct {
	Mode string `json:"mode"`
}

// Window bounds a challenge: events outside [StartsAt, EndsAt) are ignored.
type Window struct {
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
}

// StreakCfg is the streak-kind configuration.
type StreakCfg struct {
	GraceHours int    `json:"graceHours"`
	TZSource   string `json:"tzSource"`
}

// Reward is what an award grants.
type Reward struct {
	Type    string `json:"type"`
	BadgeID string `json:"badgeId,omitempty"`
	Points  int    `json:"points,omitempty"`
}

// Event is the evaluator input.
type Event struct {
	EventID    string         `json:"event_id"`
	Event      string         `json:"event"`
	OccurredAt time.Time      `json:"occurred_at"`
	Tags       []string       `json:"tags,omitempty"`
	Categories []string       `json:"categories,omitempty"`
	Fields     map[string]any `json:"fields,omitempty"`
}

// Entry is one buffered observation of a windowed count: unix milliseconds
// and the summed value (1 for the count metric).
type Entry struct {
	TS    int64   `json:"ts"`
	Value float64 `json:"value"`
}

// State is the per (user, rule) evaluator state. One struct serves every
// condition type; unused fields stay zero. Composite conditions keep one
// child State per child plus the satisfied flags.
type State struct {
	// count (unwindowed)
	N   int64   `json:"n,omitempty"`
	Sum float64 `json:"sum,omitempty"`
	// count (windowed)
	Entries []Entry `json:"entries,omitempty"`

	// sequence
	Next      int   `json:"next,omitempty"`
	StartedAt int64 `json:"startedAt,omitempty"`

	// consecutive_days (days are local YYYY-MM-DD)
	LastDay  string `json:"lastDay,omitempty"`
	Run      int    `json:"run,omitempty"`
	RunStart string `json:"runStart,omitempty"`

	// all / any
	Satisfied []bool  `json:"satisfied,omitempty"`
	Children  []State `json:"children,omitempty"`
}

// Outage is a platform outage window; days overlapping it neither extend nor
// break a streak.
type Outage struct {
	Start time.Time
	End   time.Time
}

// Options carries the per-account and per-run context of one evaluation.
type Options struct {
	// Timezone is the account IANA timezone; UTC when empty or invalid.
	Timezone string
	Outages  []Outage
	// Budget is the per-evaluation time limit; DefaultBudget when zero.
	Budget time.Duration
	// Now is the clock used for the budget; time.Now when nil.
	Now    func() time.Time
	Logger *slog.Logger
}

// Award is a candidate award; award_key makes it idempotent downstream.
type Award struct {
	RuleID        string    `json:"rule_id"`
	RuleVersion   int       `json:"rule_version"`
	AwardKey      string    `json:"award_key"`
	Reward        Reward    `json:"reward"`
	SourceEventID string    `json:"source_event_id"`
	OccurredAt    time.Time `json:"occurred_at"`
}

// Result is the outcome of one Step.
type Result struct {
	State  State
	Awards []Award
	// BudgetExceeded is true when the evaluation hit its time budget; State is
	// then the unchanged input state and Awards is empty.
	BudgetExceeded bool
}
