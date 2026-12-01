-- +goose Up
-- Prerequisite tutorials (BCW-130): stable tut_ ids a learner should finish
-- first. Stored per version next to tag_ids; the stableId pattern is
-- enforced in the Go validator.
ALTER TABLE tutorial_versions
  ADD COLUMN prerequisite_tutorial_ids TEXT[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE tutorial_versions DROP COLUMN prerequisite_tutorial_ids;
