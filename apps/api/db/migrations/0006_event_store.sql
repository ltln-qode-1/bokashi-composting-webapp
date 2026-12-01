-- +goose Up
-- Partitioned event store (BCW-215). Monthly RANGE partitions by event_ts; the
-- primary key must include the partition key. There is deliberately no DEFAULT
-- partition: an insert outside every partition errors instead of being parked
-- silently. Privacy matches web_access_logs: no PII, user_id is an opaque text
-- identifier (never a uuid column) and session_id is the anonymous session.
-- event_name values come from packages/contracts/events.json plus the two
-- recommendation events named by the ticket.

CREATE TABLE event_store (
  event_id       UUID        NOT NULL,
  event_ts       TIMESTAMPTZ NOT NULL,
  event_name     TEXT        NOT NULL,
  user_id        TEXT        CHECK (user_id IS NULL OR char_length(user_id) BETWEEN 1 AND 200),
  session_id     TEXT,
  feature_target TEXT,
  properties     JSONB       NOT NULL DEFAULT '{}'::jsonb,
  CONSTRAINT event_store_pkey PRIMARY KEY (event_id, event_ts),
  CONSTRAINT event_store_event_name_check CHECK (event_name IN (
    'page_view','switch_tab','view_3d_step','click_faq_3d',
    'step_complete','faq_complete','checkin','badge_earned',
    'recommendation_shown','recommendation_clicked'
  ))
) PARTITION BY RANGE (event_ts);

CREATE INDEX event_store_event_ts_idx ON event_store (event_ts);
CREATE INDEX event_store_user_ts_idx ON event_store (user_id, event_ts);
CREATE INDEX event_store_name_ts_idx ON event_store (event_name, event_ts);

-- +goose StatementBegin
DO $$
DECLARE
  m date;
BEGIN
  FOR m IN SELECT date_trunc('month', now())::date + (i * interval '1 month') FROM generate_series(0, 1) AS i LOOP
    EXECUTE format(
      'CREATE TABLE %I PARTITION OF event_store FOR VALUES FROM (%L) TO (%L)',
      'event_store_' || to_char(m, 'YYYY_MM'), m, (m + interval '1 month')::date);
  END LOOP;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE event_store;
