-- name: CreateUser :one
INSERT INTO users (
  first_name,
  last_name,
  email,
  password,
  phone,
  role_id,
  avatar_url,
  organization_id
) VALUES (
  $1,
  $2,
  $3,
  $4,
  $5,
  $6,
  $7,
  $8
) RETURNING *;

-- name: GetUserByEmail :one
SELECT * FROM users WHERE email = $1;

-- name: GetUserByID :one
SELECT * FROM users WHERE id = $1;

-- name: UpdateUser :one
UPDATE users SET
  first_name = $2,
  last_name = $3,
  email = $4,
  phone = $5,
  role_id = $6,
  avatar_url = $7
WHERE id = $1
RETURNING *;

-- name: UpdateUserPassword :one
UPDATE users SET
  password = $2
WHERE id = $1
RETURNING *;

-- name: DeleteUser :exec
DELETE FROM users
WHERE id = $1;

-- name: ListUsersByOrg :many
SELECT u.* FROM users u
JOIN organization_members om ON om.user_id = u.id
WHERE om.organization_id = $1
ORDER BY u.created_at DESC;

-- name: UpdateUserOrganization :one
UPDATE users SET
  organization_id = $2
WHERE id = $1 RETURNING *;

-- name: UpdateUserPartner :one
UPDATE users SET
  partner_id = $2
WHERE id = $1 RETURNING *;

-- name: UpdateUserRefreshToken :one
UPDATE users SET
  refresh_token = $2,
  refresh_token_expires_at = $3
WHERE id = $1 RETURNING *;

-- name: GetUserByRefreshToken :one
SELECT * FROM users
WHERE refresh_token = $1
  AND refresh_token_expires_at > now();

-- name: RevokeRefreshToken :exec
UPDATE users SET
  refresh_token = NULL,
  refresh_token_expires_at = NULL
WHERE id = $1;

-- name: VerifyUserEmail :one
UPDATE users SET email_verified = true WHERE id = $1 RETURNING *;

-- name: UnverifyUserEmail :one
UPDATE users SET email_verified = false WHERE id = $1 RETURNING *;

-- name: CreateEmailVerificationToken :one
INSERT INTO email_verification_tokens (user_id, token, expires_at)
VALUES ($1, $2, $3) RETURNING *;

-- name: GetEmailVerificationByToken :one
SELECT * FROM email_verification_tokens WHERE token = $1;

-- name: DeleteEmailVerificationByUserID :exec
DELETE FROM email_verification_tokens WHERE user_id = $1;

-- name: DeleteEmailVerificationByToken :exec
DELETE FROM email_verification_tokens WHERE token = $1;

-- name: CreatePasswordResetToken :one
INSERT INTO password_reset_tokens (user_id, token, expires_at)
VALUES ($1, $2, $3) RETURNING *;

-- name: GetPasswordResetByToken :one
SELECT * FROM password_reset_tokens WHERE token = $1;

-- name: MarkPasswordResetUsed :one
UPDATE password_reset_tokens SET used_at = now() WHERE id = $1 RETURNING *;

-- name: DeletePasswordResetByToken :exec
DELETE FROM password_reset_tokens WHERE token = $1;



-- ============================================================
-- ROLES
-- ============================================================

-- name: CreateRole :one
INSERT INTO roles (
  name,
  description,
  organization_id
) VALUES (
  $1,
  $2,
  $3
) RETURNING *;

-- name: GetRoleByID :one
-- Platform roles plus the caller's org roles only.
SELECT * FROM roles
WHERE id = $1
  AND (organization_id IS NULL OR organization_id = sqlc.arg(organization_id)::uuid);

-- name: GetRoleByName :one
-- Built-in platform role lookup (organization_id IS NULL).
SELECT * FROM roles WHERE name = $1 AND organization_id IS NULL;

-- name: GetRoleByNameAndOrg :one
SELECT * FROM roles
WHERE name = sqlc.arg(name)
  AND organization_id IS NOT DISTINCT FROM sqlc.narg(organization_id)::uuid;

-- name: ListRoles :many
-- Built-in roles plus the caller's org roles.
SELECT * FROM roles
WHERE organization_id IS NULL
   OR organization_id = sqlc.narg(organization_id)::uuid
ORDER BY (organization_id IS NOT NULL), name;

