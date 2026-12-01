package completions

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

type fakeStore struct {
	rows   map[[4]string]store.InsertLearnerCompletionParams
	totals map[string]bool
}

func newFake() *fakeStore {
	return &fakeStore{rows: map[[4]string]store.InsertLearnerCompletionParams{}, totals: map[string]bool{}}
}

func (f *fakeStore) Apply(_ context.Context, p store.InsertLearnerCompletionParams) (bool, error) {
	k := [4]string{p.UserID, p.Kind, p.TutorialID, p.StepID}
	_, dup := f.rows[k]
	if !dup {
		f.rows[k] = p
	}
	f.totals[p.UserID] = true
	return !dup, nil
}

func TestHandleMapsAndIsIdempotent(t *testing.T) {
	f := newFake()
	c := &Consumer{Store: f}
	ctx := context.Background()
	step := Event{EventID: uuid.New(), Type: StepCompleted, UserID: "u-1", TutorialID: "tut_abcd1234", StepID: "stp_abcd1234", OccurredAt: time.Now()}
	tut := Event{EventID: uuid.New(), Type: TutorialCompleted, UserID: "u-1", TutorialID: "tut_abcd1234", StepID: "ignored", OccurredAt: time.Now()}

	for i := 0; i < 3; i++ {
		for _, e := range []Event{step, tut} {
			if _, err := c.Handle(ctx, e); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(f.rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(f.rows))
	}
	if r := f.rows[[4]string{"u-1", TutorialCompleted, "tut_abcd1234", ""}]; r.StepID != "" {
		t.Fatalf("tutorial row step_id = %q", r.StepID)
	}
	if !f.totals["u-1"] {
		t.Fatal("no totals row for new user")
	}
}

func TestReplayMatchesLive(t *testing.T) {
	events := []Event{
		{EventID: uuid.New(), Type: StepCompleted, UserID: "u-2", TutorialID: "tut_abcd1234", StepID: "stp_1"},
		{EventID: uuid.New(), Type: StepCompleted, UserID: "u-2", TutorialID: "tut_abcd1234", StepID: "stp_2"},
		{EventID: uuid.New(), Type: TutorialCompleted, UserID: "u-2", TutorialID: "tut_abcd1234"},
	}
	live, replay := newFake(), newFake()
	for _, e := range events {
		_, _ = (&Consumer{Store: live}).Handle(context.Background(), e)
	}
	for i := 0; i < 2; i++ {
		for _, e := range events {
			_, _ = (&Consumer{Store: replay}).Handle(context.Background(), e)
		}
	}
	if len(live.rows) != len(replay.rows) {
		t.Fatalf("live %d rows, replay %d", len(live.rows), len(replay.rows))
	}
	for k := range live.rows {
		if _, ok := replay.rows[k]; !ok {
			t.Fatalf("replay missing %v", k)
		}
	}
}

func TestHandleRejects(t *testing.T) {
	c := &Consumer{Store: newFake()}
	ctx := context.Background()
	if _, err := c.Handle(ctx, Event{Type: "page_view", UserID: "u"}); !errors.Is(err, ErrIgnored) {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.Handle(ctx, Event{Type: StepCompleted, UserID: "u", TutorialID: "tut_abcd1234"}); err == nil {
		t.Fatal("step without step_id accepted")
	}
	if _, err := c.Handle(ctx, Event{Type: StepCompleted, TutorialID: "tut_abcd1234", StepID: "s"}); err == nil {
		t.Fatal("missing user accepted")
	}
}
