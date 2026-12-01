// Package faqs is the FAQs content model: an FAQ has an unlimited,
// append-only version history like a tutorial, but its versions carry an
// answer body and tag ids instead of steps. This file is the pure part: types
// and validation. Persistence is in store.go, HTTP in handlers.go.
package faqs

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
	maxBody  = 20000
	maxTags  = 100
)

var (
	ErrInvalid  = errors.New("faqs: invalid content")
	ErrNotFound = errors.New("faqs: not found")
	ErrConflict = errors.New("faqs: conflict")

	tagIDRe = regexp.MustCompile(`^tag_[a-z0-9_-]{1,64}$`)
)

// Content is the editable part of a version. There is no steps field.
type Content struct {
	Title  string   `json:"title"`
	Body   string   `json:"body"`
	TagIDs []string `json:"tagIds"`
}

// Version is one entry in an FAQ's history.
type Version struct {
	FAQID       string     `json:"faqId"`
	VersionNo   int        `json:"versionNo"`
	Status      Status     `json:"status"`
	AuthorID    string     `json:"authorId"`
	PublishAt   *time.Time `json:"publishAt"`
	PublishedAt *time.Time `json:"publishedAt"`
	CreatedAt   time.Time  `json:"createdAt"`
	Content
}

// Normalize trims the title and body, turns a nil tag list into an empty one
// and validates.
func Normalize(c Content) (Content, error) {
	c.Title = strings.TrimSpace(c.Title)
	c.Body = strings.TrimSpace(c.Body)
	if c.Title == "" || len([]rune(c.Title)) > maxTitle {
		return c, fmt.Errorf("%w: title must be 1-%d characters", ErrInvalid, maxTitle)
	}
	if c.Body == "" || len([]rune(c.Body)) > maxBody {
		return c, fmt.Errorf("%w: body must be 1-%d characters", ErrInvalid, maxBody)
	}
	if c.TagIDs == nil {
		c.TagIDs = []string{}
	}
	if len(c.TagIDs) > maxTags {
		return c, fmt.Errorf("%w: at most %d tags", ErrInvalid, maxTags)
	}
	seen := make(map[string]bool, len(c.TagIDs))
	for _, t := range c.TagIDs {
		if !tagIDRe.MatchString(t) {
			return c, fmt.Errorf("%w: tag id %q must look like tag_<slug>", ErrInvalid, t)
		}
		if seen[t] {
			return c, fmt.Errorf("%w: duplicate tag id %q", ErrInvalid, t)
		}
		seen[t] = true
	}
	return c, nil
}