-- name: UpdateRole :one
UPDATE roles SET
  name = $2,
  description = $3
WHERE id = $1
  AND organization_id = $4
RETURNING *;

-- name: DeleteRole :one
DELETE FROM roles
WHERE id = $1
  AND organization_id = $2
RETURNING *;

-- ============================================================
-- ORGANIZATION MEMBERS
-- ============================================================

-- name: CreateOrganizationMember :one
INSERT INTO organization_members (
  organization_id,
  user_id,
  role_id
) VALUES (
  $1,
  $2,
  $3
) RETURNING *;

-- name: GetOrganizationMember :one
SELECT om.*, r.name AS role_name
FROM organization_members om
JOIN roles r ON r.id = om.role_id
WHERE om.organization_id = $1 AND om.user_id = $2;

-- name: GetOrganizationMembershipByUserID :one
SELECT om.organization_id, om.user_id, om.role_id, r.name AS role_name
FROM organization_members om
JOIN roles r ON r.id = om.role_id
WHERE om.user_id = $1;

-- name: ListOrganizationMembersByOrg :many
SELECT om.organization_id,
       om.user_id,
       om.role_id,
       r.name AS role_name,
       u.first_name,
       u.last_name,
       u.email,
       u.phone,
       u.avatar_url,
       u.is_active,
       u.created_at AS user_created_at
FROM organization_members om
JOIN users u ON u.id = om.user_id
JOIN roles r ON r.id = om.role_id
WHERE om.organization_id = $1
ORDER BY u.created_at DESC;

-- name: UpdateOrganizationMemberRole :one
UPDATE organization_members SET
  role_id = $3
WHERE organization_id = $1 AND user_id = $2
RETURNING *;

-- name: DeleteOrganizationMember :exec
DELETE FROM organization_members
WHERE organization_id = $1 AND user_id = $2;

-- name: CountOrganizationMembersByRole :one
SELECT COUNT(*) FROM organization_members WHERE role_id = $1;

-- name: CountUsersByRole :one
SELECT COUNT(*) FROM users WHERE role_id = $1;

-- name: CountPartnerInvitationsByRole :one
SELECT COUNT(*) FROM partner_invitations WHERE role_id = $1;

-- name: CreateOrganization :one
INSERT INTO organizations (
  name,
  description,
  website_url,
  industry,
  team_size,
  primary_customer_type,
  owner_role
) VALUES (
  $1,
  $2,
  $3,
  $4,
  $5,
  $6,
  $7
) RETURNING *;

-- name: GetOrganizationById :one
SELECT * FROM organizations WHERE id = $1;

-- name: GetAllOrganizations :many
SELECT * FROM organizations;

-- name: GetOrganizationByUserID :one
-- Membership table is the source of truth for tenant scoping.
SELECT o.* FROM organizations o
INNER JOIN organization_members om ON om.organization_id = o.id
WHERE om.user_id = $1::uuid;

-- name: UpdateOrganization :one
UPDATE organizations SET
  name = $2,
  description = $3,
  website_url = $4,
  industry = $5,
  team_size = $6,
  primary_customer_type = $7,
  owner_role = $8
  WHERE id = $1
  RETURNING *;
 
-- name: DeleteOrganization :exec
DELETE FROM organizations WHERE id = $1;

-- name: GetPartnerById :one
SELECT * FROM partners WHERE id = $1 AND deleted_at IS NULL;

-- name: GetPartnerByIDIncludingDeleted :one
-- History/authorization lookups only: an archived vendor's submissions stay
-- readable by the owning org.
SELECT * FROM partners WHERE id = $1;

-- name: CreatePartners :one 
INSERT INTO partners (
  organization_id,
  name,
  email,
  phone
) VALUES (
  $1,
  $2,
  $3,
  $4
) RETURNING *;

-- name: UpdatePartner :one

UPDATE partners SET
  name=$2,
  email=$3,
  phone=$4,
  status=$5
WHERE id = $1 AND deleted_at IS NULL
RETURNING *;

-- name: UpdatePartnerStatus :one
UPDATE partners SET
  status=$2
WHERE id = $1 AND deleted_at IS NULL
RETURNING *;

-- name: DeletePartner :exec
UPDATE partners SET deleted_at = now()
WHERE id = $1 AND deleted_at IS NULL;

