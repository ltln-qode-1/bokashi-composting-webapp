package contentbundle

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/faqs"
	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/tutorials"
)

func tv(id string, no int, st tutorials.Status, title string) tutorials.Version {
	return tutorials.Version{TutorialID: id, VersionNo: no, Status: st, Content: tutorials.Content{Title: title}}
}

func fv(id string, no int, st faqs.Status, title string) faqs.Version {
	return faqs.Version{FAQID: id, VersionNo: no, Status: st, Content: faqs.Content{Title: title, Body: "b"}}
}

func TestBuildChecksumAndETag(t *testing.T) {
	a := FromVersions([]tutorials.Version{tv("tut_b", 1, tutorials.Published, "B"), tv("tut_a", 2, tutorials.Published, "A")},
		[]faqs.Version{fv("faq_2", 1, faqs.Published, "Q2"), fv("faq_1", 1, faqs.Published, "Q1")})
	b := FromVersions([]tutorials.Version{tv("tut_a", 2, tutorials.Published, "A"), tv("tut_b", 1, tutorials.Published, "B")},
		[]faqs.Version{fv("faq_1", 1, faqs.Published, "Q1"), fv("faq_2", 1, faqs.Published, "Q2")})
	ba, err := Build(a)
	if err != nil {
		t.Fatal(err)
	}
	bb, _ := Build(b)
	if ba.Checksum != bb.Checksum {
		t.Fatalf("order changed the checksum: %s vs %s", ba.Checksum, bb.Checksum)
	}
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(ba.Checksum) {
		t.Fatalf("checksum is not sha256 hex: %s", ba.Checksum)
	}
	if ba.ETag() != `"`+ba.Checksum+`"` {
		t.Fatalf("etag = %s", ba.ETag())
	}
}

func TestFromVersionsPublishedOnly(t *testing.T) {
	c := FromVersions(
		[]tutorials.Version{tv("tut_a", 1, tutorials.Draft, "Dt"), tv("tut_b", 1, tutorials.Scheduled, "St"),
			tv("tut_c", 1, tutorials.Archived, "Xt"), tv("tut_d", 1, tutorials.Published, "Pt")},
		[]faqs.Version{fv("faq_1", 1, faqs.Draft, "Df"), fv("faq_2", 1, faqs.Published, "Pf")})
	built, _ := Build(c)
	body := string(built.Body)
	if len(c.Tutorials) != 1 || len(c.FAQs) != 1 {
		t.Fatalf("want one tutorial and one faq, got %d and %d", len(c.Tutorials), len(c.FAQs))
	}
	for _, leaked := range []string{"Dt", "St", "Xt", "Df"} {
		if strings.Contains(body, `"`+leaked+`"`) {
			t.Fatalf("%s leaked into the bundle: %s", leaked, body)
		}
	}
}

type fakeSource struct {
	c   Content
	err error
}

func (f *fakeSource) Published(context.Context) (Content, error) { return f.c, f.err }

type fakeStore struct{ rows []Built }

func (s *fakeStore) Save(_ context.Context, _ string, b Built) (int, bool, error) {
	if n := len(s.rows); n > 0 && s.rows[n-1].Checksum == b.Checksum {
		return n, false, nil
	}
	s.rows = append(s.rows, b)
	return len(s.rows), true, nil
}

type fakeQueue struct {
	pending bool
	job     Job
	state   string
	retryAt time.Time
}

func (q *fakeQueue) Enqueue(context.Context, string) (bool, error) {
	if q.pending {
		return false, nil
	}
	q.pending = true
	return true, nil
}

func (q *fakeQueue) Claim(_ context.Context, now time.Time) (Job, bool, error) {
	if !q.pending || now.Before(q.retryAt) {
		return Job{}, false, nil
	}
	q.pending = false
	q.job.ID, q.job.Locale, q.job.MaxAttempts = 1, "vi", 3
	q.job.Attempts++
	return q.job, true, nil
}

func (q *fakeQueue) Complete(context.Context, int64) error { q.state = "done"; return nil }

func (q *fakeQueue) Retry(_ context.Context, _ int64, at time.Time, _ string) error {
	q.pending, q.retryAt, q.state = true, at, "pending"
	return nil
}

func (q *fakeQueue) Fail(context.Context, int64, string) error { q.state = "failed"; return nil }

type fakeAlerter struct{ got []Failure }

func (a *fakeAlerter) Alert(_ context.Context, f Failure) error { a.got = append(a.got, f); return nil }

func newWorker(src *fakeSource) (*Worker, *fakeQueue, *fakeStore, *fakeAlerter, *time.Time) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	q, s, a := &fakeQueue{}, &fakeStore{}, &fakeAlerter{}
	w := &Worker{Queue: q, Source: src, Store: s, Alerter: a, Now: func() time.Time { return now }}
	return w, q, s, a, &now
}

func TestHookAndExplicitEnqueueWriteOneVersion(t *testing.T) {
	src := &fakeSource{c: FromVersions([]tutorials.Version{tv("tut_a", 1, tutorials.Published, "A")}, nil)}
	w, q, s, _, _ := newWorker(src)
	ctx := context.Background()
	first, _ := q.Enqueue(ctx, "vi")
	second, _ := q.Enqueue(ctx, "vi")
	if !first || second {
		t.Fatalf("enqueue dedup: first=%v second=%v", first, second)
	}
	if _, err := w.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(s.rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(s.rows))
	}
}

func TestUnchangedChecksumInsertsNothing(t *testing.T) {
	src := &fakeSource{c: FromVersions([]tutorials.Version{tv("tut_a", 1, tutorials.Published, "A")}, nil)}
	w, _, s, _, _ := newWorker(src)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, inserted, err := w.Rebuild(ctx, "vi"); err != nil || (i > 0 && inserted) {
			t.Fatalf("rebuild %d: inserted=%v err=%v", i, inserted, err)
		}
	}
	src.c = FromVersions([]tutorials.Version{tv("tut_a", 2, tutorials.Published, "A2")}, nil)
	if _, inserted, _ := w.Rebuild(ctx, "vi"); !inserted || len(s.rows) != 2 {
		t.Fatalf("changed content should add version 2, rows=%d", len(s.rows))
	}
}

func TestFailedRebuildKeepsPreviousAndAlertsOnFinalFailure(t *testing.T) {
	src := &fakeSource{c: FromVersions([]tutorials.Version{tv("tut_a", 1, tutorials.Published, "A")}, nil)}
	w, q, s, a, now := newWorker(src)
	ctx := context.Background()
	if _, _, err := w.Rebuild(ctx, "vi"); err != nil {
		t.Fatal(err)
	}
	prev := s.rows[0]
	src.err = errors.New("db down")
	_, _ = q.Enqueue(ctx, "vi")
	for attempt := 1; attempt <= 3; attempt++ {
		if _, err := w.RunOnce(ctx); err != nil {
			t.Fatal(err)
		}
		if attempt < 3 {
			if q.state != "pending" || len(a.got) != 0 {
				t.Fatalf("attempt %d: state=%s alerts=%d", attempt, q.state, len(a.got))
			}
			*now = q.retryAt
		}
	}
	if q.state != "failed" || len(a.got) != 1 || a.got[0].Attempts != 3 {
		t.Fatalf("state=%s alerts=%+v", q.state, a.got)
	}
	if len(s.rows) != 1 || s.rows[0].Checksum != prev.Checksum {
		t.Fatal("failed rebuild changed the latest row")
	}
}
