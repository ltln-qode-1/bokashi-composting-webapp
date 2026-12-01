-- +goose Up
-- Gamification rule engine tables and the account timezone history (BCW-194).
-- Columns, CHECKs, keys and indexes follow the schema artifacts
-- schema/gamification.md and schema/gamification-rule-state.md.
-- gam_user_totals already exists (0005_gam_user_totals.sql) and is not
-- recreated. user_id is the opaque text id from the event envelope, so there
-- is no foreign key to users. Rules are soft-deleted via deleted_at, so every
-- rule reference uses ON DELETE NO ACTION.

CREATE TABLE gam_rules (
  id                 UUID        PRIMARY KEY,
  kind               TEXT        NOT NULL CHECK (kind IN ('badge','challenge','streak')),
  key                TEXT        NOT NULL UNIQUE,
  current_version_id UUID,
  created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  deleted_at         TIMESTAMPTZ
);

CREATE TABLE gam_rule_versions (
  id             UUID        PRIMARY KEY,
  rule_id        UUID        NOT NULL REFERENCES gam_rules (id) ON DELETE NO ACTION,
  version        INTEGER     NOT NULL,
  status         TEXT        NOT NULL CHECK (status IN ('draft','published','retired')),
  body           JSONB       NOT NULL,
  schema_version TEXT        NOT NULL,
  published_at   TIMESTAMPTZ,
  published_by   UUID,
  UNIQUE (rule_id, version)
);

ALTER TABLE gam_rules
  ADD CONSTRAINT gam_rules_current_version_id_fkey
  FOREIGN KEY (current_version_id) REFERENCES gam_rule_versions (id) ON DELETE NO ACTION;

-- Published bodies are immutable (V7): an UPDATE of body on a published row
-- is rejected.
-- +goose StatementBegin
CREATE FUNCTION gam_rule_versions_body_immutable() RETURNS trigger AS $$
BEGIN
  IF OLD.status = 'published' AND NEW.body IS DISTINCT FROM OLD.body THEN
    RAISE EXCEPTION 'body of a published gam_rule_versions row is immutable';
  END IF;
  RETURN NEW;
END
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER gam_rule_versions_body_immutable
  BEFORE UPDATE ON gam_rule_versions
  FOR EACH ROW EXECUTE FUNCTION gam_rule_versions_body_immutable();

CREATE TABLE gam_replay_runs (
  id              UUID        PRIMARY KEY,
  rule_version_id UUID        NOT NULL REFERENCES gam_rule_versions (id) ON DELETE NO ACTION,
  from_ts         TIMESTAMPTZ NOT NULL,
  to_ts           TIMESTAMPTZ NOT NULL,
  status          TEXT        NOT NULL CHECK (status IN ('queued','running','done','failed')),
  stats           JSONB,
  started_at      TIMESTAMPTZ,
  finished_at     TIMESTAMPTZ
);

-- award_key is once | window:<UTC> | streak:<YYYY-MM-DD>:<days> | event:<event_id>.
-- source_event_id has no FK: the event store is partitioned.
CREATE TABLE gam_awards (
  id              UUID        PRIMARY KEY,
  user_id         TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  rule_id         UUID        NOT NULL REFERENCES gam_rules (id) ON DELETE NO ACTION,
  rule_version_id UUID        NOT NULL REFERENCES gam_rule_versions (id) ON DELETE NO ACTION,
  award_key       TEXT        NOT NULL,
  source_event_id UUID,
  reward_snapshot JSONB       NOT NULL,
  awarded_at      TIMESTAMPTZ NOT NULL,
  replay_run_id   UUID,
  UNIQUE (user_id, rule_id, award_key)
);

CREATE INDEX gam_awards_user_idx ON gam_awards (user_id, awarded_at);

CREATE TABLE gam_rule_state (
  user_id           TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  rule_id           UUID        NOT NULL REFERENCES gam_rules (id) ON DELETE NO ACTION,
  rule_version_id   UUID        NOT NULL REFERENCES gam_rule_versions (id) ON DELETE NO ACTION,
  state             JSONB       NOT NULL DEFAULT '{}',
  evaluated_through TIMESTAMPTZ NOT NULL,
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, rule_id)
);

