-- +goose Up
-- Tutorials content model (BCW-159). A tutorial is a stable id plus an
-- unbounded, append-only list of versions. Each version carries the editable
-- content: ordered steps (array position is the step order) and tag ids.
-- At most one version per tutorial is published; a scheduled version is
-- promoted once publish_at has passed.

CREATE TABLE tutorials (
  id                   TEXT        PRIMARY KEY CHECK (id ~ '^tut_[a-z0-9_-]{1,64}$'),
  published_version_no INTEGER,
  created_by           TEXT        NOT NULL CHECK (char_length(created_by) BETWEEN 1 AND 200),
  created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE tutorial_versions (
  tutorial_id  TEXT        NOT NULL REFERENCES tutorials (id),
  version_no   INTEGER     NOT NULL CHECK (version_no >= 1),
  status       TEXT        NOT NULL CHECK (status IN ('draft', 'scheduled', 'published', 'archived')),
  title        TEXT        NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
  steps        JSONB       NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(steps) = 'array'),
  tag_ids      TEXT[]      NOT NULL DEFAULT '{}',
  author_id    TEXT        NOT NULL CHECK (char_length(author_id) BETWEEN 1 AND 200),
  publish_at   TIMESTAMPTZ,
  published_at TIMESTAMPTZ,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (tutorial_id, version_no),
  CHECK (status <> 'scheduled' OR publish_at IS NOT NULL)
);

CREATE UNIQUE INDEX tutorial_versions_one_published
  ON tutorial_versions (tutorial_id) WHERE status = 'published';

CREATE INDEX tutorial_versions_due
  ON tutorial_versions (publish_at) WHERE status = 'scheduled';

-- +goose Down
DROP TABLE tutorial_versions;
DROP TABLE tutorials;
