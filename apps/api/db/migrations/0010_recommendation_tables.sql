-- +goose Up
-- Recommendation tables (BCW-236): a generated slate and its ranked items,
-- the per-user treatment/holdout arm, the impressions actually rendered and
-- the outcomes attributed to them. user_id is the opaque text id used by the
-- other tables, so there are no foreign keys to users. rec_impressions and
-- rec_outcomes reference the slate item by impression_id; an impression row
-- is written once per item shown and an outcome at most once per kind.

CREATE TABLE rec_slate (
  slate_id     UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id      TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  surface      TEXT        NOT NULL CHECK (char_length(surface) BETWEEN 1 AND 100),
  basis        TEXT        NOT NULL CHECK (basis IN ('personalised','non_personalised','holdout')),
  generated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  expires_at   TIMESTAMPTZ NOT NULL,
  CONSTRAINT rec_slate_expiry_check CHECK (expires_at > generated_at)
);
CREATE INDEX ix_rec_slate_user ON rec_slate (user_id, generated_at DESC);

CREATE TABLE rec_slate_item (
  impression_id   UUID     PRIMARY KEY DEFAULT gen_random_uuid(),
  slate_id        UUID     NOT NULL REFERENCES rec_slate (slate_id) ON DELETE CASCADE,
  user_id         TEXT     NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  content_type    TEXT     NOT NULL CHECK (content_type IN ('tutorial','faq')),
  content_id      TEXT     NOT NULL CHECK (char_length(content_id) BETWEEN 1 AND 200),
  content_version INT      NOT NULL CHECK (content_version >= 1),
  slot_rank       SMALLINT NOT NULL CHECK (slot_rank >= 1),
  reason_code     TEXT     NOT NULL CHECK (char_length(reason_code) BETWEEN 1 AND 100),
  CONSTRAINT rec_slate_item_slot UNIQUE (slate_id, slot_rank)
);
CREATE INDEX ix_rec_slate_item_slate ON rec_slate_item (slate_id, slot_rank);

CREATE TABLE rec_arm (
  user_id     TEXT        PRIMARY KEY CHECK (char_length(user_id) BETWEEN 1 AND 200),
  arm         TEXT        NOT NULL CHECK (arm IN ('treatment','holdout')),
  assigned_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE rec_impressions (
  impression_id UUID        PRIMARY KEY REFERENCES rec_slate_item (impression_id) ON DELETE CASCADE,
  user_id       TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  shown_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  received_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX ix_rec_impressions_user ON rec_impressions (user_id, shown_at DESC);

CREATE TABLE rec_outcomes (
  outcome_id    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  impression_id UUID        NOT NULL REFERENCES rec_slate_item (impression_id) ON DELETE CASCADE,
  user_id       TEXT        NOT NULL CHECK (char_length(user_id) BETWEEN 1 AND 200),
  outcome       TEXT        NOT NULL CHECK (outcome IN ('clicked','started','completed','dismissed')),
  occurred_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT rec_outcomes_impression_outcome UNIQUE (impression_id, outcome)
);
CREATE INDEX ix_rec_outcomes_user ON rec_outcomes (user_id, occurred_at DESC);

-- +goose Down
DROP TABLE rec_outcomes;
DROP TABLE rec_impressions;
DROP TABLE rec_arm;
DROP TABLE rec_slate_item;
DROP TABLE rec_slate;
