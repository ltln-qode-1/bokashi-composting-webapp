// Package faqs is the FAQs content model: an FAQ has an unlimited,
// append-only version history like a tutorial, but its versions carry an
// answer body and tag ids instead of steps. This file is the pure part: types
// and validation. Persistence is in store.go, HTTP in handlers.go.
package faqs

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
)

type Status string

const (
	Draft     Status = "draft"
	InReview  Status = "in_review"
	Scheduled Status = "scheduled"
	Published Status = "published"
	Archived  Status = "archived"
)

const (
	maxTitle = 200
	maxBody  = 20000
)

var (
	ErrInvalid  = errors.New("faqs: invalid content")
	ErrNotFound = errors.New("faqs: not found")
	ErrConflict = errors.New("faqs: conflict")
)

// Content is the editable part of a version. There is no steps field.
type Content struct {
	Title              string   `json:"title"`
	Body               string   `json:"body"`
	TagIDs             []string `json:"tagIds"`
	RelatedTutorialIDs []string `json:"relatedTutorialIds"`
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

// Normalize trims the title and body, turns nil id lists into empty ones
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
	if c.RelatedTutorialIDs == nil {
		c.RelatedTutorialIDs = []string{}
	}
	if err := tutorials.ValidateIDList("tagIds", "tag", c.TagIDs); err != nil {
		return c, fmt.Errorf("%w: %s", ErrInvalid, err)
	}
	if err := tutorials.ValidateIDList("relatedTutorialIds", "tut", c.RelatedTutorialIDs); err != nil {
		return c, fmt.Errorf("%w: %s", ErrInvalid, err)
	}
	return c, nil
}
