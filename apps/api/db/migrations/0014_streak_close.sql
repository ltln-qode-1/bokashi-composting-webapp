-- +goose Up
-- Hourly streak-close job and outage-window registration (BCW-222).
-- gam_streak_close is a single-row marker: the last UTC day the job has closed.
-- gam_streak_eval_queue holds one row per (user, day) that needs a streak
-- evaluation; closing a day enqueues only users with events on it.
-- gam_outage_audit is the audit trail of outage-window writes, written in the
-- same transaction as the write.

CREATE TABLE gam_streak_close (
  singleton      BOOLEAN PRIMARY KEY DEFAULT true CHECK (singleton),
  closed_through DATE    NOT NULL
);

CREATE TABLE gam_streak_eval_queue (
  user_id     TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  day         DATE        NOT NULL,
  enqueued_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, day)
);

CREATE TABLE gam_outage_audit (
  audit_id   BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  actor_id   TEXT        NOT NULL CHECK (char_length(actor_id) BETWEEN 1 AND 200),
  action     TEXT        NOT NULL CHECK (action IN ('create')),
  outage_id  UUID        NOT NULL,
  detail     JSONB       NOT NULL DEFAULT '{}'::jsonb,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE gam_outage_audit;
DROP TABLE gam_streak_eval_queue;
DROP TABLE gam_streak_close;
