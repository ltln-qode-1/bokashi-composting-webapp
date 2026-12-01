-- +goose Up
-- Scheduled publish and unpublish (BCW-183). One row per request to publish or
-- unpublish a tutorial or FAQ at an absolute UTC time; the in-process runner
-- reads the pending rows. A schedule is cancelled, never deleted, so the audit
-- trail can point at the id of a replaced schedule.

CREATE TABLE content_schedule (
  id           BIGSERIAL   PRIMARY KEY,
  slug         TEXT        NOT NULL CHECK (slug IN ('tutorials', 'faqs')),
  content_id   TEXT        NOT NULL,
  version_no   INTEGER     CHECK (version_no >= 1),
  action       TEXT        NOT NULL CHECK (action IN ('publish', 'unpublish')),
  run_at       TIMESTAMPTZ NOT NULL,
  status       TEXT        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'cancelled', 'done')),
  created_by   TEXT        NOT NULL CHECK (char_length(created_by) BETWEEN 1 AND 200),
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  cancelled_at TIMESTAMPTZ,
  CHECK (action = 'unpublish' OR version_no IS NOT NULL)
);

CREATE UNIQUE INDEX content_schedule_pending_uq
  ON content_schedule (slug, content_id, action) WHERE status = 'pending';
CREATE INDEX content_schedule_due_idx ON content_schedule (run_at) WHERE status = 'pending';

-- +goose Down
DROP TABLE content_schedule;
