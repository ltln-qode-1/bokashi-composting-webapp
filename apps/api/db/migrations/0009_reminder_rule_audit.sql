-- +goose Up
-- Admin reminder-rule API (BCW-167): one audit row per write, written in the
-- same transaction as the write itself (outcome success) or on a refused
-- non-admin attempt (outcome denied). actor_id is the opaque account id.
-- Publishing a new rule version cancels the older version's pending rows with
-- the new cancel reason rule_version_superseded.

CREATE TABLE reminder_rule_audit (
  audit_id   BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  actor_id   TEXT        NOT NULL CHECK (char_length(actor_id) BETWEEN 1 AND 200),
  action     TEXT        NOT NULL CHECK (action IN ('create','publish','disable')),
  rule_id    TEXT        NOT NULL CHECK (char_length(rule_id) <= 100),
  outcome    TEXT        NOT NULL CHECK (outcome IN ('success','denied')),
  detail     JSONB       NOT NULL DEFAULT '{}'::jsonb,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX ix_rra_rule ON reminder_rule_audit (rule_id, created_at);

ALTER TABLE pending_reminder DROP CONSTRAINT pending_reminder_cancel_reason_check;
ALTER TABLE pending_reminder ADD CONSTRAINT pending_reminder_cancel_reason_check
  CHECK (cancel_reason IS NULL OR cancel_reason IN (
    'step_completed','tutorial_completed','category_silenced','no_consent',
    'rule_disabled','rule_superseded','rule_version_superseded',
    'tutorial_unpublished','manual'));

-- +goose Down
UPDATE pending_reminder SET cancel_reason = 'rule_superseded'
  WHERE cancel_reason = 'rule_version_superseded';
ALTER TABLE pending_reminder DROP CONSTRAINT pending_reminder_cancel_reason_check;
ALTER TABLE pending_reminder ADD CONSTRAINT pending_reminder_cancel_reason_check
  CHECK (cancel_reason IS NULL OR cancel_reason IN (
    'step_completed','tutorial_completed','category_silenced','no_consent',
    'rule_disabled','rule_superseded','tutorial_unpublished','manual'));
DROP TABLE reminder_rule_audit;
