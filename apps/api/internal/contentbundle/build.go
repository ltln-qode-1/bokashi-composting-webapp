// Package contentbundle builds the content bundle: the canonical JSON of every
// published tutorial and FAQ, stored once per (locale, bundle_version) in
// content_bundle. A rebuild whose checksum matches the latest row writes
// nothing. Rebuilds run from a Postgres-backed queue (queue.go, worker.go).
// Drafts, scheduled and archived versions never appear in a bundle.
package contentbundle

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/faqs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
)

// DefaultLocale is the locale the app ships in (UI copy is Vietnamese only).
const DefaultLocale = "vi"

// Tutorial is the bundle's view of a published tutorial version.
type Tutorial struct {
	ID                      string           `json:"id"`
	VersionNo               int              `json:"versionNo"`
	Title                   string           `json:"title"`
	Steps                   []tutorials.Step `json:"steps"`
	TagIDs                  []string         `json:"tagIds"`
	PrerequisiteTutorialIDs []string         `json:"prerequisiteTutorialIds"`
}

// FAQ is the bundle's view of a published FAQ version.
type FAQ struct {
	ID                 string   `json:"id"`
	VersionNo          int      `json:"versionNo"`
	Title              string   `json:"title"`
	Body               string   `json:"body"`
	TagIDs             []string `json:"tagIds"`
	RelatedTutorialIDs []string `json:"relatedTutorialIds"`
}

// Content is the payload that is checksummed.
type Content struct {
	Tutorials []Tutorial `json:"tutorials"`
	FAQs      []FAQ      `json:"faqs"`
}

// Built is a rendered bundle ready to store.
type Built struct {
	Body     []byte
	Checksum string
}

// ETag is the checksum in quotes, as sent in an ETag header.
func (b Built) ETag() string { return `"` + b.Checksum + `"` }

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// FromVersions maps published versions to bundle content. It keeps only
// versions whose status is published, so a caller that passes a mixed list
// still cannot leak a draft.
func FromVersions(ts []tutorials.Version, fs []faqs.Version) Content {
	c := Content{Tutorials: []Tutorial{}, FAQs: []FAQ{}}
	for _, v := range ts {
		if v.Status != tutorials.Published {
			continue
		}
		steps := v.Steps
		if steps == nil {
			steps = []tutorials.Step{}
		}
		c.Tutorials = append(c.Tutorials, Tutorial{
			ID: v.TutorialID, VersionNo: v.VersionNo, Title: v.Title, Steps: steps,
			TagIDs: nonNil(v.TagIDs), PrerequisiteTutorialIDs: nonNil(v.PrerequisiteTutorialIDs),
		})
	}
	for _, v := range fs {
		if v.Status != faqs.Published {
			continue
		}
		c.FAQs = append(c.FAQs, FAQ{
			ID: v.FAQID, VersionNo: v.VersionNo, Title: v.Title, Body: v.Body, TagIDs: nonNil(v.TagIDs),
			RelatedTutorialIDs: nonNil(v.RelatedTutorialIDs),
		})
	}
	return c
}

// Build renders c as canonical JSON and checksums it. Structs marshal their
// fields in declaration order and the lists are sorted by id, so the same
// published content always yields the same bytes, whatever order the
// database returned it in.
func Build(c Content) (Built, error) {
	sort.Slice(c.Tutorials, func(i, j int) bool { return c.Tutorials[i].ID < c.Tutorials[j].ID })
	sort.Slice(c.FAQs, func(i, j int) bool { return c.FAQs[i].ID < c.FAQs[j].ID })
	body, err := json.Marshal(c)
	if err != nil {
		return Built{}, err
	}
	sum := sha256.Sum256(body)
	return Built{Body: body, Checksum: hex.EncodeToString(sum[:])}, nil
}
