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
