-- +goose Up
-- Reminder tables (BCW-164): rules and their immutable versions, sequences
-- (one step of a rule's cadence), the pending queue and the per-attempt
-- delivery log. user_id is the opaque text id from the event envelope, so
-- there are no foreign keys to users or event_store. pending_reminder.dedup_key
-- is the unique guard against duplicate sends.

CREATE TABLE reminder_rule (
  rule_id    TEXT        PRIMARY KEY CHECK (char_length(rule_id) BETWEEN 1 AND 100),
  name       TEXT        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 200),
  category   TEXT        NOT NULL CHECK (char_length(category) BETWEEN 1 AND 100),
  enabled    BOOLEAN     NOT NULL DEFAULT true,
  created_by TEXT        NOT NULL CHECK (char_length(created_by) BETWEEN 1 AND 200),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE reminder_rule_version (
  rule_id    TEXT        NOT NULL REFERENCES reminder_rule (rule_id),
  version    INT         NOT NULL CHECK (version >= 1),
  definition JSONB       NOT NULL,
  created_by TEXT        NOT NULL CHECK (char_length(created_by) BETWEEN 1 AND 200),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (rule_id, version)
);

CREATE TABLE reminder_sequence (
  rule_id      TEXT NOT NULL,
  version      INT  NOT NULL,
  seq_no       INT  NOT NULL CHECK (seq_no >= 1),
  delay_seconds INT NOT NULL CHECK (delay_seconds >= 0),
  channel      TEXT NOT NULL CHECK (char_length(channel) BETWEEN 1 AND 50),
  template_key TEXT NOT NULL CHECK (char_length(template_key) BETWEEN 1 AND 200),
  PRIMARY KEY (rule_id, version, seq_no),
  FOREIGN KEY (rule_id, version) REFERENCES reminder_rule_version (rule_id, version)
);

CREATE TABLE pending_reminder (
  reminder_id   UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id       TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  rule_id       TEXT        NOT NULL,
  rule_version  INT         NOT NULL,
  seq_no        INT         NOT NULL CHECK (seq_no >= 1),
  tutorial_id   TEXT        NOT NULL DEFAULT '',
  step_id       TEXT        NOT NULL DEFAULT '',
  category      TEXT        NOT NULL CHECK (char_length(category) BETWEEN 1 AND 100),
  dedup_key     TEXT        NOT NULL CHECK (char_length(dedup_key) BETWEEN 1 AND 400),
  status        TEXT        NOT NULL DEFAULT 'pending',
  cancel_reason TEXT,
  due_at        TIMESTAMPTZ NOT NULL,
  attempts      INT         NOT NULL DEFAULT 0 CHECK (attempts >= 0),
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT pending_reminder_dedup_key UNIQUE (dedup_key),
  CONSTRAINT pending_reminder_status_check CHECK (status IN (
    'pending','deferred','sending','sent','dropped_cap','dropped_quiet',
    'send_failed','cancelled','exhausted')),
  CONSTRAINT pending_reminder_cancel_reason_check CHECK (cancel_reason IS NULL OR cancel_reason IN (
    'step_completed','tutorial_completed','category_silenced','no_consent',
    'rule_disabled','rule_superseded','tutorial_unpublished','manual')),
  CONSTRAINT pending_reminder_cancel_shape CHECK ((status = 'cancelled') = (cancel_reason IS NOT NULL)),
  FOREIGN KEY (rule_id, rule_version, seq_no) REFERENCES reminder_sequence (rule_id, version, seq_no)
);

CREATE TABLE reminder_delivery (
  delivery_id UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  reminder_id UUID        NOT NULL REFERENCES pending_reminder (reminder_id),
  user_id     TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  attempt_no  INT         NOT NULL CHECK (attempt_no >= 1),
  outcome     TEXT        NOT NULL CHECK (outcome IN ('sent','failed')),
  error       TEXT,
  attempted_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT reminder_delivery_attempt UNIQUE (reminder_id, attempt_no)
);

CREATE INDEX ix_pr_due ON pending_reminder (due_at)
  WHERE status IN ('pending','deferred');
CREATE INDEX ix_pr_cancel_step ON pending_reminder (user_id, tutorial_id, step_id)
  WHERE status IN ('pending','deferred');
CREATE INDEX ix_pr_cancel_tutorial ON pending_reminder (user_id, tutorial_id)
  WHERE status IN ('pending','deferred');
CREATE INDEX ix_rd_cap ON reminder_delivery (user_id, attempted_at)
  WHERE outcome = 'sent';

-- +goose Down
DROP TABLE reminder_delivery;
DROP TABLE pending_reminder;
DROP TABLE reminder_sequence;
DROP TABLE reminder_rule_version;
DROP TABLE reminder_rule;
