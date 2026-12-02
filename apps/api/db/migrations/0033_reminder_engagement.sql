-- +goose Up
-- Reminder engagement marker (BCW-184). The send worker stops after 3 unanswered
-- reminders: a send counts as unanswered while it is newer than the user's last
-- engagement. Engagement resets the counter without cancelling pending rows.
-- user_id is the opaque account id text, so there is no foreign key.

CREATE TABLE reminder_engagement (
  user_id         TEXT        PRIMARY KEY CHECK (char_length(user_id) BETWEEN 1 AND 200),
  last_engaged_at TIMESTAMPTZ NOT NULL
);

-- +goose Down
DROP TABLE reminder_engagement;
