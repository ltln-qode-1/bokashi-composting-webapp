// Package tutorials is the tutorials content model: a tutorial has an
// unlimited, append-only version history, and each version holds an ordered
// steps list and a list of stable tag ids. This file is the pure part:
// types and validation. Persistence is in store.go, HTTP in handlers.go.
package tutorials

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Status string

const (
	Draft     Status = "draft"
	Scheduled Status = "scheduled"
	Published Status = "published"
	Archived  Status = "archived"
)

const (
	maxTitle = 200
	maxSteps = 200
	maxTags  = 100
)

var (
	ErrInvalid  = errors.New("tutorials: invalid content")
	ErrNotFound = errors.New("tutorials: not found")
	ErrConflict = errors.New("tutorials: conflict")

	tagIDRe  = regexp.MustCompile(`^tag_[a-z0-9_-]{1,64}$`)
	stepIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// Step is one row of a version's steps list. Its position in the slice is
// its order; Retired hides it from learners without losing its id.
type Step struct {
	StepID  string `json:"stepId"`
	Body    string `json:"body"`
	Retired bool   `json:"retired"`
}

// Content is the editable part of a version.
type Content struct {
	Title  string   `json:"title"`
	Steps  []Step   `json:"steps"`
	TagIDs []string `json:"tagIds"`
}

// Version is one entry in a tutorial's history.
type Version struct {
	TutorialID  string     `json:"tutorialId"`
	VersionNo   int        `json:"versionNo"`
	Status      Status     `json:"status"`
	AuthorID    string     `json:"authorId"`
	PublishAt   *time.Time `json:"publishAt"`
	PublishedAt *time.Time `json:"publishedAt"`
	CreatedAt   time.Time  `json:"createdAt"`
	Content
}

// Normalize trims the title, turns nil lists into empty ones and validates.
// Steps keep the order given; every stepId must be unique within the version.
func Normalize(c Content) (Content, error) {
	c.Title = strings.TrimSpace(c.Title)
	if c.Title == "" || len([]rune(c.Title)) > maxTitle {
		return c, fmt.Errorf("%w: title must be 1-%d characters", ErrInvalid, maxTitle)
	}
	if c.Steps == nil {
		c.Steps = []Step{}
	}
	if c.TagIDs == nil {
		c.TagIDs = []string{}
	}
	if len(c.Steps) > maxSteps {
		return c, fmt.Errorf("%w: at most %d steps", ErrInvalid, maxSteps)
	}
	seen := make(map[string]bool, len(c.Steps))
	for i, s := range c.Steps {
		if !stepIDRe.MatchString(s.StepID) {
			return c, fmt.Errorf("%w: steps[%d].stepId is malformed", ErrInvalid, i)
		}
		if seen[s.StepID] {
			return c, fmt.Errorf("%w: duplicate stepId %q", ErrInvalid, s.StepID)
		}
		seen[s.StepID] = true
		if strings.TrimSpace(s.Body) == "" {
			return c, fmt.Errorf("%w: steps[%d].body is empty", ErrInvalid, i)
		}
	}
	if len(c.TagIDs) > maxTags {
		return c, fmt.Errorf("%w: at most %d tags", ErrInvalid, maxTags)
	}
	seenTag := make(map[string]bool, len(c.TagIDs))
	for _, t := range c.TagIDs {
		if !tagIDRe.MatchString(t) {
			return c, fmt.Errorf("%w: tag id %q must look like tag_<slug>", ErrInvalid, t)
		}
		if seenTag[t] {
			return c, fmt.Errorf("%w: duplicate tag id %q", ErrInvalid, t)
		}
		seenTag[t] = true
	}
	return c, nil
}

// NextVersionNo returns the number for a new version given the existing ones.
// Numbers only grow, so history is unlimited and never reused.
func NextVersionNo(existing []int) int {
	max := 0
	for _, n := range existing {
		if n > max {
			max = n
		}
	}
	return max + 1
}
