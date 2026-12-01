-- +goose Up
-- Admin gamification-rule API (BCW-216): one audit row per write attempt.
-- outcome is success, error (validation or state failure) or denied (a
-- signed-in non-admin). rule_id is text because a failed create has no rule
-- row. actor_id is the opaque account id.

CREATE TABLE gam_rule_audit (
  audit_id   BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  actor_id   TEXT        NOT NULL CHECK (char_length(actor_id) BETWEEN 1 AND 200),
  action     TEXT        NOT NULL CHECK (action IN ('create','replace_draft','publish','rollback','delete')),
  rule_id    TEXT        NOT NULL CHECK (char_length(rule_id) <= 100),
  outcome    TEXT        NOT NULL CHECK (outcome IN ('success','error','denied')),
  detail     JSONB       NOT NULL DEFAULT '{}'::jsonb,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX ix_gra_rule ON gam_rule_audit (rule_id, created_at);

-- +goose Down
DROP TABLE gam_rule_audit;
