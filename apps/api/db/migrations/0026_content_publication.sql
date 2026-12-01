-- +goose Up
-- Publish and unpublish (BCW-177). content_approval records who approved
-- which exact version of a tutorial or FAQ; a publish needs one. content_publication
-- is the append-only ledger of every publish and unpublish. Neither table
-- touches the version rows themselves, so history is never lost.

CREATE TABLE content_approval (
  id          BIGSERIAL   PRIMARY KEY,
  slug        TEXT        NOT NULL CHECK (slug IN ('tutorials', 'faqs')),
  content_id  TEXT        NOT NULL,
  version_no  INTEGER     NOT NULL CHECK (version_no >= 1),
  approver_id TEXT        NOT NULL CHECK (char_length(approver_id) BETWEEN 1 AND 200),
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (slug, content_id, version_no, approver_id)
);

CREATE TABLE content_publication (
  id          BIGSERIAL   PRIMARY KEY,
  slug        TEXT        NOT NULL CHECK (slug IN ('tutorials', 'faqs')),
  content_id  TEXT        NOT NULL,
  version_no  INTEGER     NOT NULL CHECK (version_no >= 1),
  action      TEXT        NOT NULL CHECK (action IN ('publish', 'unpublish')),
  actor_id    TEXT        NOT NULL CHECK (char_length(actor_id) BETWEEN 1 AND 200),
  approval_id BIGINT      REFERENCES content_approval (id),
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX content_publication_content_idx ON content_publication (slug, content_id, created_at);

-- +goose Down
DROP TABLE content_publication;
DROP TABLE content_approval;
