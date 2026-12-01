-- +goose Up
-- Admin user management (BCW-4). Users are never deleted: the new tables
-- reference users(id) without ON DELETE CASCADE, and there is no delete path.

ALTER TABLE users
  ADD COLUMN status        TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'disabled')),
  ADD COLUMN disabled_at   TIMESTAMPTZ,
  ADD COLUMN last_login_at TIMESTAMPTZ;

CREATE INDEX ON users (created_at DESC, id DESC);

-- one row per checklist item a user has completed
CREATE TABLE user_progress (
  user_id      UUID NOT NULL REFERENCES users(id),
  item_key     TEXT NOT NULL,
  completed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, item_key)
);

-- one row per day a user checked in
CREATE TABLE user_checkins (
  user_id      UUID NOT NULL REFERENCES users(id),
  checkin_date DATE NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, checkin_date)
);

CREATE TABLE user_badges (
  user_id    UUID NOT NULL REFERENCES users(id),
  badge_key  TEXT NOT NULL,
  awarded_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, badge_key)
);

-- +goose Down
DROP TABLE user_badges;
DROP TABLE user_checkins;
DROP TABLE user_progress;
DROP INDEX users_created_at_id_idx;
ALTER TABLE users
  DROP COLUMN last_login_at,
  DROP COLUMN disabled_at,
  DROP COLUMN status;