-- name: RevokeAssignmentsByPartner :exec
UPDATE form_assignments SET status = 'revoked'
WHERE partner_id = $1 AND status != 'revoked';

-- name: ExpirePendingPartnerInvitations :exec
UPDATE partner_invitations SET status = 'cancelled'
WHERE partner_id = $1 AND status = 'pending';

-- name: DeactivatePartnerUsers :exec
UPDATE users SET
  is_active = false,
  refresh_token = NULL,
  refresh_token_expires_at = NULL
WHERE partner_id = sqlc.arg(partner_id)::uuid
  AND organization_id IS NULL;

-- name: GetPartnerByUserID :one
SELECT p.* FROM partners p
INNER JOIN users u ON u.partner_id = p.id
WHERE u.id = $1::uuid AND p.deleted_at IS NULL;

-- name: GetPartnersByOrg :many
SELECT * FROM partners
WHERE organization_id = $1 AND deleted_at IS NULL
ORDER BY created_at DESC;

-- name: CreatePartnerInvitation :one
INSERT INTO partner_invitations (
  partner_id,
  email,
  token,
  invited_by,
  role_id,
  expires_at
) VALUES (
  $1, $2, $3, $4, $5, $6
) RETURNING *;

-- name: GetPartnerInvitationByToken :one
SELECT * FROM partner_invitations WHERE token = $1;

-- name: GetPartnerInvitationsByPartner :many
SELECT * FROM partner_invitations WHERE partner_id = $1 ORDER BY created_at DESC;

-- name: UpdatePartnerInvitationStatus :one
UPDATE partner_invitations SET status = $2 WHERE id = $1 RETURNING *;

-- name: ExpireSupersededPartnerInvitations :exec
UPDATE partner_invitations SET status = 'expired'
WHERE partner_id = $1 AND email = $2 AND status = 'pending' AND id != $3;


-- ============================================================
-- FORM TEMPLATES
-- ============================================================

-- name: CreateFormTemplate :one
INSERT INTO form_templates (
  title,
  description,
  category,
  organization_id
) VALUES (
  $1,
  $2,
  $3,
  $4
) RETURNING *;

-- name: GetFormTemplateByID :one
SELECT * FROM form_templates
WHERE id = $1
  AND deleted_at IS NULL
  AND (organization_id IS NULL OR organization_id = sqlc.narg(organization_id)::uuid);

-- name: GetAllFormTemplates :many
-- Platform library (organization_id IS NULL) plus the caller's org templates.
SELECT * FROM form_templates
WHERE is_active = true
  AND deleted_at IS NULL
  AND (organization_id IS NULL OR organization_id = sqlc.narg(organization_id)::uuid)
ORDER BY (organization_id IS NOT NULL), created_at DESC;

-- name: UpdateFormTemplate :one
UPDATE form_templates SET
  title = $2,
  description = $3,
  category = $4,
  is_active = $5
WHERE id = $1
  AND deleted_at IS NULL
  AND organization_id = sqlc.arg(organization_id)::uuid
RETURNING *;

-- name: DeleteFormTemplate :exec
UPDATE form_templates SET deleted_at = now()
WHERE id = $1
  AND deleted_at IS NULL
  AND organization_id = $2;


-- ============================================================
-- FORMS
-- ============================================================

-- name: CreateForm :one
INSERT INTO forms (
  organization_id,
  template_id,
  title,
  description,
  status,
  allow_resubmit
) VALUES (
  $1,
  $2,
  $3,
  $4,
  $5,
  $6
) RETURNING *;

-- name: GetFormByID :one
SELECT * FROM forms WHERE id = $1 AND deleted_at IS NULL;

-- name: GetFormByIDIncludingDeleted :one
-- History/authorization lookups only: archived forms keep their submissions
-- readable by the owning org.
SELECT * FROM forms WHERE id = $1;

-- name: GetFormsByOrg :many
SELECT * FROM forms
WHERE organization_id = $1 AND deleted_at IS NULL
ORDER BY created_at DESC;

-- name: UpdateForm :one
UPDATE forms SET
  title = $2,
  description = $3,
  status = $4,
  allow_resubmit = $5
WHERE id = $1 AND deleted_at IS NULL
RETURNING *;

-- name: DeleteForm :exec
UPDATE forms SET deleted_at = now()
WHERE id = $1 AND deleted_at IS NULL;

