package recommendations

import (
	"sort"
	"time"
)

// Reason codes produced by the rule-based scorer, one per tier.
const (
	ReasonContinueTutorial = "continue_tutorial"
	ReasonNextInPath       = "next_in_path"
	ReasonRelatedTag       = "related_tag"
	ReasonRelatedFAQ       = "related_faq"
)

// Tier bases. The largest tier-internal term (maxInternalTerm) is below the
// gap between tiers, so a lower tier can never outrank a higher one.
const (
	TierContinueTutorial = 400
	TierNextInPath       = 300
	TierRelatedTag       = 200
	TierRelatedFAQ       = 100
)

// Tier-internal terms. Each tier adds at most maxInternalTerm.
const (
	maxInternalTerm = 65

	recencyMax    = 40 // newest published item among the candidates
	stalledBonus  = 25 // continue_tutorial / related_faq on a stalled step
	tagOverlapPer = 10 // related_tag and related_faq, per shared tag
	tagOverlapMax = 40
	segmentBoost  = 25 // learner's segment prefers the item (tiers 2 and 3 only)
)

// Slate size and history window.
const (
	DefaultLimit  = 5
	MaxLimit      = 10
	ColdStartDays = 14

	maxPerTag         = 2
	maxFAQPerTutorial = 1
)

// DefaultIncompleteHours is the INCOMPLETE_HOURS value decided at M0 (D5):
// a started step with no completion after this long counts as stalled.
// Callers override it through ScoreInput.IncompleteHours (config).
const DefaultIncompleteHours = 48

// Tutorial is a published tutorial as read from the content bundle.
type Tutorial struct {
	ID                      string
	Version                 int
	PublishedAt             time.Time
	StepIDs                 []string
	PrerequisiteTutorialIDs []string
	RelatedTutorialIDs      []string
	TagIDs                  []string
}

// FAQ is a published FAQ as read from the content bundle.
type FAQ struct {
	ID          string
	Version     int
	PublishedAt time.Time
	TutorialID  string
	TagIDs      []string
}

// Event is one learner activity row: the learner touched a step of a tutorial.
type Event struct {
	TutorialID string
	StepID     string
	At         time.Time
}

// ScoreInput is everything the scorer reads; it performs no I/O.
type ScoreInput struct {
	Now                time.Time
	Limit              int
	IncompleteHours    int
	Tutorials          []Tutorial
	FAQs               []FAQ
	Events             []Event
	CompletedTutorials map[string]bool
	CompletedSteps     map[string]bool // step id -> completed
	// SegmentTutorials holds tutorial ids boosted for the learner's segment,
	// read from the internal segment endpoint. Nil when the endpoint failed
	// (fail-closed: no boost).
	SegmentTutorials map[string]bool
	// Fallback is the non-personalised list used when cold start finds no
	// next_in_path candidate.
	Fallback []Item
}

type scored struct {
	item      Item
	score     int
	published time.Time
	tags      []string
	faqOf     string // tutorial id for FAQs
}

