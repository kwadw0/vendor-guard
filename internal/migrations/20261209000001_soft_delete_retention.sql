-- +goose Up
-- +goose StatementBegin

-- ============================================================
-- MODULE 2: tenancy & retention
--
-- Tenant-owned records are archived with deleted_at instead of being
-- hard-deleted. Compliance history (submissions, assignments, invitations)
-- must survive vendor/form deletion, so the foreign keys that used to
-- cascade are now RESTRICT: a hard DELETE fails while history exists.
-- ============================================================

ALTER TABLE partners         ADD COLUMN deleted_at TIMESTAMPTZ;
ALTER TABLE forms            ADD COLUMN deleted_at TIMESTAMPTZ;
ALTER TABLE form_templates   ADD COLUMN deleted_at TIMESTAMPTZ;
ALTER TABLE form_submissions ADD COLUMN deleted_at TIMESTAMPTZ;

-- Active-row indexes keep the "WHERE deleted_at IS NULL" filters cheap.
CREATE INDEX idx_partners_active ON partners(organization_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_forms_active ON forms(organization_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_form_templates_active ON form_templates(organization_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_form_submissions_active ON form_submissions(form_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_form_submissions_partner_active ON form_submissions(partner_id) WHERE deleted_at IS NULL;

-- A deleted vendor's email may be reused; live rows stay unique.
ALTER TABLE partners DROP CONSTRAINT IF EXISTS partners_email_key;
CREATE UNIQUE INDEX uq_partners_email_active ON partners(email) WHERE deleted_at IS NULL;

-- History must not disappear when a vendor or form is removed.
ALTER TABLE form_submissions DROP CONSTRAINT IF EXISTS form_submissions_form_id_fkey;
ALTER TABLE form_submissions ADD CONSTRAINT form_submissions_form_id_fkey
  FOREIGN KEY (form_id) REFERENCES forms(id) ON DELETE RESTRICT;

ALTER TABLE form_submissions DROP CONSTRAINT IF EXISTS form_submissions_partner_id_fkey;
ALTER TABLE form_submissions ADD CONSTRAINT form_submissions_partner_id_fkey
  FOREIGN KEY (partner_id) REFERENCES partners(id) ON DELETE RESTRICT;

ALTER TABLE form_assignments DROP CONSTRAINT IF EXISTS form_assignments_form_id_fkey;
ALTER TABLE form_assignments ADD CONSTRAINT form_assignments_form_id_fkey
  FOREIGN KEY (form_id) REFERENCES forms(id) ON DELETE RESTRICT;

ALTER TABLE form_assignments DROP CONSTRAINT IF EXISTS form_assignments_partner_id_fkey;
ALTER TABLE form_assignments ADD CONSTRAINT form_assignments_partner_id_fkey
  FOREIGN KEY (partner_id) REFERENCES partners(id) ON DELETE RESTRICT;

ALTER TABLE partner_invitations DROP CONSTRAINT IF EXISTS partner_invitations_partner_id_fkey;
ALTER TABLE partner_invitations ADD CONSTRAINT partner_invitations_partner_id_fkey
  FOREIGN KEY (partner_id) REFERENCES partners(id) ON DELETE RESTRICT;

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE partner_invitations DROP CONSTRAINT IF EXISTS partner_invitations_partner_id_fkey;
ALTER TABLE partner_invitations ADD CONSTRAINT partner_invitations_partner_id_fkey
  FOREIGN KEY (partner_id) REFERENCES partners(id) ON DELETE CASCADE;

ALTER TABLE form_assignments DROP CONSTRAINT IF EXISTS form_assignments_partner_id_fkey;
ALTER TABLE form_assignments ADD CONSTRAINT form_assignments_partner_id_fkey
  FOREIGN KEY (partner_id) REFERENCES partners(id) ON DELETE CASCADE;

ALTER TABLE form_assignments DROP CONSTRAINT IF EXISTS form_assignments_form_id_fkey;
ALTER TABLE form_assignments ADD CONSTRAINT form_assignments_form_id_fkey
  FOREIGN KEY (form_id) REFERENCES forms(id) ON DELETE CASCADE;

ALTER TABLE form_submissions DROP CONSTRAINT IF EXISTS form_submissions_partner_id_fkey;
ALTER TABLE form_submissions ADD CONSTRAINT form_submissions_partner_id_fkey
  FOREIGN KEY (partner_id) REFERENCES partners(id) ON DELETE CASCADE;

ALTER TABLE form_submissions DROP CONSTRAINT IF EXISTS form_submissions_form_id_fkey;
ALTER TABLE form_submissions ADD CONSTRAINT form_submissions_form_id_fkey
  FOREIGN KEY (form_id) REFERENCES forms(id) ON DELETE CASCADE;

DROP INDEX IF EXISTS uq_partners_email_active;
ALTER TABLE partners ADD CONSTRAINT partners_email_key UNIQUE (email);

DROP INDEX IF EXISTS idx_form_submissions_partner_active;
DROP INDEX IF EXISTS idx_form_submissions_active;
DROP INDEX IF EXISTS idx_form_templates_active;
DROP INDEX IF EXISTS idx_forms_active;
DROP INDEX IF EXISTS idx_partners_active;

ALTER TABLE form_submissions DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE form_templates DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE forms DROP COLUMN IF EXISTS deleted_at;
ALTER TABLE partners DROP COLUMN IF EXISTS deleted_at;
-- +goose StatementEnd
