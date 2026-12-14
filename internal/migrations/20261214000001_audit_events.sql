-- +goose Up
-- +goose StatementBegin

-- ============================================================
-- MODULE 4: audit trail
--
-- audit_events is append-only. Each event stores the hash of the
-- previous event in the same tenant chain plus its own hash, so any
-- edit, deletion or reordering breaks verification.
--
-- audit_chain_heads is the tip of each tenant chain. Writers lock
-- the row before appending, which serializes the chain per tenant
-- and prevents forks. The all-zero UUID is the platform chain for
-- events that have no organization.
-- ============================================================

CREATE TABLE audit_events (
  seq             BIGSERIAL PRIMARY KEY,
  id              UUID NOT NULL DEFAULT gen_random_uuid() UNIQUE,
  organization_id UUID NOT NULL,
  actor_id        UUID,
  action          TEXT NOT NULL,
  entity_type     TEXT NOT NULL,
  entity_id       UUID,
  before          JSONB,
  after           JSONB,
  ip              TEXT,
  user_agent      TEXT,
  chain_seq       BIGINT NOT NULL,
  prev_hash       TEXT NOT NULL,
  hash            TEXT NOT NULL,
  hash_algo       TEXT NOT NULL DEFAULT 'sha256',
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT uq_audit_events_chain UNIQUE (organization_id, chain_seq)
);

CREATE INDEX idx_audit_events_org_created
  ON audit_events(organization_id, created_at DESC);
CREATE INDEX idx_audit_events_actor
  ON audit_events(actor_id);
CREATE INDEX idx_audit_events_entity
  ON audit_events(entity_type, entity_id);

CREATE TABLE audit_chain_heads (
  organization_id UUID PRIMARY KEY,
  last_seq        BIGINT NOT NULL DEFAULT 0,
  last_hash       TEXT NOT NULL DEFAULT '',
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Platform-level events (signup, login, org creation) use this chain.
INSERT INTO audit_chain_heads (organization_id)
VALUES ('00000000-0000-0000-0000-000000000000')
ON CONFLICT DO NOTHING;

CREATE FUNCTION reject_audit_event_mutation() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'audit_events is append-only';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER trg_audit_events_append_only
  BEFORE UPDATE OR DELETE ON audit_events
  FOR EACH ROW EXECUTE FUNCTION reject_audit_event_mutation();

CREATE TRIGGER trg_audit_events_no_truncate
  BEFORE TRUNCATE ON audit_events
  FOR EACH STATEMENT EXECUTE FUNCTION reject_audit_event_mutation();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER IF EXISTS trg_audit_events_no_truncate ON audit_events;
DROP TRIGGER IF EXISTS trg_audit_events_append_only ON audit_events;
DROP FUNCTION IF EXISTS reject_audit_event_mutation();
DROP TABLE IF EXISTS audit_chain_heads;
DROP TABLE IF EXISTS audit_events;
-- +goose StatementEnd