// Score builds the slate for one learner. Same inputs give the same slate.
func Score(in ScoreInput) []Item {
	limit := in.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	if limit > MaxLimit {
		limit = MaxLimit
	}
	hours := in.IncompleteHours
	if hours <= 0 {
		hours = DefaultIncompleteHours
	}

	tutorials := map[string]Tutorial{}
	for _, t := range in.Tutorials {
		tutorials[t.ID] = t
	}

	window := in.Now.AddDate(0, 0, -ColdStartDays)
	recent := false
	last := map[string]time.Time{}      // tutorial -> latest event
	started := map[string]bool{}        // tutorials with any event
	stalledTutorial := map[string]bool{} // tutorial has a stalled step
	stepSeen := map[string]time.Time{}
	stepTutorial := map[string]string{}
	for _, e := range in.Events {
		if e.At.After(window) {
			recent = true
		}
		started[e.TutorialID] = true
		if e.At.After(last[e.TutorialID]) {
			last[e.TutorialID] = e.At
		}
		if e.StepID != "" && !in.CompletedSteps[e.StepID] && e.At.After(stepSeen[e.StepID]) {
			stepSeen[e.StepID] = e.At
			stepTutorial[e.StepID] = e.TutorialID
		}
	}
	stallCut := in.Now.Add(-time.Duration(hours) * time.Hour)
	for step, at := range stepSeen {
		if !at.After(stallCut) {
			stalledTutorial[stepTutorial[step]] = true
		}
	}

	var newest time.Time
	for _, t := range in.Tutorials {
		if t.PublishedAt.After(newest) {
			newest = t.PublishedAt
		}
	}
	recency := func(p time.Time) int {
		if newest.IsZero() || p.IsZero() {
			return 0
		}
		age := newest.Sub(p)
		const span = 365 * 24 * time.Hour
		if age >= span {
			return 0
		}
		return int(float64(recencyMax) * (1 - float64(age)/float64(span)))
	}
	seg := func(id string) int {
		if in.SegmentTutorials[id] {
			return segmentBoost
		}
		return 0
	}

	open := func(t Tutorial) bool {
		if in.CompletedTutorials[t.ID] {
			return false
		}
		for _, s := range t.StepIDs {
			if !in.CompletedSteps[s] {
				return true
			}
		}
		return len(t.StepIDs) == 0
	}
	prereqsDone := func(t Tutorial) bool {
		for _, p := range t.PrerequisiteTutorialIDs {
			if !in.CompletedTutorials[p] {
				return false
			}
		}
		return true
	}
	tutItem := func(t Tutorial, reason string) Item {
		return Item{ContentType: "tutorial", ContentID: t.ID, ContentVersion: t.Version, ReasonCode: reason}
	}

	best := map[string]scored{} // content key -> highest-tier candidate
	add := func(key string, c scored) {
		if cur, ok := best[key]; ok && cur.score >= c.score {
			return
		}
		best[key] = c
	}

	if !recent {
		// Cold start: rule 2 by publishedAt desc, else the non-personalised list.
		var out []scored
		for _, t := range in.Tutorials {
			if open(t) && prereqsDone(t) {
				out = append(out, scored{item: tutItem(t, ReasonNextInPath), published: t.PublishedAt, tags: t.TagIDs})
			}
		}
		if len(out) == 0 {
			items := make([]Item, 0, limit)
			for i, it := range in.Fallback {
				if i >= limit {
					break
				}
				it.SlotRank = i + 1
				it.ReasonCode = ReasonNonPersonalised
				items = append(items, it)
			}
			return items
		}
		sortScored(out)
		return pick(out, limit)
	}

	// Tier 1: tutorials in progress.
	for _, t := range in.Tutorials {
		if !started[t.ID] || !open(t) {
			continue
		}
		s := TierContinueTutorial + recencyOfLast(in.Now, last[t.ID])
		if stalledTutorial[t.ID] {
			s += stalledBonus
		}
		add("tutorial:"+t.ID, scored{item: tutItem(t, ReasonContinueTutorial), score: s, published: t.PublishedAt, tags: t.TagIDs})
	}

	// Tier 2: next in path, every prerequisite done and at least one declared.
	for _, t := range in.Tutorials {
		if !open(t) || started[t.ID] || len(t.PrerequisiteTutorialIDs) == 0 || !prereqsDone(t) {
			continue
		}
		add("tutorial:"+t.ID, scored{item: tutItem(t, ReasonNextInPath), score: TierNextInPath + recency(t.PublishedAt) + seg(t.ID), published: t.PublishedAt, tags: t.TagIDs})
	}

	// Tier 3: related by tag or by relatedTutorialIds of tutorials the learner has touched.
	engagedTags := map[string]bool{}
	related := map[string]bool{}
	for id := range started {
		if t, ok := tutorials[id]; ok {
			for _, g := range t.TagIDs {
				engagedTags[g] = true
			}
			for _, r := range t.RelatedTutorialIDs {
				related[r] = true
			}
		}
	}
	for id := range in.CompletedTutorials {
		if t, ok := tutorials[id]; ok {
			for _, g := range t.TagIDs {
				engagedTags[g] = true
			}
			for _, r := range t.RelatedTutorialIDs {
				related[r] = true
			}
		}
	}
	for _, t := range in.Tutorials {
		if !open(t) || started[t.ID] {
			continue
		}
		n := overlap(t.TagIDs, engagedTags)
		if n == 0 && !related[t.ID] {
			continue
		}
		s := TierRelatedTag + minInt(tagOverlapMax, n*tagOverlapPer) + seg(t.ID)
		add("tutorial:"+t.ID, scored{item: tutItem(t, ReasonRelatedTag), score: s, published: t.PublishedAt, tags: t.TagIDs})
	}

	// Tier 4: FAQs of tutorials in progress, stalled ones weighted up.
	for _, f := range in.FAQs {
		if !started[f.TutorialID] || in.CompletedTutorials[f.TutorialID] {
			continue
		}
		s := TierRelatedFAQ + minInt(tagOverlapMax, overlap(f.TagIDs, engagedTags)*tagOverlapPer)
		if stalledTutorial[f.TutorialID] {
			s += stalledBonus
		}
		add("faq:"+f.ID, scored{
			item:      Item{ContentType: "faq", ContentID: f.ID, ContentVersion: f.Version, ReasonCode: ReasonRelatedFAQ},
			score:     s,
			published: f.PublishedAt,
			tags:      f.TagIDs,
			faqOf:     f.TutorialID,
		})
	}

	all := make([]scored, 0, len(best))
	for _, c := range best {
		all = append(all, c)
	}
	sortScored(all)
	return pick(all, limit)
}

// recencyOfLast scores how recently the learner touched a tutorial, within
// recencyMax: full marks inside a day, none after 30 days.
func recencyOfLast(now, at time.Time) int {
	age := now.Sub(at)
	const span = 30 * 24 * time.Hour
	if age < 0 {
		age = 0
	}
	if age >= span {
		return 0
	}
	return int(float64(recencyMax) * (1 - float64(age)/float64(span)))
}

// sortScored orders by score desc, publishedAt desc, id asc.
func sortScored(s []scored) {
	sort.SliceStable(s, func(i, j int) bool {
		if s[i].score != s[j].score {
			return s[i].score > s[j].score
		}
		if !s[i].published.Equal(s[j].published) {
			return s[i].published.After(s[j].published)
		}
		return s[i].item.ContentID < s[j].item.ContentID
	})
}

// pick applies the diversity caps and the limit to a sorted candidate list.
func pick(sorted []scored, limit int) []Item {
	tagCount := map[string]int{}
	faqPerTutorial := map[string]int{}
	items := make([]Item, 0, limit)
	for _, c := range sorted {
		if len(items) == limit {
			break
		}
		if c.faqOf != "" && faqPerTutorial[c.faqOf] >= maxFAQPerTutorial {
			continue
		}
		full := false
		for _, g := range c.tags {
			if tagCount[g] >= maxPerTag {
				full = true
				break
			}
		}
		if full {
			continue
		}
		for _, g := range c.tags {
			tagCount[g]++
		}
		if c.faqOf != "" {
			faqPerTutorial[c.faqOf]++
		}
		it := c.item
		it.SlotRank = len(items) + 1
		items = append(items, it)
	}
	return items
}

func overlap(tags []string, set map[string]bool) int {
	n := 0
	for _, g := range tags {
		if set[g] {
			n++
		}
	}
	return n
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
