-- +goose Up
-- Rule-evaluation job table (BCW-210). One row per (user, event) to evaluate,
-- consumed by the in-process rule worker (internal/ruleworker), one consumer
-- per shard. dedup_key is eval:<user_id>:<event_id>; a continuation job that
-- carries the rules left over when a job hit its time budget appends
-- :cont:<first remaining rule id>. event_ts is the envelope field event_ts
-- (the rule docs call it occurred_at). No foreign key to event_store: it is
-- partitioned.

CREATE TABLE gam_eval_jobs (
  id              BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  dedup_key       TEXT        NOT NULL UNIQUE,
  user_id         TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  event_id        UUID        NOT NULL,
  event_ts        TIMESTAMPTZ NOT NULL,
  shard           SMALLINT    NOT NULL CHECK (shard BETWEEN 0 AND 7),
  rule_ids        UUID[],
  status          TEXT        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','done','failed')),
  attempts        INTEGER     NOT NULL DEFAULT 0,
  next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_error      TEXT,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX gam_eval_jobs_pending_idx ON gam_eval_jobs (shard, event_ts, event_id) WHERE status = 'pending';

-- +goose Down
DROP TABLE gam_eval_jobs;
