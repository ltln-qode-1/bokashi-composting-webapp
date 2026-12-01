-- +goose Up
-- Per-learner gamification totals (BCW-97). The completion projection only
-- creates the zero row; the award writer owns every counter. user_id is the
-- opaque text id from the event envelope, so there is no foreign key.

CREATE TABLE gam_user_totals (
  user_id              TEXT        PRIMARY KEY CHECK (char_length(user_id) BETWEEN 1 AND 200),
  badges_earned        INT         NOT NULL DEFAULT 0,
  challenges_completed INT         NOT NULL DEFAULT 0,
  current_streak_max   INT         NOT NULL DEFAULT 0,
  updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE gam_user_totals;
