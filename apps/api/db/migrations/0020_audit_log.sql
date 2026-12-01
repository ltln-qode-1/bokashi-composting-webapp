-- +goose Up
-- Append-only audit log (BCW-168). Monthly RANGE partitions by occurred_at; the
-- primary key includes the partition key. The in-process job in
-- internal/audit keeps the current and next month's partitions in place; there
-- is deliberately no DEFAULT partition. outcome also records denied attempts
-- (reason, e.g. forbidden_role). actor_id is the opaque account id, never PII.

CREATE SEQUENCE audit_log_audit_id_seq AS BIGINT;

CREATE TABLE audit_log (
  audit_id      BIGINT      NOT NULL DEFAULT nextval('audit_log_audit_id_seq'),
  occurred_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  actor_id      TEXT        CHECK (actor_id IS NULL OR char_length(actor_id) BETWEEN 1 AND 200),
  action        TEXT        NOT NULL CHECK (char_length(action) BETWEEN 1 AND 100),
  resource_type TEXT        NOT NULL CHECK (char_length(resource_type) BETWEEN 1 AND 100),
  resource_id   TEXT        CHECK (resource_id IS NULL OR char_length(resource_id) <= 200),
  outcome       TEXT        NOT NULL,
  reason        TEXT        CHECK (reason IS NULL OR char_length(reason) <= 200),
  detail        JSONB       NOT NULL DEFAULT '{}'::jsonb,
  CONSTRAINT audit_log_pkey PRIMARY KEY (occurred_at, audit_id),
  CONSTRAINT audit_log_outcome_check CHECK (outcome IN ('success','error','denied'))
) PARTITION BY RANGE (occurred_at);

ALTER SEQUENCE audit_log_audit_id_seq OWNED BY audit_log.audit_id;

CREATE INDEX audit_log_actor_idx ON audit_log (actor_id, occurred_at);
CREATE INDEX audit_log_resource_idx ON audit_log (resource_type, resource_id, occurred_at);

-- +goose StatementBegin
CREATE FUNCTION audit_log_block_change() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'audit_log is append-only: % is not allowed', TG_OP
    USING ERRCODE = 'restrict_violation';
END
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

-- A row trigger on the partitioned parent is cloned onto every partition.
CREATE TRIGGER audit_log_no_update_delete
  BEFORE UPDATE OR DELETE ON audit_log
  FOR EACH ROW EXECUTE FUNCTION audit_log_block_change();
CREATE TRIGGER audit_log_no_truncate
  BEFORE TRUNCATE ON audit_log
  FOR EACH STATEMENT EXECUTE FUNCTION audit_log_block_change();

-- +goose StatementBegin
DO $$
DECLARE
  m date;
BEGIN
  FOR m IN SELECT date_trunc('month', now())::date + (i * interval '1 month') FROM generate_series(0, 1) AS i LOOP
    EXECUTE format(
      'CREATE TABLE %I PARTITION OF audit_log FOR VALUES FROM (%L) TO (%L)',
      'audit_log_y' || to_char(m, 'YYYY') || 'm' || to_char(m, 'MM'), m, (m + interval '1 month')::date);
  END LOOP;

  -- The app runtime role (bokashi_app) may only append and read. The grant
  -- is skipped where that role does not exist (local dev runs as the owner).
  REVOKE ALL ON audit_log, audit_log_audit_id_seq FROM PUBLIC;
  IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'bokashi_app') THEN
    GRANT INSERT, SELECT ON audit_log TO bokashi_app;
    GRANT USAGE ON SEQUENCE audit_log_audit_id_seq TO bokashi_app;
  END IF;
END
$$;
-- +goose StatementEnd

-- +goose Down
DROP TABLE audit_log;
DROP FUNCTION audit_log_block_change();
