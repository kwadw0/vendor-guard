-- +goose Up
-- +goose StatementBegin

-- Data repair for pre-Module-1 organizations: every organization must have at
-- least one owner, otherwise nobody can manage members, roles or settings.
WITH orgs_without_owner AS (
  SELECT om.organization_id
  FROM organization_members om
  GROUP BY om.organization_id
  HAVING NOT EXISTS (
    SELECT 1
    FROM organization_members own
    JOIN roles r ON r.id = own.role_id
    WHERE own.organization_id = om.organization_id AND r.name = 'owner'
  )
),
first_member AS (
  SELECT DISTINCT ON (om.organization_id) om.id
  FROM organization_members om
  JOIN orgs_without_owner o ON o.organization_id = om.organization_id
  ORDER BY om.organization_id, om.created_at ASC
)
UPDATE organization_members om
SET role_id = (SELECT id FROM roles WHERE name = 'owner' AND organization_id IS NULL)
FROM first_member fm
WHERE om.id = fm.id;

-- organization_members is authoritative; keep users.role_id in sync so the
-- JWT role claim matches the membership row.
UPDATE users u
SET role_id = om.role_id
FROM organization_members om
WHERE om.user_id = u.id
  AND u.role_id <> om.role_id;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Data repair is intentionally not reversible.
SELECT 1;
-- +goose StatementEnd
