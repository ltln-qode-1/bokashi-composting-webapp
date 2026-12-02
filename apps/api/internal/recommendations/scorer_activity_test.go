package recommendations

import (
	"testing"
	"time"
)

func activityInput(now time.Time) ScoreInput {
	return ScoreInput{
		Now: now,
		Tutorials: []Tutorial{
			{ID: "tutA", Version: 1, StepIDs: []string{"a1", "a2"}, PublishedAt: now.AddDate(0, 0, -30)},
			{ID: "tutB", Version: 1, StepIDs: []string{"b1", "b2"}, PublishedAt: now.AddDate(0, 0, -30)},
			{ID: "tutC", Version: 1, StepIDs: []string{"c1"}, PublishedAt: now.AddDate(0, 0, -30)},
		},
		CompletedTutorials: map[string]bool{},
		CompletedSteps:     map[string]bool{},
	}
}

func contentIDs(items []Item) []string {
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.ContentID
	}
	return out
}

func TestScoreOrdersByLearnerActivity(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	one := activityInput(now)
	one.Events = []Event{{TutorialID: "tutA", StepID: "a1", At: now.Add(-time.Hour)}}
	one.CompletedSteps["a1"] = true

	two := activityInput(now)
	two.Events = []Event{{TutorialID: "tutB", StepID: "b1", At: now.Add(-time.Hour)}}
	two.CompletedSteps["b1"] = true

	got1, got2 := Score(one), Score(two)
	if len(got1) == 0 || len(got2) == 0 {
		t.Fatalf("empty slates: %v %v", contentIDs(got1), contentIDs(got2))
	}
	if got1[0].ContentID != "tutA" || got1[0].ReasonCode != ReasonContinueTutorial {
		t.Errorf("user 1 first item %+v", got1[0])
	}
	if got2[0].ContentID != "tutB" || got2[0].ReasonCode != ReasonContinueTutorial {
		t.Errorf("user 2 first item %+v", got2[0])
	}
	if a, b := contentIDs(got1), contentIDs(got2); len(a) == len(b) && a[0] == b[0] {
		t.Errorf("both users got the same order: %v", a)
	}
}

func TestScoreExcludesCompletedTutorials(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	in := activityInput(now)
	in.Events = []Event{
		{TutorialID: "tutA", StepID: "a1", At: now.Add(-time.Hour)},
		{TutorialID: "tutB", StepID: "b1", At: now.Add(-2 * time.Hour)},
	}
	in.CompletedTutorials["tutA"] = true
	in.CompletedSteps["a1"], in.CompletedSteps["a2"] = true, true
	in.FAQs = []FAQ{{ID: "faqA", Version: 1, TutorialID: "tutA"}}

	for _, it := range Score(in) {
		if it.ContentID == "tutA" || it.ContentID == "faqA" {
			t.Fatalf("completed tutorial surfaced: %+v", it)
		}
	}
}

func TestScoreExcludesCompletedTutorialOnColdStart(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	in := activityInput(now)
	in.CompletedTutorials["tutC"] = true
	got := Score(in)
	if len(got) != 2 {
		t.Fatalf("got %v", contentIDs(got))
	}
	for _, it := range got {
		if it.ContentID == "tutC" {
			t.Fatal("completed tutorial surfaced on cold start")
		}
	}
}

func TestScoreIsDeterministic(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	in := activityInput(now)
	in.Events = []Event{{TutorialID: "tutA", StepID: "a1", At: now.Add(-time.Hour)}}
	first := contentIDs(Score(in))
	for i := 0; i < 20; i++ {
		got := contentIDs(Score(in))
		for j := range first {
			if got[j] != first[j] {
				t.Fatalf("run %d: %v vs %v", i, got, first)
			}
		}
	}
}
