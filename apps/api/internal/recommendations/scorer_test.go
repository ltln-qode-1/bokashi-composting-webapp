package recommendations

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func day(n int) time.Time { return now.AddDate(0, 0, -n) }

func ids(items []Item) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it.ContentType+":"+it.ContentID)
	}
	return out
}

func faqIDs(items []Item) []string {
	out := []string{}
	for _, id := range ids(items) {
		if strings.HasPrefix(id, "faq:") {
			out = append(out, id)
		}
	}
	return out
}

func fixture() ScoreInput {
	return ScoreInput{
		Now: now,
		Tutorials: []Tutorial{
			{ID: "t1", Version: 1, PublishedAt: day(100), StepIDs: []string{"s1", "s2"}, TagIDs: []string{"a"}},
			{ID: "t2", Version: 1, PublishedAt: day(50), StepIDs: []string{"s3"}, PrerequisiteTutorialIDs: []string{"t0"}, TagIDs: []string{"b"}},
			{ID: "t3", Version: 1, PublishedAt: day(10), StepIDs: []string{"s4"}, TagIDs: []string{"a"}},
			{ID: "t0", Version: 1, PublishedAt: day(200), StepIDs: []string{"s0"}, TagIDs: []string{"z"}},
		},
		FAQs:               []FAQ{{ID: "f1", Version: 1, PublishedAt: day(5), TutorialID: "t1", TagIDs: []string{"q"}}},
		CompletedTutorials: map[string]bool{"t0": true},
		CompletedSteps:     map[string]bool{"s0": true},
		Events:             []Event{{TutorialID: "t1", StepID: "s1", At: day(1)}},
	}
}

func TestTierOrder(t *testing.T) {
	got := ids(Score(fixture()))
	want := []string{"tutorial:t1", "tutorial:t2", "tutorial:t3", "faq:f1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestTierGapExceedsInternalTerms(t *testing.T) {
	if TierContinueTutorial-TierNextInPath <= maxInternalTerm ||
		TierNextInPath-TierRelatedTag <= maxInternalTerm ||
		TierRelatedTag-TierRelatedFAQ <= maxInternalTerm {
		t.Fatal("tier gap must exceed the max tier-internal term")
	}
	if recencyMax+stalledBonus > maxInternalTerm ||
		recencyMax+segmentBoost > maxInternalTerm ||
		tagOverlapMax+segmentBoost > maxInternalTerm ||
		tagOverlapMax+stalledBonus > maxInternalTerm {
		t.Fatal("internal terms exceed the cap")
	}
}

func TestCompletedNeverCandidates(t *testing.T) {
	in := fixture()
	in.CompletedTutorials["t3"] = true
	in.CompletedSteps["s1"], in.CompletedSteps["s2"] = true, true
	for _, id := range ids(Score(in)) {
		if id == "tutorial:t3" || id == "tutorial:t0" || id == "tutorial:t1" {
			t.Fatalf("completed content %s in slate", id)
		}
	}
}

func TestColdStartRule2ThenFallback(t *testing.T) {
	in := fixture()
	in.Events = []Event{{TutorialID: "t1", StepID: "s1", At: day(30)}}
	got := ids(Score(in))
	want := []string{"tutorial:t3", "tutorial:t2", "tutorial:t1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cold start got %v want %v", got, want)
	}
	for _, tu := range in.Tutorials {
		in.CompletedTutorials[tu.ID] = true
	}
	in.Fallback = []Item{{ContentType: "tutorial", ContentID: "x"}, {ContentType: "tutorial", ContentID: "y"}}
	out := Score(in)
	if len(out) != 2 || out[0].ContentID != "x" || out[0].ReasonCode != ReasonNonPersonalised || out[1].SlotRank != 2 {
		t.Fatalf("fallback got %+v", out)
	}
}

