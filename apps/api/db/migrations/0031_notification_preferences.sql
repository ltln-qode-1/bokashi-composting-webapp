-- +goose Up
-- Learner notification preferences (BCW-173): one settings row per user (master
-- switch, timezone, quiet hours) and one row per category and channel. user_id
-- is the opaque account id text, so there is no foreign key. The master switch
-- cancels pending reminders with the new reason user_opted_out.

CREATE TABLE notification_setting (
  user_id               TEXT        PRIMARY KEY CHECK (char_length(user_id) BETWEEN 1 AND 200),
  notifications_enabled BOOLEAN     NOT NULL DEFAULT true,
  timezone              TEXT        NOT NULL DEFAULT 'UTC' CHECK (char_length(timezone) BETWEEN 1 AND 100),
  quiet_mode            TEXT        NOT NULL DEFAULT 'off' CHECK (quiet_mode IN ('off','custom')),
  quiet_start           TEXT,
  quiet_end             TEXT,
  updated_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT notification_setting_quiet_shape CHECK ((quiet_mode = 'custom') = (quiet_start IS NOT NULL AND quiet_end IS NOT NULL))
);

CREATE TABLE notification_preference (
  user_id    TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  category   TEXT        NOT NULL CHECK (category IN ('incomplete_step','inactivity')),
  channel    TEXT        NOT NULL CHECK (channel IN ('push','email','in_app')),
  enabled    BOOLEAN     NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, category, channel)
);

ALTER TABLE pending_reminder DROP CONSTRAINT pending_reminder_cancel_reason_check;
ALTER TABLE pending_reminder ADD CONSTRAINT pending_reminder_cancel_reason_check
  CHECK (cancel_reason IS NULL OR cancel_reason IN (
    'step_completed','tutorial_completed','category_silenced','no_consent',
    'rule_disabled','rule_superseded','rule_version_superseded',
    'tutorial_unpublished','manual','user_opted_out'));

CREATE INDEX ix_pr_user_open ON pending_reminder (user_id)
  WHERE status IN ('pending','deferred');

-- +goose Down
DROP INDEX ix_pr_user_open;
UPDATE pending_reminder SET status = 'cancelled', cancel_reason = 'manual'
  WHERE cancel_reason = 'user_opted_out';
ALTER TABLE pending_reminder DROP CONSTRAINT pending_reminder_cancel_reason_check;
ALTER TABLE pending_reminder ADD CONSTRAINT pending_reminder_cancel_reason_check
  CHECK (cancel_reason IS NULL OR cancel_reason IN (
    'step_completed','tutorial_completed','category_silenced','no_consent',
    'rule_disabled','rule_superseded','rule_version_superseded',
    'tutorial_unpublished','manual'));
DROP TABLE notification_preference;
DROP TABLE notification_setting;
