package recommendations

import (
	"context"
	"testing"
	"time"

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

type memSlates struct {
	slate Slate
	ok    bool
	saves int
}

func (m *memSlates) Latest(context.Context, string, time.Time) (Slate, bool, error) {
	return m.slate, m.ok, nil
}

func (m *memSlates) Save(_ context.Context, _ string, s Slate, _ time.Time) error {
	m.saves++
	m.slate, m.ok = s, true
	return nil
}

func TestFallbackComputesAndStoresOnce(t *testing.T) {
	cat := fakeCatalog{{ContentType: "tutorial", ContentID: "t1", ContentVersion: 1}}
	ms := &memSlates{}
	s := &Service{State: &fakeState{}, Catalog: cat, Slates: ms}
	first, err := s.Build(context.Background(), "u1")
	if err != nil || len(first.Items) != 1 || ms.saves != 1 {
		t.Fatalf("first: %+v saves=%d err=%v", first, ms.saves, err)
	}
	second, err := s.Build(context.Background(), "u1")
	if err != nil || len(second.Items) != 1 || ms.saves != 1 {
		t.Fatalf("second: %+v saves=%d err=%v", second, ms.saves, err)
	}
}

func TestStoredSlateOfOtherBranchIsRecomputed(t *testing.T) {
	cat := fakeCatalog{{ContentType: "faq", ContentID: "f1", ContentVersion: 1}}
	ms := &memSlates{ok: true, slate: Slate{Basis: BasisPersonalised, Items: []Item{{ContentID: "x"}}}}
	s := &Service{State: &fakeState{}, Catalog: cat, Slates: ms}
	got, err := s.Build(context.Background(), "u1")
	if err != nil || got.Basis != BasisNonPersonalised || got.Items[0].ContentID != "f1" {
		t.Fatalf("got %+v err=%v", got, err)
	}
}

func TestEmptyCatalogIsNotStored(t *testing.T) {
	ms := &memSlates{}
	s := &Service{State: &fakeState{}, Catalog: fakeCatalog{}, Slates: ms}
	if _, err := s.Build(context.Background(), "u1"); err != nil || ms.saves != 0 {
		t.Fatalf("saves=%d err=%v", ms.saves, err)
	}
}

type holdoutRanker struct{}

func (holdoutRanker) Rank(_ context.Context, _ string, c []Item) ([]Item, string, error) {
	return c, ArmHoldout, nil
}

func TestHoldoutArmReturnsEmptyHoldoutSlate(t *testing.T) {
	cat := fakeCatalog{{ContentType: "faq", ContentID: "f1", ContentVersion: 1}}
	ms := &memSlates{}
	s := &Service{State: &fakeState{decision: "granted"}, Catalog: cat, Personaliser: holdoutRanker{}, Slates: ms}
	got, err := s.Build(context.Background(), "u1")
	if err != nil || got.Basis != BasisHoldout || got.Items == nil || len(got.Items) != 0 || ms.saves != 1 {
		t.Fatalf("got %+v saves=%d err=%v", got, ms.saves, err)
	}
}

type fixedRanker struct {
	items []Item
	arm   string
}

func (f fixedRanker) Rank(context.Context, string, []Item) ([]Item, string, error) {
	return f.items, f.arm, nil
}

func TestPersonalisedPathsReportBasisAndArm(t *testing.T) {
	cat := fakeCatalog{{ContentType: "tutorial", ContentID: "t1", ContentVersion: 1}}
	ranked := []Item{{ContentType: "tutorial", ContentID: "t2", ContentVersion: 1, SlotRank: 1, ReasonCode: ReasonNextInPath}}
	cases := []struct {
		name  string
		state fakeState
		rk    fixedRanker
		basis string
		arm   string
		id    string
	}{
		{"granted treatment", fakeState{decision: "granted"}, fixedRanker{ranked, ArmTreatment}, BasisPersonalised, ArmTreatment, "t2"},
		{"granted holdout", fakeState{decision: "granted"}, fixedRanker{ranked, ArmHoldout}, BasisHoldout, ArmHoldout, ""},
		{"granted unranked", fakeState{decision: "granted"}, fixedRanker{nil, ArmTreatment}, BasisNonPersonalised, ArmTreatment, "t1"},
		{"rejected", fakeState{decision: "rejected"}, fixedRanker{ranked, ArmTreatment}, BasisNonPersonalised, ArmNone, "t1"},
		{"objected", fakeState{decision: "granted", objected: true}, fixedRanker{ranked, ArmTreatment}, BasisNonPersonalised, ArmNone, "t1"},
	}
	for _, c := range cases {
		st := c.state
		s := &Service{State: &st, Catalog: cat, Personaliser: c.rk}
		got, err := s.Build(context.Background(), "u1")
		if err != nil {
			t.Fatal(err)
		}
		if got.Basis != c.basis || got.Arm != c.arm {
			t.Errorf("%s: got basis=%s arm=%s", c.name, got.Basis, got.Arm)
		}
		if c.id == "" && len(got.Items) != 0 || c.id != "" && (len(got.Items) != 1 || got.Items[0].ContentID != c.id) {
			t.Errorf("%s: items %+v", c.name, got.Items)
		}
	}
}
