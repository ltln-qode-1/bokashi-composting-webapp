package tutorials

import (
	"errors"
	"testing"
)

func TestPrepareStepsAssignsOnce(t *testing.T) {
	first, err := PrepareSteps(nil, []Step{{Body: "a"}, {Body: "b"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range first {
		if !IsGeneratedStepID(s.StepID) {
			t.Fatalf("bad id %q", s.StepID)
		}
	}
	if first[0].StepID == first[1].StepID {
		t.Fatal("ids not unique")
	}
	again, err := PrepareSteps(first, first)
	if err != nil || again[0].StepID != first[0].StepID || again[1].StepID != first[1].StepID {
		t.Fatalf("ids changed: %+v %v", again, err)
	}
}

func TestPrepareStepsReorderKeepsIds(t *testing.T) {
	prev := []Step{{StepID: "stp_aaaaaaaa", Body: "a"}, {StepID: "stp_bbbbbbbb", Body: "b"}}
	got, err := PrepareSteps(prev, []Step{prev[1], prev[0]})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].StepID != "stp_bbbbbbbb" || got[1].StepID != "stp_aaaaaaaa" {
		t.Fatalf("got %+v", got)
	}
}

func TestPrepareStepsRejectsDuplicate(t *testing.T) {
	s := Step{StepID: "stp_aaaaaaaa", Body: "a"}
	if _, err := PrepareSteps(nil, []Step{s, s}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("got %v", err)
	}
}

func TestPrepareStepsKeepsRetired(t *testing.T) {
	prev := []Step{{StepID: "stp_aaaaaaaa", Body: "a"}, {StepID: "stp_bbbbbbbb", Body: "b"}}
	got, err := PrepareSteps(prev, []Step{prev[0]})
	if err != nil || len(got) != 2 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if got[1].StepID != "stp_bbbbbbbb" || !got[1].Retired || got[0].Retired {
		t.Fatalf("got %+v", got)
	}
}

func TestPrepareStepsRegeneratesOnCollision(t *testing.T) {
	prev := []Step{{StepID: "stp_taken0000", Body: "a"}}
	ids := []string{"stp_taken0000", "stp_fresh0000"}
	n := 0
	gen := func() (string, error) { n++; return ids[n-1], nil }
	got, err := prepareSteps(prev, []Step{prev[0], {Body: "b"}}, gen)
	if err != nil || got[1].StepID != "stp_fresh0000" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestNewStepIDShape(t *testing.T) {
	for i := 0; i < 50; i++ {
		id, err := newStepID()
		if err != nil || !IsGeneratedStepID(id) {
			t.Fatalf("bad id %q %v", id, err)
		}
	}
}
