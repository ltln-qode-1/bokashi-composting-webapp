-- +goose Up
-- Learner completions read model (BCW-80). One row per user and completed item
-- (a tutorial, or one step of a tutorial). Deliberately no foreign keys: the
-- source event lives in a partitioned event_store and rules live elsewhere, so
-- source_event_id is a plain reference and repeat completions are absorbed by
-- the unique key (INSERT ... ON CONFLICT DO NOTHING).

CREATE TABLE learner_completions (
  user_id         TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  kind            TEXT        NOT NULL CHECK (kind IN ('tutorial_completed','step_completed')),
  tutorial_id     TEXT        NOT NULL CHECK (tutorial_id ~ '^tut_[A-Za-z0-9]{8,32}$'),
  step_id         TEXT        NOT NULL DEFAULT '',
  completed_at    TIMESTAMPTZ NOT NULL,
  source_event_id UUID        NOT NULL,
  CONSTRAINT learner_completions_key UNIQUE (user_id, kind, tutorial_id, step_id),
  CONSTRAINT learner_completions_step_shape CHECK (kind = 'step_completed' OR step_id = '')
);

CREATE INDEX learner_completions_user_completed_at_idx ON learner_completions (user_id, completed_at);

-- +goose Down
DROP TABLE learner_completions;
