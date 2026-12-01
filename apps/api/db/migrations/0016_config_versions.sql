-- +goose Up
-- Config version history (BCW-245). One row per (config_key, version_no);
-- history is append-only apart from state moves. A partial unique index
-- guarantees at most one live version per key. Approvals are bound to the
-- sha256 of the body they reviewed.

CREATE TABLE config_versions (
  config_key       TEXT        NOT NULL CHECK (char_length(config_key) BETWEEN 1 AND 200),
  version_no       INTEGER     NOT NULL CHECK (version_no >= 1),
  state            TEXT        NOT NULL CHECK (state IN ('draft', 'review', 'scheduled', 'live', 'archived')),
  body             JSONB       NOT NULL,
  body_hash        TEXT        NOT NULL CHECK (char_length(body_hash) = 64),
  author_id        TEXT        NOT NULL CHECK (char_length(author_id) BETWEEN 1 AND 200),
  approver_id      TEXT        CHECK (approver_id IS NULL OR char_length(approver_id) BETWEEN 1 AND 200),
  approved_hash    TEXT        CHECK (approved_hash IS NULL OR char_length(approved_hash) = 64),
  approved_at      TIMESTAMPTZ,
  publish_at       TIMESTAMPTZ,
  live_from        TIMESTAMPTZ,
  live_until       TIMESTAMPTZ,
  rolled_back_from INTEGER,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (config_key, version_no),
  CHECK (state <> 'scheduled' OR publish_at IS NOT NULL),
  CHECK (state NOT IN ('scheduled', 'live') OR approved_hash = body_hash)
);

CREATE UNIQUE INDEX config_versions_one_live
  ON config_versions (config_key) WHERE state = 'live';

CREATE INDEX config_versions_due
  ON config_versions (publish_at) WHERE state = 'scheduled';

-- +goose Down
DROP TABLE config_versions;
