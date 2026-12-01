package configver

import (
	"errors"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func TestCanTransitionTable(t *testing.T) {
	tests := []struct {
		from, to State
		role     Role
		err      error
	}{
		{Draft, Review, Editor, nil},
		{Draft, Review, System, ErrRoleNotAllowed},
		{Draft, Archived, Editor, nil},
		{Draft, Live, System, ErrTransitionNotAllowed},
		{Review, Draft, Editor, nil},
		{Review, Scheduled, Approver, nil},
		{Review, Scheduled, Editor, ErrRoleNotAllowed},
		{Review, Live, Approver, ErrTransitionNotAllowed},
		{Scheduled, Live, System, nil},
		{Scheduled, Live, Approver, ErrRoleNotAllowed},
		{Scheduled, Draft, Approver, nil},
		{Live, Archived, System, nil},
		{Live, Archived, Editor, ErrRoleNotAllowed},
		{Live, Draft, System, ErrTransitionNotAllowed},
		{Archived, Live, System, ErrTransitionNotAllowed},
		{Archived, Draft, Approver, ErrTransitionNotAllowed},
	}
	for _, tc := range tests {
		err := CanTransition(tc.from, tc.to, tc.role)
		if !errors.Is(err, tc.err) {
			t.Errorf("%s->%s as %s: got %v, want %v", tc.from, tc.to, tc.role, err, tc.err)
		}
	}
}

func approvedScheduled(t *testing.T, v Version, at time.Time) Version {
	t.Helper()
	v, err := Submit(v, Editor)
	if err != nil {
		t.Fatal(err)
	}
	if v, err = Approve(v, "boss", v.BodyHash, t0); err != nil {
		t.Fatal(err)
	}
	if v, err = Schedule(v, at, Approver); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestEditInReviewClearsApproval(t *testing.T) {
	v := NewDraft(nil, []byte(`{"a":1}`), "ann")
	v, _ = Submit(v, Editor)
	v, _ = Approve(v, "boss", v.BodyHash, t0)
	if v.Approval == nil {
		t.Fatal("approval not recorded")
	}
	same, _ := Edit(v, []byte(`{"a":1}`))
	if same.Approval == nil {
		t.Error("identical body must keep approval")
	}
	edited, err := Edit(v, []byte(`{"a":2}`))
	if err != nil || edited.State != Review || edited.Approval != nil {
		t.Fatalf("edit in review: %+v %v", edited, err)
	}
	if _, err := Schedule(edited, t0, Approver); !errors.Is(err, ErrNoApproval) {
		t.Errorf("schedule after edit: %v", err)
	}
}

func TestApproveGuards(t *testing.T) {
	v, _ := Submit(NewDraft(nil, []byte("x"), "ann"), Editor)
	if _, err := Approve(v, "ann", v.BodyHash, t0); !errors.Is(err, ErrSelfApproval) {
		t.Errorf("self approval: %v", err)
	}
	if _, err := Approve(v, "boss", HashBody([]byte("old")), t0); !errors.Is(err, ErrNoApproval) {
		t.Errorf("stale hash: %v", err)
	}
	d := NewDraft(nil, []byte("x"), "ann")
	if _, err := Approve(d, "boss", d.BodyHash, t0); !errors.Is(err, ErrTransitionNotAllowed) {
		t.Errorf("approve draft: %v", err)
	}
}

func TestEditNotEditable(t *testing.T) {
	v := approvedScheduled(t, NewDraft(nil, []byte("x"), "ann"), t0)
	if _, err := Edit(v, []byte("y")); !errors.Is(err, ErrNotEditable) {
		t.Errorf("edit scheduled: %v", err)
	}
}

func TestGoLiveArchivesPrevious(t *testing.T) {
	v1 := NewDraft(nil, []byte("one"), "ann")
	v1 = approvedScheduled(t, v1, t0)
	vs, err := GoLive([]Version{v1}, 1, t0)
	if err != nil || vs[0].State != Live || vs[0].LiveFrom == nil {
		t.Fatalf("v1 live: %+v %v", vs, err)
	}
	v2 := approvedScheduled(t, NewDraft(vs, []byte("two"), "ann"), t0.Add(time.Hour))
	vs = append(vs, v2)
	if _, err := GoLive(vs, 2, t0); !errors.Is(err, ErrNotDue) {
		t.Errorf("early go-live: %v", err)
	}
	at := t0.Add(time.Hour)
	out, err := GoLive(vs, 2, at)
	if err != nil {
		t.Fatal(err)
	}
	live := 0
	for _, v := range out {
		if v.State == Live {
			live++
		}
	}
	if live != 1 || out[0].State != Archived || out[0].LiveUntil == nil || !out[0].LiveUntil.Equal(at) {
		t.Errorf("after go-live: %+v", out)
	}
	if vs[0].State != Live {
		t.Error("input slice was mutated")
	}
}

func TestGoLiveRequiresBoundApproval(t *testing.T) {
	v := approvedScheduled(t, NewDraft(nil, []byte("one"), "ann"), t0)
	v.Body, v.BodyHash = []byte("tampered"), HashBody([]byte("tampered"))
	if _, err := GoLive([]Version{v}, 1, t0); !errors.Is(err, ErrNoApproval) {
		t.Errorf("tampered body: %v", err)
	}
	if _, err := GoLive(nil, 9, t0); !errors.Is(err, ErrVersionNotFound) {
		t.Errorf("missing: %v", err)
	}
}

func TestDue(t *testing.T) {
	a := Version{Number: 1, State: Scheduled, PublishAt: ptr(t0.Add(-time.Minute))}
	b := Version{Number: 2, State: Scheduled, PublishAt: ptr(t0.Add(-time.Hour))}
	c := Version{Number: 3, State: Scheduled, PublishAt: ptr(t0.Add(time.Hour))}
	d := Version{Number: 4, State: Live}
	got := Due([]Version{a, b, c, d}, t0)
	if len(got) != 2 || got[0] != 2 || got[1] != 1 {
		t.Errorf("due = %v", got)
	}
}

func TestRollbackCreatesNextVersion(t *testing.T) {
	versions := []Version{
		{Number: 1, State: Archived, Body: []byte("v1")},
		{Number: 2, State: Archived, Body: []byte("v2")},
		{Number: 3, State: Archived, Body: []byte("v3-body")},
		{Number: 4, State: Live, Body: []byte("v4")},
	}
	before := append([]Version(nil), versions...)
	rb, err := Rollback(versions, 3, "ann")
	if err != nil {
		t.Fatal(err)
	}
	if rb.Number != 5 || string(rb.Body) != "v3-body" || rb.BodyHash != HashBody([]byte("v3-body")) {
		t.Errorf("rollback = %+v", rb)
	}
	if rb.State != Review || rb.Approval != nil || rb.RolledBackFrom == nil || *rb.RolledBackFrom != 3 {
		t.Errorf("rollback state = %+v", rb)
	}
	rb.Body[0] = 'X'
	if string(versions[2].Body) != "v3-body" {
		t.Error("rollback aliased the source body")
	}
	for i := range before {
		if versions[i].State != before[i].State {
			t.Error("history mutated")
		}
	}
	if _, err := Rollback(append(versions, Version{Number: 5, State: Draft}), 5, "ann"); !errors.Is(err, ErrBadRollbackSource) {
		t.Errorf("draft source: %v", err)
	}
	if _, err := Rollback(versions, 99, "ann"); !errors.Is(err, ErrVersionNotFound) {
		t.Errorf("missing source: %v", err)
	}
}

func TestRejectAndUnschedule(t *testing.T) {
	v, _ := Submit(NewDraft(nil, []byte("x"), "ann"), Editor)
	v, _ = Approve(v, "boss", v.BodyHash, t0)
	r, err := Reject(v, Approver)
	if err != nil || r.State != Draft || r.Approval != nil {
		t.Errorf("reject: %+v %v", r, err)
	}
	s, _ := Schedule(v, t0, Approver)
	u, err := Unschedule(s, Approver)
	if err != nil || u.State != Draft || u.PublishAt != nil || u.Approval != nil {
		t.Errorf("unschedule: %+v %v", u, err)
	}
	if _, err := Unschedule(s, Editor); !errors.Is(err, ErrRoleNotAllowed) {
		t.Errorf("unschedule as editor: %v", err)
	}
	if _, err := Schedule(v, time.Time{}, Approver); !errors.Is(err, ErrPublishAtRequired) {
		t.Errorf("zero publishAt: %v", err)
	}
}

func ptr(t time.Time) *time.Time { return &t }
