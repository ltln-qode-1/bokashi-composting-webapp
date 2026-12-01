-- +goose Up
-- Fixed-window request counters kept in Postgres (BCW-239; there is no Redis).
-- One row per (key, window_start); the ingestion endpoint allows 120 requests
-- per user per 60 s window. Rows of a key's earlier windows are deleted when
-- its next window opens.

CREATE TABLE api_rate_limits (
  key          TEXT        NOT NULL CHECK (char_length(key) BETWEEN 1 AND 200),
  window_start TIMESTAMPTZ NOT NULL,
  hits         INTEGER     NOT NULL CHECK (hits >= 0),
  PRIMARY KEY (key, window_start)
);

-- +goose Down
DROP TABLE api_rate_limits;
