-- +goose NO TRANSACTION
-- +goose Up
-- The ingest route accepts recommendation events (packages/contracts/events.json)
-- but web_access_logs.event_type never gained them, so the insert cast failed.
-- ADD VALUE cannot run inside a transaction.
ALTER TYPE event_type ADD VALUE IF NOT EXISTS 'recommendation_shown';
ALTER TYPE event_type ADD VALUE IF NOT EXISTS 'recommendation_clicked';

-- +goose Down
-- Postgres cannot drop enum values; rows may already use them, so this is a no-op.
SELECT 1;
