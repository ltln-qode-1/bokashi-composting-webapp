package contentbundle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
)

const (
	defaultInterval = time.Minute
	defaultBackoff  = 30 * time.Second
	maxBackoff      = 30 * time.Minute
)

// Failure describes a rebuild that ran out of retries.
type Failure struct {
	Locale   string
	Attempts int
	Err      error
}

// Alerter is told when a rebuild fails for good. The default only logs; a
// vendor integration plugs in here, with its URL and key read from the
// environment.
type Alerter interface {
	Alert(ctx context.Context, f Failure) error
}

// LogAlerter logs the failure at error level.
type LogAlerter struct{ Log *slog.Logger }

func (a LogAlerter) Alert(_ context.Context, f Failure) error {
	log := a.Log
	if log == nil {
		log = slog.Default()
	}
	log.Error("content bundle rebuild failed", "locale", f.Locale, "attempts", f.Attempts, "err", f.Err)
	return nil
}

// Worker drains the rebuild queue.
type Worker struct {
	Queue   Queue
	Source  Source
	Store   Store
	Alerter Alerter
	Log     *slog.Logger
	// Locales are enqueued every Interval so a scheduled publish, or a hook
	// that never fired, is still picked up; the checksum gate makes an
	// unchanged rebuild free. Empty means DefaultLocale.
	Locales  []string
	Interval time.Duration
	// Backoff is the first retry delay; it doubles per attempt.
	Backoff time.Duration
	Now     func() time.Time
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Worker) backoff(attempts int) time.Duration {
	d := w.Backoff
	if d <= 0 {
		d = defaultBackoff
	}
	for i := 1; i < attempts && d < maxBackoff; i++ {
		d *= 2
	}
	if d > maxBackoff {
		d = maxBackoff
	}
	return d
}

// Rebuild builds the bundle for locale from the published content and saves
// it when the checksum changed. Nothing is written on any error, so the
// previous row stays the latest bundle.
func (w *Worker) Rebuild(ctx context.Context, locale string) (version int, inserted bool, err error) {
	content, err := w.Source.Published(ctx)
	if err != nil {
		return 0, false, fmt.Errorf("read published content: %w", err)
	}
	built, err := Build(content)
	if err != nil {
		return 0, false, fmt.Errorf("build bundle: %w", err)
	}
	return w.Store.Save(ctx, locale, built)
}

// RunOnce works through every due job. It returns how many it finished.
func (w *Worker) RunOnce(ctx context.Context) (int, error) {
	done := 0
	for {
		job, ok, err := w.Queue.Claim(ctx, w.now())
		if err != nil || !ok {
			return done, err
		}
		if _, _, rerr := w.Rebuild(ctx, job.Locale); rerr != nil {
			if err := w.handleFailure(ctx, job, rerr); err != nil {
				return done, err
			}
			continue
		}
		if err := w.Queue.Complete(ctx, job.ID); err != nil {
			return done, err
		}
		done++
	}
}

func (w *Worker) handleFailure(ctx context.Context, job Job, cause error) error {
	if job.Attempts < job.MaxAttempts {
		return w.Queue.Retry(ctx, job.ID, w.now().Add(w.backoff(job.Attempts)), cause.Error())
	}
	if err := w.Queue.Fail(ctx, job.ID, cause.Error()); err != nil {
		return err
	}
	alerter := w.Alerter
	if alerter == nil {
		alerter = LogAlerter{Log: w.Log}
	}
	if err := alerter.Alert(ctx, Failure{Locale: job.Locale, Attempts: job.Attempts, Err: cause}); err != nil {
		w.logger().Error("content bundle alert", "err", err)
	}
	return nil
}

func (w *Worker) logger() *slog.Logger {
	if w.Log != nil {
		return w.Log
	}
	return slog.Default()
}

// Run enqueues the configured locales and drains the queue every Interval
// until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	every := w.Interval
	if every <= 0 {
		every = defaultInterval
	}
	locales := w.Locales
	if len(locales) == 0 {
		locales = []string{DefaultLocale}
	}
	log := w.logger()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		for _, l := range locales {
			if _, err := w.Queue.Enqueue(ctx, l); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("content bundle enqueue", "locale", l, "err", err)
			}
		}
		n, err := w.RunOnce(ctx)
		switch {
		case errors.Is(err, context.Canceled):
			return
		case err != nil:
			log.Error("content bundle worker", "err", err)
		case n > 0:
			log.Info("content bundle worker", "completed", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
