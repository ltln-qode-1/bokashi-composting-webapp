-- +goose Up
-- Recommendation outcome projection (BCW-255). rec_projection_watermark is the
-- singleton marker of how far event_store has been projected; rec_click_hold
-- parks a click whose impression has not been projected yet, until it resolves
-- or the hold expires. rec_outcomes gains the experiment arm of the user at
-- projection time so an outcome is attributable to slate item and arm.

CREATE TABLE rec_projection_watermark (
  singleton         BOOLEAN     PRIMARY KEY DEFAULT TRUE CHECK (singleton),
  processed_through TIMESTAMPTZ NOT NULL
);

CREATE TABLE rec_click_hold (
  event_id      UUID        PRIMARY KEY,
  impression_id UUID        NOT NULL,
  user_id       TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  occurred_at   TIMESTAMPTZ NOT NULL,
  held_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ix_rec_click_hold_impression ON rec_click_hold (impression_id);

ALTER TABLE rec_outcomes
  ADD COLUMN arm TEXT NOT NULL DEFAULT 'treatment' CHECK (arm IN ('treatment','holdout'));

-- +goose Down
ALTER TABLE rec_outcomes DROP COLUMN arm;
DROP TABLE rec_click_hold;
DROP TABLE rec_projection_watermark;
