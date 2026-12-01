-- +goose Up
-- FAQs content model (BCW-162). Same draft, scheduled publish and unbounded
-- append-only version setup as tutorials (0021), but no steps: each version
-- carries a title, an answer body and tag ids. At most one version per FAQ is
-- published; a scheduled version is promoted once publish_at has passed.

CREATE TABLE faqs (
  id                   TEXT        PRIMARY KEY CHECK (id ~ '^faq_[a-z0-9_-]{1,64}$'),
  published_version_no INTEGER,
  created_by           TEXT        NOT NULL CHECK (char_length(created_by) BETWEEN 1 AND 200),
  created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE faq_versions (
  faq_id       TEXT        NOT NULL REFERENCES faqs (id),
  version_no   INTEGER     NOT NULL CHECK (version_no >= 1),
  status       TEXT        NOT NULL CHECK (status IN ('draft', 'scheduled', 'published', 'archived')),
  title        TEXT        NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
  body         TEXT        NOT NULL CHECK (char_length(body) BETWEEN 1 AND 20000),
  tag_ids      TEXT[]      NOT NULL DEFAULT '{}',
  author_id    TEXT        NOT NULL CHECK (char_length(author_id) BETWEEN 1 AND 200),
  publish_at   TIMESTAMPTZ,
  published_at TIMESTAMPTZ,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (faq_id, version_no),
  CHECK (status <> 'scheduled' OR publish_at IS NOT NULL)
);

CREATE UNIQUE INDEX faq_versions_one_published
  ON faq_versions (faq_id) WHERE status = 'published';

CREATE INDEX faq_versions_due
  ON faq_versions (publish_at) WHERE status = 'scheduled';

-- +goose Down
DROP TABLE faq_versions;
DROP TABLE faqs;