-- name: RevokeAssignmentsByForm :exec
UPDATE form_assignments SET status = 'revoked'
WHERE form_id = $1 AND status != 'revoked';

-- name: CloneTemplateToForm :one
INSERT INTO forms (
  organization_id,
  template_id,
  title,
  description,
  status,
  allow_resubmit
)
SELECT
  $1,
  $2,
  $3,
  ft.description,
  'draft',
  false
FROM form_templates ft
WHERE ft.id = $2 AND ft.deleted_at IS NULL
RETURNING *;


-- ============================================================
-- FORM SECTIONS
-- ============================================================

-- name: CreateFormSection :one
INSERT INTO form_sections (
  form_id,
  template_id,
  title,
  description,
  sort_order
) VALUES (
  $1, $2, $3, $4, $5
) RETURNING *;

-- name: GetFormSectionByID :one
SELECT * FROM form_sections WHERE id = $1;

-- name: GetFormSectionsByFormID :many
SELECT * FROM form_sections
WHERE form_id = $1
ORDER BY sort_order ASC;

-- name: GetTemplateSectionsByTemplateID :many
SELECT * FROM form_sections
WHERE template_id = $1
ORDER BY sort_order ASC;

-- name: UpdateFormSection :one
UPDATE form_sections SET
  title = $2,
  description = $3,
  sort_order = $4
WHERE id = $1
RETURNING *;

-- name: DeleteFormSection :exec
DELETE FROM form_sections WHERE id = $1;

-- ============================================================
-- FORM FIELDS
-- ============================================================

-- name: CreateFormField :one
INSERT INTO form_fields (
  form_id,
  template_id,
  section_id,
  field_type,
  label,
  key,
  description,
  placeholder,
  is_required,
  sort_order,
  validation,
  options
) VALUES (
  $1,
  $2,
  $3,
  $4,
  $5,
  $6,
  $7,
  $8,
  $9,
  $10,
  $11,
  $12
) RETURNING *;

-- name: GetFormFieldByID :one
SELECT * FROM form_fields WHERE id = $1;

-- name: GetFormFieldsByFormID :many
SELECT * FROM form_fields
WHERE form_id = $1
ORDER BY sort_order ASC;

-- name: GetTemplateFieldsByTemplateID :many
SELECT * FROM form_fields
WHERE template_id = $1
ORDER BY sort_order ASC;

-- name: GetFormFieldsBySectionID :many
SELECT * FROM form_fields
WHERE section_id = $1
ORDER BY sort_order ASC;

-- name: UpdateFormField :one
UPDATE form_fields SET
  field_type = $2,
  label = $3,
  description = $4,
  placeholder = $5,
  is_required = $6,
  sort_order = $7,
  validation = $8,
  options = $9
WHERE id = $1
RETURNING *;

-- name: DeleteFormField :exec
DELETE FROM form_fields WHERE id = $1;


-- ============================================================
-- FORM SUBMISSIONS
-- ============================================================

-- name: CreateFormSubmission :one
INSERT INTO form_submissions (
  form_id,
  partner_id,
  submitted_by,
  status,
  responses,
  submitted_at,
  parent_submission_id,
  version,
  form_snapshot
) VALUES (
  $1,
  $2,
  $3,
  $4,
  $5,
  $6,
  $7,
  $8,
  $9
) RETURNING *;

-- name: GetFormSubmissionByID :one
SELECT * FROM form_submissions WHERE id = $1 AND deleted_at IS NULL;

-- name: GetFormSubmissionForUpdate :one
-- Review path: lock the row before validating a state transition.
SELECT * FROM form_submissions
WHERE id = $1 AND deleted_at IS NULL
FOR UPDATE;

-- name: GetLatestSubmissionForPair :one
-- Version chain lookup. Includes archived rows on purpose: the unique
-- (form_id, partner_id, version) index covers them too.
SELECT * FROM form_submissions
WHERE form_id = $1 AND partner_id = $2
ORDER BY version DESC
LIMIT 1;

-- name: GetFormSubmissionsByFormID :many
SELECT * FROM form_submissions
WHERE form_id = $1 AND deleted_at IS NULL
ORDER BY created_at DESC;

-- name: GetFormSubmissionsByPartnerID :many
SELECT * FROM form_submissions
WHERE partner_id = $1 AND deleted_at IS NULL
ORDER BY created_at DESC;

