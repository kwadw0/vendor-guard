-- +goose Up
-- +goose StatementBegin

-- ============================================================
-- MODULE 1: multi-tenant authorization
--
-- 1. organization_members is the source of truth for "who belongs
--    to which org and with what role". users.organization_id and
--    users.role_id are kept in sync for backwards compatibility.
-- 2. roles become tenant-owned. organization_id IS NULL marks the
--    built-in platform roles; non-null marks custom org roles.
-- 3. form_templates become tenant-visible. organization_id IS NULL
--    marks the platform template library.
-- ============================================================

ALTER TABLE roles
  ADD COLUMN organization_id UUID REFERENCES organizations(id) ON DELETE CASCADE;

-- The old global unique constraint blocked two orgs from using the
-- same custom role name. Replace it with partial indexes.
ALTER TABLE roles DROP CONSTRAINT IF EXISTS roles_name_key;

CREATE UNIQUE INDEX uq_roles_global_name
  ON roles(name) WHERE organization_id IS NULL;
CREATE UNIQUE INDEX uq_roles_org_name
  ON roles(organization_id, name) WHERE organization_id IS NOT NULL;
CREATE INDEX idx_roles_organization_id ON roles(organization_id);

CREATE TABLE organization_members (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  organization_id UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id         UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role_id         UUID NOT NULL REFERENCES roles(id),
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT uq_organization_members_org_user UNIQUE (organization_id, user_id)
);

CREATE INDEX idx_organization_members_user_id ON organization_members(user_id);
CREATE INDEX idx_organization_members_role_id ON organization_members(role_id);

CREATE TRIGGER trg_organization_members_updated_at
  BEFORE UPDATE ON organization_members
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Backfill one membership per existing org user.
INSERT INTO organization_members (organization_id, user_id, role_id)
SELECT organization_id, id, role_id
FROM users
WHERE organization_id IS NOT NULL
ON CONFLICT (organization_id, user_id) DO NOTHING;

ALTER TABLE form_templates
  ADD COLUMN organization_id UUID REFERENCES organizations(id) ON DELETE CASCADE;

CREATE INDEX idx_form_templates_organization_id ON form_templates(organization_id);

-- Existing templates were a shared global library.
UPDATE form_templates SET organization_id = NULL WHERE organization_id IS NOT NULL;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin

DROP INDEX IF EXISTS idx_form_templates_organization_id;
ALTER TABLE form_templates DROP COLUMN IF EXISTS organization_id;

DROP TRIGGER IF EXISTS trg_organization_members_updated_at ON organization_members;
DROP TABLE IF EXISTS organization_members;

DROP INDEX IF EXISTS idx_roles_organization_id;
DROP INDEX IF EXISTS uq_roles_org_name;
DROP INDEX IF EXISTS uq_roles_global_name;
ALTER TABLE roles DROP COLUMN IF EXISTS organization_id;

ALTER TABLE roles ADD CONSTRAINT roles_name_key UNIQUE (name);

-- +goose StatementEnd
