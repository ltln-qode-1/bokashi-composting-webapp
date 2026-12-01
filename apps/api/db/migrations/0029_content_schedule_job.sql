-- +goose Up
-- publishContent job state (BCW-186). The in-process runner stores the
-- idempotency key on the schedule row when it first picks the job up, counts
-- attempts (one run and two retries), and ends a job as done or failed. A
-- failed job is not retried; its reason is in audit_log.

ALTER TABLE content_schedule
  ADD COLUMN idempotency_key TEXT,
  ADD COLUMN attempts        INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  ADD COLUMN last_error      TEXT,
  ADD COLUMN finished_at     TIMESTAMPTZ;

ALTER TABLE content_schedule DROP CONSTRAINT content_schedule_status_check;
ALTER TABLE content_schedule
  ADD CONSTRAINT content_schedule_status_check
  CHECK (status IN ('pending', 'cancelled', 'done', 'failed'));

CREATE UNIQUE INDEX content_schedule_key_uq ON content_schedule (idempotency_key) WHERE idempotency_key IS NOT NULL;

-- +goose Down
DROP INDEX content_schedule_key_uq;
UPDATE content_schedule SET status = 'cancelled' WHERE status = 'failed';
ALTER TABLE content_schedule DROP CONSTRAINT content_schedule_status_check;
ALTER TABLE content_schedule
  ADD CONSTRAINT content_schedule_status_check CHECK (status IN ('pending', 'cancelled', 'done'));
ALTER TABLE content_schedule
  DROP COLUMN finished_at,
  DROP COLUMN last_error,
  DROP COLUMN attempts,
  DROP COLUMN idempotency_key;
