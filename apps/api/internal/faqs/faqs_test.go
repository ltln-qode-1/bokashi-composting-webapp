package faqs

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestNormalizeAcceptsContent(t *testing.T) {
	c, err := Normalize(Content{Title: "  Thung co mui? ", Body: " Kiem tra nap. ", TagIDs: []string{"tag_smell", "tag_room-1"}, RelatedTutorialIDs: []string{"tut_bin"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Title != "Thung co mui?" || c.Body != "Kiem tra nap." || len(c.TagIDs) != 2 || len(c.RelatedTutorialIDs) != 1 {
		t.Fatalf("unexpected content: %+v", c)
	}
}

func TestNormalizeEmptyTagsNotNil(t *testing.T) {
	c, err := Normalize(Content{Title: "x", Body: "y"})
	if err != nil || c.TagIDs == nil || c.RelatedTutorialIDs == nil {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestNormalizeRejects(t *testing.T) {
	tests := map[string]Content{
		"empty title":       {Title: " ", Body: "b"},
		"long title":        {Title: strings.Repeat("a", 201), Body: "b"},
		"empty body":        {Title: "t", Body: " "},
		"long body":         {Title: "t", Body: strings.Repeat("a", 20001)},
		"tag no prefix":     {Title: "t", Body: "b", TagIDs: []string{"smell"}},
		"tag uppercase":     {Title: "t", Body: "b", TagIDs: []string{"tag_Smell"}},
		"dup tag":           {Title: "t", Body: "b", TagIDs: []string{"tag_a", "tag_a"}},
		"related no prefix": {Title: "t", Body: "b", RelatedTutorialIDs: []string{"bin"}},
		"related is a tag":  {Title: "t", Body: "b", RelatedTutorialIDs: []string{"tag_a"}},
		"related duplicate": {Title: "t", Body: "b", RelatedTutorialIDs: []string{"tut_a", "tut_a"}},
		"related too many":  {Title: "t", Body: "b", RelatedTutorialIDs: make([]string, 101)},
	}
	for name, c := range tests {
		if _, err := Normalize(c); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
}

func TestVersionHasNoStepsField(t *testing.T) {
	b, err := json.Marshal(Version{Content: Content{Title: "t", Body: "b", TagIDs: []string{}}})
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["steps"]; ok {
		t.Fatal("faq version must not carry steps")
	}
	if _, ok := m["tagIds"]; !ok {
		t.Fatal("faq version must carry tagIds")
	}
	if _, ok := m["relatedTutorialIds"]; !ok {
		t.Fatal("faq version must carry relatedTutorialIds")
	}
}
