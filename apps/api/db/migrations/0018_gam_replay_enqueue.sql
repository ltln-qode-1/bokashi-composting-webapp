-- +goose Up
-- Replay backfill (BCW-213): the enqueue is audited, runs are claimed oldest
-- first, and one (rule version, range) has at most one run so a repeated
-- enqueue returns the existing one.

ALTER TABLE gam_rule_audit DROP CONSTRAINT IF EXISTS gam_rule_audit_action_check;
ALTER TABLE gam_rule_audit ADD CONSTRAINT gam_rule_audit_action_check
  CHECK (action IN ('create','replace_draft','publish','rollback','delete','replay_enqueue'));

ALTER TABLE gam_replay_runs ADD COLUMN created_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE gam_replay_runs ADD CONSTRAINT gam_replay_runs_range CHECK (from_ts < to_ts);
CREATE UNIQUE INDEX gam_replay_runs_dedup ON gam_replay_runs (rule_version_id, from_ts, to_ts);
CREATE INDEX gam_replay_runs_pending ON gam_replay_runs (created_at, id) WHERE status IN ('queued','running');

-- +goose Down
DROP INDEX gam_replay_runs_pending;
DROP INDEX gam_replay_runs_dedup;
ALTER TABLE gam_replay_runs DROP CONSTRAINT gam_replay_runs_range;
ALTER TABLE gam_replay_runs DROP COLUMN created_at;
DELETE FROM gam_rule_audit WHERE action = 'replay_enqueue';
ALTER TABLE gam_rule_audit DROP CONSTRAINT gam_rule_audit_action_check;
ALTER TABLE gam_rule_audit ADD CONSTRAINT gam_rule_audit_action_check
  CHECK (action IN ('create','replace_draft','publish','rollback','delete'));
