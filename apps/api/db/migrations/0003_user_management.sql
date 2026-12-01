-- +goose Up
-- Admin user management (BCW-4). Users are never deleted: the new tables
-- reference users(id) without ON DELETE CASCADE, and there is no delete path.

ALTER TABLE users ADD COLUMN status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')), ADD COLUMN disabled_at TIMESTAMPTZ, ADD COLUMN last_login_at TIMESTAMPTZ;

CREATE INDEX users_created_at_id_idx ON users (created_at DESC, id DESC);

CREATE TABLE user_progress (user_id UUID REFERENCES users(id), item TEXT NOT NULL, substeps_done INT NOT NULL DEFAULT 0, completed_at TIMESTAMPTZ, PRIMARY KEY (user_id, item));

CREATE TABLE user_checkins (user_id UUID REFERENCES users(id), day DATE NOT NULL, PRIMARY KEY (user_id, day));

CREATE TABLE user_badges (user_id UUID REFERENCES users(id), badge TEXT NOT NULL, earned_at TIMESTAMPTZ NOT NULL DEFAULT now(), PRIMARY KEY (user_id, badge));

-- +goose Down
DROP TABLE user_badges;
DROP TABLE user_checkins;
DROP TABLE user_progress;
DROP INDEX users_created_at_id_idx;
ALTER TABLE users
  DROP COLUMN last_login_at,
  DROP COLUMN disabled_at,
  DROP COLUMN status;
