-- +goose NO TRANSACTION
-- +goose Up
-- New motivation events (BCW-6). ADD VALUE cannot run inside a transaction.
ALTER TYPE event_type ADD VALUE IF NOT EXISTS 'step_complete';
ALTER TYPE event_type ADD VALUE IF NOT EXISTS 'faq_complete';
ALTER TYPE event_type ADD VALUE IF NOT EXISTS 'checkin';
ALTER TYPE event_type ADD VALUE IF NOT EXISTS 'badge_earned';

-- +goose Down
-- Postgres cannot drop enum values; rows may already use them, so this is a no-op.
SELECT 1;