CREATE INDEX gam_rule_state_rule_idx ON gam_rule_state (rule_id, evaluated_through);

-- Replay-scoped state (REQ-13): never read by live evaluation.
CREATE TABLE gam_replay_state (
  replay_run_id      UUID        NOT NULL REFERENCES gam_replay_runs (id) ON DELETE NO ACTION,
  user_id            TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  rule_id            UUID        NOT NULL REFERENCES gam_rules (id) ON DELETE NO ACTION,
  state              JSONB       NOT NULL DEFAULT '{}',
  cursor_occurred_at TIMESTAMPTZ,
  cursor_event_id    UUID,
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (replay_run_id, user_id, rule_id)
);

CREATE TABLE gam_challenge_progress (
  user_id      TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  rule_id      UUID        NOT NULL REFERENCES gam_rules (id) ON DELETE NO ACTION,
  window_start TIMESTAMPTZ NOT NULL,
  window_end   TIMESTAMPTZ NOT NULL,
  progress     NUMERIC     NOT NULL DEFAULT 0,
  target       NUMERIC     NOT NULL,
  completed_at TIMESTAMPTZ,
  PRIMARY KEY (user_id, rule_id, window_start)
);

CREATE TABLE gam_streak_state (
  user_id           TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  rule_id           UUID        NOT NULL REFERENCES gam_rules (id) ON DELETE NO ACTION,
  current_streak    INTEGER     NOT NULL DEFAULT 0,
  longest_streak    INTEGER     NOT NULL DEFAULT 0,
  last_day          DATE,
  account_tz        TEXT        NOT NULL,
  day_basis         TEXT        NOT NULL CHECK (day_basis IN ('account_tz','utc_fallback')),
  grace_until       TIMESTAMPTZ,
  evaluated_through TIMESTAMPTZ NOT NULL,
  PRIMARY KEY (user_id, rule_id)
);

CREATE TABLE gam_platform_outages (
  id        UUID        PRIMARY KEY,
  starts_at TIMESTAMPTZ NOT NULL,
  ends_at   TIMESTAMPTZ NOT NULL,
  source    TEXT        NOT NULL,
  CHECK (ends_at > starts_at)
);

CREATE INDEX gam_outages_window_idx ON gam_platform_outages (starts_at, ends_at);

-- Append-only history of an account's timezone. A change adds a row effective
-- from a date; rows are never updated or deleted, so past days keep the zone
-- that applied then.
CREATE TABLE account_timezone_change (
  change_id      UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  account_id     TEXT        NOT NULL CHECK (char_length(account_id) BETWEEN 1 AND 200),
  timezone       TEXT        NOT NULL CHECK (char_length(timezone) BETWEEN 1 AND 64),
  effective_from DATE        NOT NULL,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (account_id, effective_from)
);

-- +goose StatementBegin
CREATE FUNCTION account_timezone_change_append_only() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'account_timezone_change is append-only';
END
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER account_timezone_change_no_mutation
  BEFORE UPDATE OR DELETE ON account_timezone_change
  FOR EACH ROW EXECUTE FUNCTION account_timezone_change_append_only();

-- +goose Down
DROP TABLE account_timezone_change;
DROP FUNCTION account_timezone_change_append_only();
DROP TABLE gam_platform_outages;
DROP TABLE gam_streak_state;
DROP TABLE gam_challenge_progress;
DROP TABLE gam_replay_state;
DROP TABLE gam_rule_state;
DROP TABLE gam_awards;
DROP TABLE gam_replay_runs;
ALTER TABLE gam_rules DROP CONSTRAINT gam_rules_current_version_id_fkey;
DROP TABLE gam_rule_versions;
DROP FUNCTION gam_rule_versions_body_immutable();
DROP TABLE gam_rules;
