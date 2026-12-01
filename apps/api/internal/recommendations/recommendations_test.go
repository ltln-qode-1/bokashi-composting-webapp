package recommendations

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/store"
)

type fakeState struct {
	decision string
	objected bool
	reads    int
}

func (f *fakeState) GetConsentCurrentDecision(context.Context, store.GetConsentCurrentDecisionParams) (string, error) {
	f.reads++
	if f.decision == "" {
		return "", pgx.ErrNoRows
	}
	return f.decision, nil
}

func (f *fakeState) GetMarketingObjection(context.Context, string) (store.GetMarketingObjectionRow, error) {
	if f.objected {
		return store.GetMarketingObjectionRow{}, nil
	}
	return store.GetMarketingObjectionRow{}, pgx.ErrNoRows
}

type fakeCatalog []Item

func (c fakeCatalog) Candidates(context.Context) ([]Item, error) { return c, nil }

func TestBuildBranches(t *testing.T) {
	cat := fakeCatalog{{ContentType: "tutorial", ContentID: "t1", ContentVersion: 1}}
	cases := []struct {
		name    string
		state   fakeState
		basis   string
		consent bool
	}{
		{"no record", fakeState{}, BasisNonPersonalised, false},
		{"withdrawn", fakeState{decision: "withdrawn"}, BasisNonPersonalised, false},
		{"rejected", fakeState{decision: "rejected"}, BasisNonPersonalised, false},
		{"granted without ranker", fakeState{decision: "granted"}, BasisNonPersonalised, true},
		{"granted with objection", fakeState{decision: "granted", objected: true}, BasisNonPersonalised, false},
	}
	for _, c := range cases {
		st := c.state
		s := &Service{State: &st, Catalog: cat}
		got, err := s.Build(context.Background(), "u1")
		if err != nil {
			t.Fatal(err)
		}
		if got.Basis != c.basis || got.Consent.Personalisation != c.consent || got.Arm != ArmNone || got.ReasonCode != ReasonNonPersonalised {
			t.Errorf("%s: got %+v", c.name, got)
		}
		if len(got.Items) != 1 || got.Items[0].SlotRank != 1 || got.Items[0].ReasonCode != ReasonNonPersonalised {
			t.Errorf("%s: items %+v", c.name, got.Items)
		}
	}
}

type countingRanker struct{ calls int }

func (r *countingRanker) Rank(_ context.Context, _ string, c []Item) ([]Item, string, error) {
	r.calls++
	return c, "treatment", nil
}

func TestRankerOnlyOnPersonalisedBranch(t *testing.T) {
	cat := fakeCatalog{{ContentType: "faq", ContentID: "f1", ContentVersion: 1}}
	for _, st := range []fakeState{{decision: "withdrawn"}, {decision: "granted", objected: true}, {}} {
		st := st
		rk := &countingRanker{}
		s := &Service{State: &st, Catalog: cat, Personaliser: rk}
		if _, err := s.Build(context.Background(), "u1"); err != nil {
			t.Fatal(err)
		}
		if rk.calls != 0 {
			t.Errorf("ranker read activity for %+v", st)
		}
	}
	rk := &countingRanker{}
	s := &Service{State: &fakeState{decision: "granted"}, Catalog: cat, Personaliser: rk}
	got, _ := s.Build(context.Background(), "u1")
	if got.Basis != BasisPersonalised || !got.Consent.Personalisation || rk.calls != 1 {
		t.Errorf("granted: %+v calls=%d", got, rk.calls)
	}
}
