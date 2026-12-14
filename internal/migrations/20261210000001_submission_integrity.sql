-- +goose Up
-- +goose StatementBegin

-- ============================================================
-- MODULE 3: submission & review integrity
--
-- 1. Submissions form an immutable version chain per (form, partner):
--    parent_submission_id links a resubmission to the one it revises,
--    version orders the chain, form_snapshot preserves the form
--    definition the answers were given against.
-- 2. review_comments records review feedback, either submission-level
--    (field_key IS NULL) or attached to one answer (field_key = answers key).
-- ============================================================

ALTER TABLE form_submissions
  ADD COLUMN parent_submission_id UUID REFERENCES form_submissions(id);
ALTER TABLE form_submissions
  ADD COLUMN version INT NOT NULL DEFAULT 1;
ALTER TABLE form_submissions
  ADD COLUMN form_snapshot JSONB;

-- Backfill the existing history: oldest submission per pair is version 1,
-- each later one points at its predecessor.
WITH ranked AS (
  SELECT id,
         LAG(id) OVER (
           PARTITION BY form_id, partner_id
           ORDER BY created_at, id
         ) AS parent_id,
         ROW_NUMBER() OVER (
           PARTITION BY form_id, partner_id
           ORDER BY created_at, id
         ) AS version
  FROM form_submissions
)
UPDATE form_submissions fs
SET version = r.version,
    parent_submission_id = r.parent_id
FROM ranked r
WHERE fs.id = r.id;

-- Safety net for concurrent submits: the assignment lock should already
-- serialize them, the unique index makes a duplicate impossible.
CREATE UNIQUE INDEX uq_form_submissions_version
  ON form_submissions(form_id, partner_id, version);
CREATE INDEX idx_form_submissions_parent
  ON form_submissions(parent_submission_id);

CREATE TABLE review_comments (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  submission_id UUID NOT NULL REFERENCES form_submissions(id) ON DELETE CASCADE,
  field_key     VARCHAR(100),
  author_id     UUID NOT NULL REFERENCES users(id),
  body          TEXT NOT NULL,
  is_internal   BOOLEAN NOT NULL DEFAULT false,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_review_comments_submission ON review_comments(submission_id);
CREATE INDEX idx_review_comments_author ON review_comments(author_id);

CREATE TRIGGER trg_review_comments_updated_at
  BEFORE UPDATE ON review_comments
  FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER IF EXISTS trg_review_comments_updated_at ON review_comments;
DROP TABLE IF EXISTS review_comments;

DROP INDEX IF EXISTS idx_form_submissions_parent;
DROP INDEX IF EXISTS uq_form_submissions_version;

ALTER TABLE form_submissions DROP COLUMN IF EXISTS form_snapshot;
ALTER TABLE form_submissions DROP COLUMN IF EXISTS version;
ALTER TABLE form_submissions DROP COLUMN IF EXISTS parent_submission_id;
-- +goose StatementEnd
