-- +goose Up
-- Objection suppression and the consent side-effects job queue (BCW-233).
-- suppressed_from is the instant marketing stops for the user; it is written
-- in the same statement, so the same transaction, as the objection row.
-- consent_side_effect_job replaces the research's queue: a Postgres table whose
-- dedup_key makes enqueueing idempotent. A job carries no consent payload; the
-- worker reads the current state when it runs.

ALTER TABLE marketing_objection ADD COLUMN suppressed_from TIMESTAMPTZ;
UPDATE marketing_objection SET suppressed_from = objected_at;
ALTER TABLE marketing_objection ALTER COLUMN suppressed_from SET NOT NULL;
ALTER TABLE marketing_objection ALTER COLUMN suppressed_from SET DEFAULT now();

CREATE TABLE consent_side_effect_job (
  dedup_key    TEXT        PRIMARY KEY CHECK (char_length(dedup_key) BETWEEN 1 AND 400),
  user_id      TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  status       TEXT        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','done')),
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  processed_at TIMESTAMPTZ
);

CREATE INDEX consent_side_effect_job_pending_idx ON consent_side_effect_job (created_at)
  WHERE status = 'pending';

-- +goose Down
DROP TABLE consent_side_effect_job;
ALTER TABLE marketing_objection DROP COLUMN suppressed_from;