-- name: ListSubmissionsEnriched :many
SELECT fs.*,
       f.title  AS form_title,
       f.status AS form_status,
       p.name   AS partner_name,
       p.email  AS partner_email,
       COUNT(*) OVER() AS total_count
FROM form_submissions fs
JOIN forms f ON f.id = fs.form_id
JOIN partners p ON p.id = fs.partner_id
WHERE f.organization_id = sqlc.arg(organization_id)
  AND fs.deleted_at IS NULL
  AND (sqlc.narg(form_id)::uuid IS NULL OR fs.form_id = sqlc.narg(form_id)::uuid)
  AND (sqlc.narg(status)::text IS NULL OR fs.status = sqlc.narg(status)::text)
  AND (sqlc.narg(partner_id)::uuid IS NULL OR fs.partner_id = sqlc.narg(partner_id)::uuid)
  AND (sqlc.narg(q)::text IS NULL OR f.title ILIKE '%' || sqlc.narg(q) || '%' OR p.name ILIKE '%' || sqlc.narg(q) || '%' OR p.email ILIKE '%' || sqlc.narg(q) || '%' OR fs.responses::text ILIKE '%' || sqlc.narg(q) || '%')
  AND (sqlc.narg(date_from)::timestamptz IS NULL OR fs.submitted_at >= sqlc.narg(date_from)::timestamptz)
  AND (sqlc.narg(date_to)::timestamptz IS NULL OR fs.submitted_at <= sqlc.narg(date_to)::timestamptz)
ORDER BY
  CASE WHEN sqlc.arg(sort_col)::text = 'submitted_at' AND sqlc.arg(sort_order)::text = 'asc' THEN fs.submitted_at END ASC,
  CASE WHEN sqlc.arg(sort_col)::text = 'submitted_at' AND sqlc.arg(sort_order)::text = 'desc' THEN fs.submitted_at END DESC,
  CASE WHEN sqlc.arg(sort_col)::text = 'created_at' AND sqlc.arg(sort_order)::text = 'asc' THEN fs.created_at END ASC,
  CASE WHEN sqlc.arg(sort_col)::text = 'created_at' AND sqlc.arg(sort_order)::text = 'desc' THEN fs.created_at END DESC,
  fs.submitted_at DESC
LIMIT sqlc.arg(limit_val) OFFSET sqlc.arg(offset_val);

-- ============================================================
-- FORM ASSIGNMENTS
-- ============================================================

-- name: AssignFormToPartner :one
INSERT INTO form_assignments (form_id, partner_id, assigned_by, due_at)
VALUES ($1, $2, $3, $4)
ON CONFLICT (form_id, partner_id) WHERE status != 'revoked' DO NOTHING
RETURNING *;

-- name: GetLiveAssignment :one
SELECT * FROM form_assignments
WHERE form_id = $1 AND partner_id = $2 AND status != 'revoked';

-- name: GetLiveAssignmentForUpdate :one
-- Submit path: serialize concurrent submissions for the same assignment.
SELECT * FROM form_assignments
WHERE form_id = $1 AND partner_id = $2 AND status != 'revoked'
FOR UPDATE;

-- name: GetAssignmentsByFormID :many
SELECT fa.*,
       p.name AS partner_name,
       p.email AS partner_email,
       (SELECT COUNT(*) FROM form_submissions fs WHERE fs.form_id = fa.form_id AND fs.partner_id = fa.partner_id) AS submissions_count
FROM form_assignments fa
JOIN partners p ON p.id = fa.partner_id
WHERE fa.form_id = $1
  AND (sqlc.narg(status_filter)::text IS NULL OR fa.status = sqlc.narg(status_filter)::text)
ORDER BY fa.created_at DESC;

-- name: GetAssignmentsByPartnerID :many
SELECT fa.*,
       f.title AS form_title,
       f.status AS form_status
FROM form_assignments fa
JOIN forms f ON f.id = fa.form_id
WHERE fa.partner_id = $1
  AND (sqlc.narg(status_filter)::text IS NULL OR fa.status = sqlc.narg(status_filter)::text)
ORDER BY fa.created_at DESC;

-- name: UpdateAssignmentStatus :one
UPDATE form_assignments SET
  status = $2,
  submitted_at = $3
WHERE id = $1
RETURNING *;