func TestTieBreak(t *testing.T) {
	in := ScoreInput{
		Now: now,
		Tutorials: []Tutorial{
			{ID: "a", StepIDs: []string{"sa"}, PublishedAt: day(1)},
			{ID: "b", StepIDs: []string{"sb"}, PublishedAt: day(1)},
		},
		Events: []Event{
			{TutorialID: "a", StepID: "sa", At: day(1)},
			{TutorialID: "b", StepID: "sb", At: day(1)},
		},
	}
	if got := ids(Score(in)); !reflect.DeepEqual(got, []string{"tutorial:a", "tutorial:b"}) {
		t.Fatalf("id asc tie-break: %v", got)
	}
	in.Tutorials[1].PublishedAt = day(0)
	if got := ids(Score(in)); !reflect.DeepEqual(got, []string{"tutorial:b", "tutorial:a"}) {
		t.Fatalf("publishedAt desc tie-break: %v", got)
	}
	for i := 0; i < 20; i++ {
		if !reflect.DeepEqual(ids(Score(in)), ids(Score(in))) {
			t.Fatal("not deterministic")
		}
	}
}

func TestDiversityCaps(t *testing.T) {
	in := ScoreInput{Now: now, Events: []Event{{TutorialID: "t1", StepID: "s1", At: day(1)}}}
	in.Tutorials = []Tutorial{{ID: "t1", StepIDs: []string{"s1"}, TagIDs: []string{"a"}}}
	for _, id := range []string{"c1", "c2", "c3"} {
		in.Tutorials = append(in.Tutorials, Tutorial{ID: id, StepIDs: []string{id + "s"}, TagIDs: []string{"a"}})
	}
	in.FAQs = []FAQ{
		{ID: "f1", TutorialID: "t1", TagIDs: []string{"q"}},
		{ID: "f2", TutorialID: "t1", TagIDs: []string{"r"}},
	}
	got := ids(Score(in))
	// Tag "a" holds two items; the second FAQ of t1 is dropped.
	want := []string{"tutorial:t1", "tutorial:c1", "faq:f1"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestLimitDefaultAndMax(t *testing.T) {
	in := ScoreInput{Now: now}
	for i := 0; i < 15; i++ {
		id := string(rune('a' + i))
		in.Tutorials = append(in.Tutorials, Tutorial{ID: id, StepIDs: []string{id}})
		in.Events = append(in.Events, Event{TutorialID: id, StepID: id, At: day(1)})
	}
	if n := len(Score(in)); n != DefaultLimit {
		t.Fatalf("default limit %d", n)
	}
	in.Limit = 99
	if n := len(Score(in)); n != MaxLimit {
		t.Fatalf("max limit %d", n)
	}
}

func TestStalledStepUsesConfigAndBoostsFAQ(t *testing.T) {
	in := ScoreInput{
		Now:       now,
		Tutorials: []Tutorial{{ID: "t1", StepIDs: []string{"s1"}}, {ID: "t2", StepIDs: []string{"s2"}}},
		FAQs: []FAQ{
			{ID: "fa", TutorialID: "t1", PublishedAt: day(3)},
			{ID: "fb", TutorialID: "t2", PublishedAt: day(2)},
		},
		Events: []Event{
			{TutorialID: "t1", StepID: "s1", At: now.Add(-10 * time.Hour)},
			{TutorialID: "t2", StepID: "s2", At: now.Add(-1 * time.Hour)},
		},
		IncompleteHours: 6,
	}
	if got := faqIDs(Score(in)); !reflect.DeepEqual(got, []string{"faq:fa", "faq:fb"}) {
		t.Fatalf("stalled FAQ should lead: %v", got)
	}
	in.IncompleteHours = 48
	if got := faqIDs(Score(in)); !reflect.DeepEqual(got, []string{"faq:fb", "faq:fa"}) {
		t.Fatalf("no stall at 48h, newest FAQ first: %v", got)
	}
}

func TestSegmentBoostFailClosed(t *testing.T) {
	in := ScoreInput{
		Now: now,
		Tutorials: []Tutorial{
			{ID: "t0", StepIDs: []string{"s0"}},
			{ID: "a", StepIDs: []string{"sa"}, PrerequisiteTutorialIDs: []string{"t0"}, PublishedAt: day(1)},
			{ID: "b", StepIDs: []string{"sb"}, PrerequisiteTutorialIDs: []string{"t0"}, PublishedAt: day(1)},
		},
		CompletedTutorials: map[string]bool{"t0": true},
		Events:             []Event{{TutorialID: "t0", StepID: "s0", At: day(1)}},
	}
	if got := ids(Score(in)); got[0] != "tutorial:a" {
		t.Fatalf("no boost: %v", got)
	}
	in.SegmentTutorials = map[string]bool{"b": true}
	if got := ids(Score(in)); got[0] != "tutorial:b" {
		t.Fatalf("boosted: %v", got)
	}
}
