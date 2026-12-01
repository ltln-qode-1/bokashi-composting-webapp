package tutorials

import (
	"errors"
	"strings"
	"testing"
)

func TestNormalizeAcceptsOrderedSteps(t *testing.T) {
	c, err := Normalize(Content{
		Title:  "  Dung thung Bokashi ",
		Steps:  []Step{{StepID: "s1", Body: "Khoan lo"}, {StepID: "s2", Body: "Xep lop", Retired: true}},
		TagIDs: []string{"tag_bokashi", "tag_room-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "Dung thung Bokashi" || c.Steps[0].StepID != "s1" || c.Steps[1].StepID != "s2" {
		t.Fatalf("unexpected content: %+v", c)
	}
}

func TestNormalizeEmptyListsAreNotNil(t *testing.T) {
	c, err := Normalize(Content{Title: "x"})
	if err != nil || c.Steps == nil || c.TagIDs == nil {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestNormalizeRejects(t *testing.T) {
	ok := Step{StepID: "s1", Body: "b"}
	tests := map[string]Content{
		"empty title":    {Title: " "},
		"long title":     {Title: strings.Repeat("a", 201)},
		"bad step id":    {Title: "t", Steps: []Step{{StepID: "a b", Body: "b"}}},
		"dup step id":    {Title: "t", Steps: []Step{ok, ok}},
		"empty body":     {Title: "t", Steps: []Step{{StepID: "s1", Body: " "}}},
		"tag no prefix":  {Title: "t", TagIDs: []string{"bokashi"}},
		"tag uppercase":  {Title: "t", TagIDs: []string{"tag_Bokashi"}},
		"dup tag":        {Title: "t", TagIDs: []string{"tag_a", "tag_a"}},
		"prereq no prefix": {Title: "t", PrerequisiteTutorialIDs: []string{"tag_a"}},
		"prereq bad slug":  {Title: "t", PrerequisiteTutorialIDs: []string{"tut_A"}},
		"dup prereq":       {Title: "t", PrerequisiteTutorialIDs: []string{"tut_a", "tut_a"}},
		"too many steps": {Title: "t", Steps: make([]Step, 201)},
	}
	for name, c := range tests {
		if _, err := Normalize(c); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
}

func TestNextVersionNoNeverReuses(t *testing.T) {
	if got := NextVersionNo(nil); got != 1 {
		t.Errorf("empty: %d", got)
	}
	if got := NextVersionNo([]int{1, 5, 3}); got != 6 {
		t.Errorf("gap: %d", got)
	}
}

func TestNormalizeForPrerequisites(t *testing.T) {
	c, err := NormalizeFor("tut_a", Content{Title: "t", PrerequisiteTutorialIDs: []string{"tut_b"}})
	if err != nil || len(c.PrerequisiteTutorialIDs) != 1 {
		t.Fatalf("got %+v, %v", c, err)
	}
	if c, _ := Normalize(Content{Title: "t"}); c.PrerequisiteTutorialIDs == nil {
		t.Error("prerequisiteTutorialIds should default to []")
	}
	_, err = NormalizeFor("tut_a", Content{Title: "t", PrerequisiteTutorialIDs: []string{"tut_b", "tut_a"}})
	if !errors.Is(err, ErrInvalid) {
		t.Errorf("self prerequisite: got %v, want ErrInvalid", err)
	}
}

func TestValidateIDList(t *testing.T) {
	if err := ValidateIDList("relatedTutorialIds", "tut", []string{"tut_a", "tut_b"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateIDList("relatedTutorialIds", "tut", []string{"tag_a"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("got %v", err)
	}
}

func TestPrerequisiteCycle(t *testing.T) {
	live := map[string][]string{"tut_b": {"tut_c"}, "tut_c": {"tut_a"}, "tut_d": {"tut_b"}}
	if got := PrerequisiteCycle("tut_a", []string{"tut_b"}, live); len(got) != 4 || got[0] != "tut_a" || got[3] != "tut_a" {
		t.Errorf("cycle = %v", got)
	}
	if got := PrerequisiteCycle("tut_a", []string{"tut_d"}, live); got == nil {
		t.Error("indirect cycle through tut_d missed")
	}
	if got := PrerequisiteCycle("tut_a", []string{"tut_z"}, live); got != nil {
		t.Errorf("no cycle expected, got %v", got)
	}
	if got := PrerequisiteCycle("tut_a", nil, live); got != nil {
		t.Errorf("no prerequisites, got %v", got)
	}
	diamond := map[string][]string{"tut_b": {"tut_d"}, "tut_c": {"tut_d"}}
	if got := PrerequisiteCycle("tut_a", []string{"tut_b", "tut_c"}, diamond); got != nil {
		t.Errorf("diamond is not a cycle, got %v", got)
	}
}