-- name: GetSubmissionEnrichedByID :one
SELECT fs.*,
       f.title AS form_title,
       f.status AS form_status,
       p.name AS partner_name,
       p.email AS partner_email
FROM form_submissions fs
JOIN forms f ON f.id = fs.form_id
JOIN partners p ON p.id = fs.partner_id
WHERE fs.id = sqlc.arg(id) AND fs.deleted_at IS NULL;

-- name: UpdateFormSubmission :one
UPDATE form_submissions SET
  status = $2,
  responses = $3
WHERE id = $1 AND deleted_at IS NULL
RETURNING *;

-- name: ReviewFormSubmission :one
UPDATE form_submissions SET
  status = $2,
  reviewed_by = $3,
  reviewed_at = now()
WHERE id = $1 AND deleted_at IS NULL
RETURNING *;

-- name: MarkFormSubmissionInReview :one
UPDATE form_submissions SET status = 'in_review'
WHERE id = $1 AND deleted_at IS NULL
RETURNING *;

-- name: ReopenFormSubmission :one
UPDATE form_submissions SET
  status = 'in_review',
  reviewed_by = NULL,
  reviewed_at = NULL
WHERE id = $1 AND deleted_at IS NULL
RETURNING *;

-- ============================================================
-- REVIEW COMMENTS
-- ============================================================

-- name: CreateReviewComment :one
INSERT INTO review_comments (
  submission_id,
  field_key,
  author_id,
  body,
  is_internal
) VALUES (
  $1, $2, $3, $4, $5
) RETURNING *;

-- name: GetReviewCommentByID :one
SELECT * FROM review_comments WHERE id = $1;

-- name: ListReviewComments :many
SELECT rc.*, u.first_name, u.last_name
FROM review_comments rc
JOIN users u ON u.id = rc.author_id
WHERE rc.submission_id = $1
  AND (sqlc.arg(include_internal)::boolean OR rc.is_internal = false)
ORDER BY rc.created_at ASC;

-- name: DeleteReviewComment :exec
DELETE FROM review_comments WHERE id = $1;

-- ============================================================
-- AUDIT EVENTS
-- ============================================================

-- name: LockAuditChainHead :one
-- Upsert-and-lock: the DO UPDATE takes a row lock, serializing appends
-- for this tenant without a read-then-insert race.
INSERT INTO audit_chain_heads (organization_id)
VALUES ($1)
ON CONFLICT (organization_id) DO UPDATE SET updated_at = now()
RETURNING last_seq, last_hash;

-- name: UpdateAuditChainHead :exec
UPDATE audit_chain_heads
SET last_seq = $2, last_hash = $3, updated_at = now()
WHERE organization_id = $1;

-- name: CreateAuditEvent :one
INSERT INTO audit_events (
  id,
  organization_id,
  actor_id,
  action,
  entity_type,
  entity_id,
  before,
  after,
  ip,
  user_agent,
  chain_seq,
  prev_hash,
  hash,
  hash_algo
) VALUES (
  $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14
) RETURNING *;

-- name: ListAuditEvents :many
SELECT ae.*, COUNT(*) OVER() AS total_count
FROM audit_events ae
WHERE ae.organization_id = sqlc.arg(organization_id)
  AND (sqlc.narg(actor_id)::uuid IS NULL OR ae.actor_id = sqlc.narg(actor_id)::uuid)
  AND (sqlc.narg(action)::text IS NULL OR ae.action = sqlc.narg(action)::text)
  AND (sqlc.narg(entity_type)::text IS NULL OR ae.entity_type = sqlc.narg(entity_type)::text)
  AND (sqlc.narg(entity_id)::uuid IS NULL OR ae.entity_id = sqlc.narg(entity_id)::uuid)
  AND (sqlc.narg(date_from)::timestamptz IS NULL OR ae.created_at >= sqlc.narg(date_from)::timestamptz)
  AND (sqlc.narg(date_to)::timestamptz IS NULL OR ae.created_at <= sqlc.narg(date_to)::timestamptz)
ORDER BY ae.seq DESC
LIMIT sqlc.arg(limit_val) OFFSET sqlc.arg(offset_val);

-- name: GetAuditChainHead :one
SELECT * FROM audit_chain_heads WHERE organization_id = $1;

-- name: ListAuditEventsForVerify :many
SELECT * FROM audit_events
WHERE organization_id = $1
ORDER BY chain_seq ASC;
