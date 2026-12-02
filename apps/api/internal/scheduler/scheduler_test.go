package scheduler_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/scheduler"
)

type memLocker struct {
	mu   sync.Mutex
	held map[string]bool
}

func (l *memLocker) TryLock(_ context.Context, name string) (func(), bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == nil {
		l.held = map[string]bool{}
	}
	if l.held[name] {
		return nil, false, nil
	}
	l.held[name] = true
	return func() { l.mu.Lock(); delete(l.held, name); l.mu.Unlock() }, true, nil
}

func noop(context.Context, time.Time) error { return nil }

func TestFirstRunAtExpectedUTCMinute(t *testing.T) {
	s := &scheduler.Scheduler{Locker: &memLocker{}}
	if err := s.Register("daily-rollup", "30 2 * * *", "UTC", noop); err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 2, 2, 30, 0, 0, time.UTC)
	got, ok := s.NextRun("daily-rollup", from)
	want := time.Date(2026, 12, 3, 2, 30, 0, 0, time.UTC)
	if !ok || !got.Equal(want) {
		t.Fatalf("next run = %v (%v), want %v", got, ok, want)
	}
	got, _ = s.NextRun("daily-rollup", from.Add(-time.Minute))
	if !got.Equal(from) {
		t.Fatalf("next run = %v, want %v", got, from)
	}
}

func TestRegisterRejectsBadInput(t *testing.T) {
	s := &scheduler.Scheduler{}
	for _, c := range []struct{ pattern, tz string }{{"* * * *", "UTC"}, {"61 * * * *", "UTC"}, {"* * * * *", "Nowhere/Zone"}} {
		if err := s.Register("j", c.pattern, c.tz, noop); err == nil {
			t.Errorf("Register(%q, %q) succeeded", c.pattern, c.tz)
		}
	}
}

func TestRegisterIsIdempotent(t *testing.T) {
	s := &scheduler.Scheduler{Locker: &memLocker{}}
	runs := 0
	for i := 0; i < 3; i++ {
		if err := s.Register("j", "*/5 * * * *", "UTC", func(context.Context, time.Time) error { runs++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if n := s.Names(); len(n) != 1 {
		t.Fatalf("names = %v, want one", n)
	}
	if err := s.Tick(context.Background(), time.Date(2026, 12, 2, 10, 5, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	if runs != 1 {
		t.Fatalf("runs = %d, want 1", runs)
	}
}

func TestOnlyOneInstanceRunsAJob(t *testing.T) {
	locker := &memLocker{}
	started, finish := make(chan struct{}), make(chan struct{})
	a := &scheduler.Scheduler{Locker: locker}
	b := &scheduler.Scheduler{Locker: locker}
	ran := 0
	_ = a.Register("j", "* * * * *", "UTC", func(context.Context, time.Time) error {
		close(started)
		<-finish
		return nil
	})
	_ = b.Register("j", "* * * * *", "UTC", func(context.Context, time.Time) error { ran++; return nil })

	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	done := make(chan error)
	go func() { done <- a.Tick(context.Background(), at) }()
	<-started
	if err := b.Tick(context.Background(), at); err != nil {
		t.Fatal(err)
	}
	if ran != 0 {
		t.Fatal("second instance ran the job while the first held the lock")
	}
	close(finish)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
