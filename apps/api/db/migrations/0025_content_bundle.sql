-- +goose Up
-- Content bundle (BCW-192). content_bundle holds one immutable row per
-- (locale, bundle_version): the canonical JSON of every published tutorial and
-- FAQ, with its sha256 checksum. content_bundle_job is the Postgres-backed
-- rebuild queue: at most one pending job per locale, so a publish hook and an
-- explicit enqueue that both fire collapse into one rebuild.

CREATE TABLE content_bundle (
  locale         TEXT        NOT NULL CHECK (locale ~ '^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$'),
  bundle_version INTEGER     NOT NULL CHECK (bundle_version >= 1),
  checksum       TEXT        NOT NULL CHECK (checksum ~ '^[0-9a-f]{64}$'),
  body           JSONB       NOT NULL,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (locale, bundle_version)
);

CREATE TABLE content_bundle_job (
  id           BIGSERIAL   PRIMARY KEY,
  locale       TEXT        NOT NULL CHECK (locale ~ '^[a-z]{2,3}(-[A-Za-z0-9]{2,8})*$'),
  status       TEXT        NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'done', 'failed')),
  attempts     INTEGER     NOT NULL DEFAULT 0,
  max_attempts INTEGER     NOT NULL DEFAULT 5 CHECK (max_attempts >= 1),
  run_after    TIMESTAMPTZ NOT NULL DEFAULT now(),
  locked_at    TIMESTAMPTZ,
  last_error   TEXT,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX content_bundle_job_one_pending
  ON content_bundle_job (locale) WHERE status = 'pending';

CREATE INDEX content_bundle_job_due
  ON content_bundle_job (run_after) WHERE status IN ('pending', 'running');

-- +goose Down
DROP TABLE content_bundle_job;
DROP TABLE content_bundle;
