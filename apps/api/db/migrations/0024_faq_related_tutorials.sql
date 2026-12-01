-- +goose Up
-- Related tutorials on FAQs (BCW-130): stable tut_ ids shown next to an
-- answer. Stored per version beside tag_ids; the stableId pattern is enforced
-- in the Go validator (tutorials.ValidateIDList).
ALTER TABLE faq_versions
  ADD COLUMN related_tutorial_ids TEXT[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE faq_versions DROP COLUMN related_tutorial_ids;
