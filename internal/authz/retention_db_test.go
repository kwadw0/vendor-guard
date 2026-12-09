package authz

import (
	"context"
	"errors"
	"os"
	"testing"

	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestRetentionAndTenantScope covers Module 2 against a real database:
// soft delete hides tenant records without destroying compliance history,
// hard deletes of referenced records are rejected, and role/template reads
// are org-scoped in SQL. Skipped unless TEST_DATABASE_URL is set.
func TestRetentionAndTenantScope(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping database integration test")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer pool.Close()
	q := repo.New(pool)

	orgAID := mustOrg(t, ctx, pool, q, "retention-test-a")
	orgBID := mustOrg(t, ctx, pool, q, "retention-test-b")

	partnerA := mustPartner(t, ctx, pool, orgAID)
	partnerB := mustPartner(t, ctx, pool, orgBID)
	formA := mustForm(t, ctx, pool, orgAID)
	submissionA := mustSubmission(t, ctx, pool, formA, partnerA)

	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM form_submissions WHERE form_id = $1 OR partner_id = ANY($2)`,
			formA, []uuid.UUID{partnerA, partnerB})
		_, _ = pool.Exec(ctx, `DELETE FROM form_assignments WHERE form_id = $1 OR partner_id = ANY($2)`,
			formA, []uuid.UUID{partnerA, partnerB})
		_, _ = pool.Exec(ctx, `DELETE FROM forms WHERE id = $1`, formA)
		_, _ = pool.Exec(ctx, `DELETE FROM partners WHERE id = ANY($1)`, []uuid.UUID{partnerA, partnerB})
	})

	t.Run("soft-deleted vendor is hidden but history survives", func(t *testing.T) {
		if err := q.DeletePartner(ctx, partnerA); err != nil {
			t.Fatalf("soft delete partner: %v", err)
		}
		if _, err := q.GetPartnerById(ctx, partnerA); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("deleted partner still readable: %v", err)
		}
		partners, err := q.GetPartnersByOrg(ctx, orgAID)
		if err != nil {
			t.Fatalf("list partners: %v", err)
		}
		for _, p := range partners {
			if p.ID == partnerA {
				t.Fatal("deleted partner still listed for its org")
			}
		}
		if _, err := q.GetPartnerById(ctx, partnerB); err != nil {
			t.Fatalf("soft delete leaked into another org: %v", err)
		}
		if _, err := q.GetFormSubmissionByID(ctx, submissionA); err != nil {
			t.Fatalf("submission history was lost: %v", err)
		}
		var email string
		if err := pool.QueryRow(ctx, `SELECT email FROM partners WHERE id = $1`, partnerA).Scan(&email); err != nil {
			t.Fatalf("read partner email: %v", err)
		}
		replacement := mustPartnerWithEmail(t, ctx, pool, orgAID, email)
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, `DELETE FROM partners WHERE id = $1`, replacement)
		})
		if _, err := pool.Exec(ctx, `DELETE FROM partners WHERE id = $1`, partnerA); err == nil {
			t.Fatal("hard delete of a partner with submissions should be rejected")
		}
	})

	t.Run("soft-deleted form keeps its submissions", func(t *testing.T) {
		if err := q.DeleteForm(ctx, formA); err != nil {
			t.Fatalf("soft delete form: %v", err)
		}
		if _, err := q.GetFormByID(ctx, formA); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("deleted form still readable: %v", err)
		}
		if _, err := q.GetFormSubmissionByID(ctx, submissionA); err != nil {
			t.Fatalf("submission history was lost with the form: %v", err)
		}
		if _, err := pool.Exec(ctx, `DELETE FROM forms WHERE id = $1`, formA); err == nil {
			t.Fatal("hard delete of a form with submissions should be rejected")
		}
	})

	t.Run("roles are org-scoped in SQL", func(t *testing.T) {
		custom, err := q.CreateRole(ctx, repo.CreateRoleParams{
			Name:           "retention-role-" + uuid.NewString()[:8],
			OrganizationID: pgtype.UUID{Bytes: orgBID, Valid: true},
		})
		if err != nil {
			t.Fatalf("create role: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, `DELETE FROM roles WHERE id = $1`, custom.ID)
		})

		if _, err := q.GetRoleByID(ctx, repo.GetRoleByIDParams{
			ID:             custom.ID,
			OrganizationID: orgAID,
		}); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("cross-org role read got %v, want ErrNoRows", err)
		}
		if _, err := q.GetRoleByID(ctx, repo.GetRoleByIDParams{
			ID:             custom.ID,
			OrganizationID: orgBID,
		}); err != nil {
			t.Fatalf("own role should be readable: %v", err)
		}
		if _, err := q.DeleteRole(ctx, repo.DeleteRoleParams{
			ID:             custom.ID,
			OrganizationID: pgtype.UUID{Bytes: orgAID, Valid: true},
		}); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("cross-org role delete got %v, want ErrNoRows", err)
		}
	})

	t.Run("templates are org-scoped in SQL", func(t *testing.T) {
		template, err := q.CreateFormTemplate(ctx, repo.CreateFormTemplateParams{
			Title:          "retention-template",
			OrganizationID: pgtype.UUID{Bytes: orgBID, Valid: true},
		})
		if err != nil {
			t.Fatalf("create template: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, `DELETE FROM form_templates WHERE id = $1`, template.ID)
		})

		if _, err := q.GetFormTemplateByID(ctx, repo.GetFormTemplateByIDParams{
			ID:             template.ID,
			OrganizationID: pgtype.UUID{Bytes: orgAID, Valid: true},
		}); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("cross-org template read got %v, want ErrNoRows", err)
		}
		if _, err := q.GetFormTemplateByID(ctx, repo.GetFormTemplateByIDParams{
			ID:             template.ID,
			OrganizationID: pgtype.UUID{Bytes: orgBID, Valid: true},
		}); err != nil {
			t.Fatalf("own template should be readable: %v", err)
		}
		if err := q.DeleteFormTemplate(ctx, repo.DeleteFormTemplateParams{
			ID:             template.ID,
			OrganizationID: pgtype.UUID{Bytes: orgAID, Valid: true},
		}); err != nil {
			t.Fatalf("cross-org delete should be a no-op, got %v", err)
		}
		if _, err := q.GetFormTemplateByID(ctx, repo.GetFormTemplateByIDParams{
			ID:             template.ID,
			OrganizationID: pgtype.UUID{Bytes: orgBID, Valid: true},
		}); err != nil {
			t.Fatalf("cross-org delete removed the template: %v", err)
		}
	})
}

func mustPartner(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orgID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	return mustPartnerWithEmail(t, ctx, pool, orgID, "retention-"+id.String()+"@example.invalid")
}

func mustPartnerWithEmail(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orgID uuid.UUID, email string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := pool.Exec(ctx, `
		INSERT INTO partners (id, organization_id, name, email)
		VALUES ($1, $2, $3, $4)`,
		id, orgID, "retention-partner-"+id.String()[:8], email)
	if err != nil {
		t.Fatalf("create partner: %v", err)
	}
	return id
}

func mustForm(t *testing.T, ctx context.Context, pool *pgxpool.Pool, orgID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := pool.Exec(ctx, `
		INSERT INTO forms (id, organization_id, title, status)
		VALUES ($1, $2, $3, 'draft')`,
		id, orgID, "retention-form-"+id.String()[:8])
	if err != nil {
		t.Fatalf("create form: %v", err)
	}
	return id
}

func mustSubmission(t *testing.T, ctx context.Context, pool *pgxpool.Pool, formID, partnerID uuid.UUID) uuid.UUID {
	t.Helper()
	id := uuid.New()
	_, err := pool.Exec(ctx, `
		INSERT INTO form_submissions (id, form_id, partner_id, status, responses, submitted_at)
		VALUES ($1, $2, $3, 'pending', '{}', now())`,
		id, formID, partnerID)
	if err != nil {
		t.Fatalf("create submission: %v", err)
	}
	return id
}
