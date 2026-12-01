package contentjobs

import (
	"context"

	"github.com/ltln/bokashi-composting-webapp/apps/api/internal/contentbundle"
)

// BundleRebuild adapts the content bundle worker to Bundler: it enqueues a
// rebuild for each locale and drains the queue. The checksum gate in the
// worker makes an unchanged rebuild free.
type BundleRebuild struct {
	Worker  *contentbundle.Worker
	Locales []string
}

func (b BundleRebuild) RebuildOnce(ctx context.Context) error {
	locales := b.Locales
	if len(locales) == 0 {
		locales = []string{contentbundle.DefaultLocale}
	}
	for _, l := range locales {
		if _, err := b.Worker.Queue.Enqueue(ctx, l); err != nil {
			return err
		}
	}
	_, err := b.Worker.RunOnce(ctx)
	return err
}
