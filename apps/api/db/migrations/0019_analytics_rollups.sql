-- +goose Up
-- Analytics rollup tables (BCW-143). All of them are derived from event_store
-- (0006_event_store.sql) and can be rebuilt from it. user_id is the opaque text
-- id (1..200 chars) used by event_store and the gam_* tables, so there is no
-- foreign key to users. Every rollup key makes re-running a day an idempotent
-- upsert (INSERT ... ON CONFLICT (pk) DO UPDATE). No personal data is stored
-- beyond the opaque user_id in user_engagement_segment.

CREATE TABLE funnel_step_daily (
  tutorial_id        TEXT        NOT NULL,
  definition_version INTEGER     NOT NULL CHECK (definition_version >= 1),
  step_index         INTEGER     NOT NULL CHECK (step_index >= 0),
  step_version       INTEGER     NOT NULL CHECK (step_version >= 1),
  cohort_day         DATE        NOT NULL,
  entered_users      INTEGER     NOT NULL DEFAULT 0 CHECK (entered_users >= 0),
  completed_users    INTEGER     NOT NULL DEFAULT 0 CHECK (completed_users >= 0),
  computed_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tutorial_id, definition_version, step_index, step_version, cohort_day),
  CHECK (completed_users <= entered_users)
);

CREATE INDEX funnel_step_daily_cohort_day_idx ON funnel_step_daily (cohort_day);

CREATE TABLE funnel_dropoff (
  tutorial_id        TEXT        NOT NULL,
  definition_version INTEGER     NOT NULL CHECK (definition_version >= 1),
  cohort_day         DATE        NOT NULL,
  from_step_index    INTEGER     NOT NULL CHECK (from_step_index >= 0),
  to_step_index      INTEGER     CHECK (to_step_index IS NULL OR to_step_index > from_step_index),
  drop_off_users     INTEGER     NOT NULL CHECK (drop_off_users >= 0),
  computed_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tutorial_id, definition_version, cohort_day, from_step_index)
);

CREATE INDEX funnel_dropoff_cohort_day_idx ON funnel_dropoff (cohort_day);

CREATE TABLE user_engagement_segment (
  user_id              TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  segment_rule_version INTEGER     NOT NULL CHECK (segment_rule_version >= 1),
  segment              TEXT        NOT NULL CHECK (segment IN (
    'new','activated','engaged','power','at_risk','dormant','churned'
  )),
  day_basis            TEXT        NOT NULL CHECK (day_basis IN ('account_tz','utc_fallback')),
  computed_day         DATE        NOT NULL,
  computed_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, segment_rule_version)
);

CREATE INDEX user_engagement_segment_segment_idx
  ON user_engagement_segment (segment_rule_version, segment);

CREATE TABLE rollup_run (
  job_name     TEXT        NOT NULL,
  run_day_utc  DATE        NOT NULL,
  status       TEXT        NOT NULL CHECK (status IN ('running','succeeded','failed','skipped_locked')),
  started_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  finished_at  TIMESTAMPTZ,
  rows_written INTEGER     CHECK (rows_written IS NULL OR rows_written >= 0),
  error        TEXT,
  PRIMARY KEY (job_name, run_day_utc)
);

-- +goose Down
DROP TABLE rollup_run;
DROP TABLE user_engagement_segment;
DROP TABLE funnel_dropoff;
DROP TABLE funnel_step_daily;
