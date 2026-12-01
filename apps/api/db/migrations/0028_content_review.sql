-- +goose Up
-- Review workflow (BCW-175). A version can be submitted for review (in_review),
-- and an approval is bound to the sha256 hash of the content it was given for.
-- Editing the content changes the hash, so cleared_at marks every approval
-- that no longer applies; the row is kept for the audit trail.

ALTER TABLE tutorial_versions DROP CONSTRAINT tutorial_versions_status_check;
ALTER TABLE tutorial_versions ADD CONSTRAINT tutorial_versions_status_check
  CHECK (status IN ('draft', 'in_review', 'scheduled', 'published', 'archived'));
ALTER TABLE tutorial_versions ADD COLUMN content_hash TEXT;
ALTER TABLE tutorial_versions ADD COLUMN submitted_by TEXT;

ALTER TABLE faq_versions DROP CONSTRAINT faq_versions_status_check;
ALTER TABLE faq_versions ADD CONSTRAINT faq_versions_status_check
  CHECK (status IN ('draft', 'in_review', 'scheduled', 'published', 'archived'));
ALTER TABLE faq_versions ADD COLUMN content_hash TEXT;
ALTER TABLE faq_versions ADD COLUMN submitted_by TEXT;

ALTER TABLE content_approval ADD COLUMN content_hash TEXT;
ALTER TABLE content_approval ADD COLUMN cleared_at TIMESTAMPTZ;
ALTER TABLE content_approval DROP CONSTRAINT content_approval_slug_content_id_version_no_approver_id_key;
ALTER TABLE content_approval ADD CONSTRAINT content_approval_hash_key
  UNIQUE (slug, content_id, version_no, approver_id, content_hash);

CREATE INDEX content_approval_open_idx ON content_approval (slug, content_id, version_no) WHERE cleared_at IS NULL;

-- +goose Down
DROP INDEX content_approval_open_idx;
ALTER TABLE content_approval DROP CONSTRAINT content_approval_hash_key;
DELETE FROM content_approval a USING content_approval b
  WHERE a.slug = b.slug AND a.content_id = b.content_id AND a.version_no = b.version_no
    AND a.approver_id = b.approver_id AND a.id < b.id;
ALTER TABLE content_approval ADD CONSTRAINT content_approval_slug_content_id_version_no_approver_id_key
  UNIQUE (slug, content_id, version_no, approver_id);
ALTER TABLE content_approval DROP COLUMN cleared_at;
ALTER TABLE content_approval DROP COLUMN content_hash;

UPDATE faq_versions SET status = 'draft' WHERE status = 'in_review';
ALTER TABLE faq_versions DROP COLUMN submitted_by;
ALTER TABLE faq_versions DROP COLUMN content_hash;
ALTER TABLE faq_versions DROP CONSTRAINT faq_versions_status_check;
ALTER TABLE faq_versions ADD CONSTRAINT faq_versions_status_check
  CHECK (status IN ('draft', 'scheduled', 'published', 'archived'));

UPDATE tutorial_versions SET status = 'draft' WHERE status = 'in_review';
ALTER TABLE tutorial_versions DROP COLUMN submitted_by;
ALTER TABLE tutorial_versions DROP COLUMN content_hash;
ALTER TABLE tutorial_versions DROP CONSTRAINT tutorial_versions_status_check;
ALTER TABLE tutorial_versions ADD CONSTRAINT tutorial_versions_status_check
  CHECK (status IN ('draft', 'scheduled', 'published', 'archived'));
