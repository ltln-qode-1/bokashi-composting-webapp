package contentjobs

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/audit"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentguard"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentpublish"
)

const userID = "6f9619ff-8b86-d011-b42d-00c04fc964ff"

type fakeStore struct {
	jobs     []Job
	live     int
	pending  bool
	status   string
	entry    audit.Entry
	key      string
	retried  bool
	finished bool
}

func (f *fakeStore) Due(context.Context, time.Time) ([]Job, error) { return f.jobs, nil }
func (f *fakeStore) Begin(_ context.Context, _ Job, key string) (bool, error) {
	f.key = key
	return f.pending, nil
}
func (f *fakeStore) Published(context.Context, string, string) (int, error) { return f.live, nil }
func (f *fakeStore) Finish(_ context.Context, _ Job, status, _ string, e audit.Entry) error {
	f.finished, f.status, f.entry = true, status, e
	return nil
}
func (f *fakeStore) Retry(context.Context, Job, string) error { f.retried = true; return nil }

type fakeRoles struct {
	role contentguard.Role
	ok   bool
}

func (f fakeRoles) Role(context.Context, string) (contentguard.Role, bool, error) {
	return f.role, f.ok, nil
}

type fakeService struct {
	err   error
	calls int
	actor string
}

func (f *fakeService) Publish(_ context.Context, _, _ string, _ int, actor string) (contentpublish.Result, error) {
	f.calls++
	f.actor = actor
	return contentpublish.Result{}, f.err
}

func (f *fakeService) Unpublish(_ context.Context, _, _, actor string) (contentpublish.Result, error) {
	f.calls++
	f.actor = actor
	return contentpublish.Result{}, f.err
}

func (f *fakeService) Approve(context.Context, string, string, int, string, string) (contentpublish.Result, error) {
	return contentpublish.Result{}, nil
}

func job(by string, attempts int) Job {
	return Job{ID: 1, Slug: "tutorials", ContentID: "tut_1", VersionNo: 2, Action: "publish",
		RunAt: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), CreatedBy: by, Attempts: attempts}
}

func run(st *fakeStore, roles fakeRoles, svc *fakeService) error {
	p := &PublishContent{Jobs: st, Roles: roles, Service: svc}
	_, err := p.RunDue(context.Background(), time.Now())
	return err
}

func TestKey(t *testing.T) {
	if got, want := job(userID, 0).Key(), "content:tut_1:v2:publish:2026-12-01T08:00:00Z"; got != want {
		t.Fatalf("key %q want %q", got, want)
	}
}

func TestMissingIdentityIsDeniedNotThrown(t *testing.T) {
	for _, by := range []string{"not-a-uuid", userID} {
		st := &fakeStore{jobs: []Job{job(by, 0)}, pending: true}
		svc := &fakeService{}
		if err := run(st, fakeRoles{ok: false}, svc); err != nil {
			t.Fatal(err)
		}
		if st.entry.Outcome != audit.OutcomeDenied || st.entry.Reason != ReasonIdentityMissing || st.entry.ActorID != "" || svc.calls != 0 {
			t.Fatalf("by %q: entry %+v calls %d", by, st.entry, svc.calls)
		}
	}
}

func TestLostRoleIsDeniedAndNotPublished(t *testing.T) {
	st := &fakeStore{jobs: []Job{job(userID, 0)}, pending: true}
	svc := &fakeService{}
	if err := run(st, fakeRoles{role: contentguard.RoleEditor, ok: true}, svc); err != nil {
		t.Fatal(err)
	}
	if st.entry.Outcome != audit.OutcomeDenied || st.entry.Reason != audit.ReasonForbiddenRole || st.entry.ActorID != userID || svc.calls != 0 || st.status != statusFailed {
		t.Fatalf("entry %+v calls %d status %s", st.entry, svc.calls, st.status)
	}
}

func TestSuccessRunsAsSchedulingUserAndAuditsKey(t *testing.T) {
	st := &fakeStore{jobs: []Job{job(userID, 0)}, pending: true}
	svc := &fakeService{}
	if err := run(st, fakeRoles{role: contentguard.RolePublisher, ok: true}, svc); err != nil {
		t.Fatal(err)
	}
	if svc.calls != 1 || svc.actor != userID || st.status != statusDone || st.entry.Outcome != audit.OutcomeSuccess {
		t.Fatalf("calls %d actor %s status %s entry %+v", svc.calls, svc.actor, st.status, st.entry)
	}
	if st.entry.Detail["idempotencyKey"] != st.key || st.key == "" {
		t.Fatalf("key not in audit: %v vs %q", st.entry.Detail, st.key)
	}
}

func TestSupersededAndNoop(t *testing.T) {
	for live, reason := range map[int]string{3: ReasonSuperseded, 2: ReasonNoop} {
		st := &fakeStore{jobs: []Job{job(userID, 0)}, pending: true, live: live}
		svc := &fakeService{}
		if err := run(st, fakeRoles{role: contentguard.RoleSuperAdmin, ok: true}, svc); err != nil {
			t.Fatal(err)
		}
		if st.entry.Outcome != audit.OutcomeSuccess || st.entry.Reason != reason || svc.calls != 0 {
			t.Fatalf("live %d: entry %+v calls %d", live, st.entry, svc.calls)
		}
	}
}

func TestRetriesThenFails(t *testing.T) {
	boom := errors.New("db down")
	roles := fakeRoles{role: contentguard.RolePublisher, ok: true}
	st := &fakeStore{jobs: []Job{job(userID, 0)}, pending: true}
	if err := run(st, roles, &fakeService{err: boom}); err == nil || !st.retried || st.finished {
		t.Fatalf("first attempt: err %v retried %v finished %v", err, st.retried, st.finished)
	}
	st = &fakeStore{jobs: []Job{job(userID, MaxRetries)}, pending: true}
	_ = run(st, roles, &fakeService{err: boom})
	if st.status != statusFailed || st.entry.Outcome != audit.OutcomeError {
		t.Fatalf("last attempt: status %s entry %+v", st.status, st.entry)
	}
}

func TestApprovalRequiredIsTerminal(t *testing.T) {
	st := &fakeStore{jobs: []Job{job(userID, 0)}, pending: true}
	if err := run(st, fakeRoles{role: contentguard.RolePublisher, ok: true}, &fakeService{err: contentpublish.ErrApprovalRequired}); err != nil {
		t.Fatal(err)
	}
	if st.status != statusFailed || st.retried {
		t.Fatalf("status %s retried %v", st.status, st.retried)
	}
}
