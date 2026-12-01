-- +goose Up
-- Consent tables (BCW-227). consent_event is an append-only ledger; consent_current
-- is the latest decision per user and purpose; marketing_objection records a
-- standing objection to marketing. user_id is the opaque text id (1..200 chars),
-- never a uuid column and never an email: no PII beyond that key. There are no
-- foreign keys, matching learner_completions.

CREATE TABLE consent_event (
  consent_event_id UUID        PRIMARY KEY,
  user_id          TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  purpose          TEXT        NOT NULL CHECK (purpose IN ('analytics','personalization','marketing_email','marketing_push')),
  decision         TEXT        NOT NULL CHECK (decision IN ('granted','rejected','withdrawn')),
  source           TEXT        NOT NULL CHECK (source IN ('onboarding','settings','banner','api')),
  policy_version   TEXT        NOT NULL CHECK (char_length(policy_version) BETWEEN 1 AND 40),
  occurred_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX consent_event_user_occurred_at_idx ON consent_event (user_id, occurred_at);

CREATE TABLE consent_current (
  user_id          TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  purpose          TEXT        NOT NULL CHECK (purpose IN ('analytics','personalization','marketing_email','marketing_push')),
  decision         TEXT        NOT NULL CHECK (decision IN ('granted','rejected','withdrawn')),
  consent_event_id UUID        NOT NULL,
  policy_version   TEXT        NOT NULL CHECK (char_length(policy_version) BETWEEN 1 AND 40),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, purpose)
);

CREATE TABLE marketing_objection (
  user_id     TEXT        PRIMARY KEY CHECK (char_length(user_id) BETWEEN 1 AND 200),
  objected_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  source      TEXT        NOT NULL CHECK (source IN ('onboarding','settings','banner','api'))
);

-- Append-only: no UPDATE, DELETE or TRUNCATE for the application role. The
-- revoke covers every role that is not the owner; the trigger covers the owner
-- too, so a migration-role connection cannot rewrite history by accident.
REVOKE UPDATE, DELETE, TRUNCATE ON consent_event FROM PUBLIC;

-- +goose StatementBegin
CREATE FUNCTION consent_event_append_only() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'consent_event is append-only';
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER consent_event_no_update_delete
  BEFORE UPDATE OR DELETE ON consent_event
  FOR EACH ROW EXECUTE FUNCTION consent_event_append_only();

-- +goose Down
DROP TABLE marketing_objection;
DROP TABLE consent_current;
DROP TABLE consent_event;
DROP FUNCTION consent_event_append_only();
