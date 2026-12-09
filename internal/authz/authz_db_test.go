package authz

import (
	"context"
	"errors"
	"os"
	"testing"

	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestTenancyIsolation exercises the membership-based authorization against a
// real PostgreSQL database. It is skipped unless TEST_DATABASE_URL is set:
//
//	TEST_DATABASE_URL="$DATABASE_URL" go test ./internal/authz -run Tenancy
func TestTenancyIsolation(t *testing.T) {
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

	orgAID := mustOrg(t, ctx, pool, q, "authz-test-a")
	orgBID := mustOrg(t, ctx, pool, q, "authz-test-b")

	adminRole := mustRole(t, ctx, q, "admin")
	memberRole := mustRole(t, ctx, q, "member")
	ownerRole := mustRole(t, ctx, q, "owner")

	ownerUser := mustUser(t, ctx, q, orgAID, ownerRole)
	adminUser := mustUser(t, ctx, q, orgAID, adminRole)
	memberUser := mustUser(t, ctx, q, orgAID, memberRole)
	outsiderUser := mustUser(t, ctx, q, orgBID, memberRole)

	// Cleanup: users first (memberships cascade), then orgs (custom roles cascade).
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1)`,
			[]uuid.UUID{ownerUser.ID, adminUser.ID, memberUser.ID, outsiderUser.ID})
		_, _ = pool.Exec(ctx, `DELETE FROM organizations WHERE id = ANY($1)`,
			[]uuid.UUID{orgAID, orgBID})
	})

	if err := createMembership(ctx, q, orgAID, ownerUser.ID, ownerRole.ID); err != nil {
		t.Fatalf("membership owner: %v", err)
	}
	if err := createMembership(ctx, q, orgAID, adminUser.ID, adminRole.ID); err != nil {
		t.Fatalf("membership admin: %v", err)
	}
	if err := createMembership(ctx, q, orgAID, memberUser.ID, memberRole.ID); err != nil {
		t.Fatalf("membership member: %v", err)
	}
	if err := createMembership(ctx, q, orgBID, outsiderUser.ID, memberRole.ID); err != nil {
		t.Fatalf("membership outsider: %v", err)
	}

	t.Run("membership resolves the right org", func(t *testing.T) {
		m, err := GetMembership(ctx, q, adminUser.ID.String())
		if err != nil {
			t.Fatalf("GetMembership: %v", err)
		}
		if m.OrganizationID != orgAID || m.RoleName != "admin" {
			t.Fatalf("got org=%s role=%s", m.OrganizationID, m.RoleName)
		}
	})

	t.Run("non-member is rejected", func(t *testing.T) {
		if _, err := GetMembership(ctx, q, uuid.NewString()); !errors.Is(err, ErrNotMember) {
			t.Fatalf("got %v, want ErrNotMember", err)
		}
	})

	t.Run("admin passes, member fails, outsider fails", func(t *testing.T) {
		if _, err := RequireAdmin(ctx, q, adminUser.ID.String()); err != nil {
			t.Fatalf("admin should pass: %v", err)
		}
		if _, err := RequireAdmin(ctx, q, memberUser.ID.String()); !errors.Is(err, ErrAdminRequired) {
			t.Fatalf("member got %v, want ErrAdminRequired", err)
		}
		// The outsider is a valid member of org B, just not an admin anywhere.
		if _, err := RequireAdmin(ctx, q, outsiderUser.ID.String()); !errors.Is(err, ErrAdminRequired) {
			t.Fatalf("outsider got %v, want ErrAdminRequired", err)
		}
	})

	t.Run("org-scoped owner check cannot act on another org", func(t *testing.T) {
		if _, err := RequireOrgOwner(ctx, q, ownerUser.ID.String(), orgAID); err != nil {
			t.Fatalf("owner of org A should pass on org A: %v", err)
		}
		if _, err := RequireOrgOwner(ctx, q, ownerUser.ID.String(), orgBID); !errors.Is(err, ErrNotMember) {
			t.Fatalf("owner of org A acting on org B got %v, want ErrNotMember", err)
		}
		if _, err := RequireOrgOwner(ctx, q, adminUser.ID.String(), orgAID); !errors.Is(err, ErrOwnerRequired) {
			t.Fatalf("admin got %v, want ErrOwnerRequired", err)
		}
	})

	t.Run("same-org check blocks cross-tenant access", func(t *testing.T) {
		if _, err := SameOrg(ctx, q, adminUser.ID.String(), memberUser.ID.String()); err != nil {
			t.Fatalf("same-org users should pass: %v", err)
		}
		if _, err := SameOrg(ctx, q, adminUser.ID.String(), outsiderUser.ID.String()); !errors.Is(err, ErrNotMember) {
			t.Fatalf("cross-org got %v, want ErrNotMember", err)
		}
	})

	t.Run("org member cannot act on another org", func(t *testing.T) {
		if _, err := RequireOrgMember(ctx, q, adminUser.ID.String(), orgBID); !errors.Is(err, ErrNotMember) {
			t.Fatalf("got %v, want ErrNotMember", err)
		}
	})

	t.Run("roles are tenant-bound", func(t *testing.T) {
		custom, err := q.CreateRole(ctx, repo.CreateRoleParams{
			Name:           "auditor-" + uuid.NewString()[:8],
			OrganizationID: pgtype.UUID{Bytes: orgBID, Valid: true},
		})
		if err != nil {
			t.Fatalf("create custom role: %v", err)
		}
		if _, err := ResolveAssignableRole(ctx, q, custom.ID, orgAID); !errors.Is(err, ErrInvalidRole) {
			t.Fatalf("foreign role got %v, want ErrInvalidRole", err)
		}
		if _, err := ResolveAssignableRole(ctx, q, custom.ID, orgBID); err != nil {
			t.Fatalf("own role should resolve: %v", err)
		}
	})

	t.Run("templates are tenant-bound", func(t *testing.T) {
		orgTemplate, err := q.CreateFormTemplate(ctx, repo.CreateFormTemplateParams{
			Title:          "authz-test-template",
			OrganizationID: pgtype.UUID{Bytes: orgBID, Valid: true},
		})
		if err != nil {
			t.Fatalf("create org template: %v", err)
		}
		globalTemplate, err := q.CreateFormTemplate(ctx, repo.CreateFormTemplateParams{
			Title: "authz-test-global-template",
		})
		if err != nil {
			t.Fatalf("create global template: %v", err)
		}
		t.Cleanup(func() {
			_, _ = pool.Exec(ctx, `DELETE FROM form_templates WHERE id = ANY($1)`,
				[]uuid.UUID{orgTemplate.ID, globalTemplate.ID})
		})

		if CanViewTemplate(ctx, q, adminUser.ID.String(), orgTemplate) {
			t.Fatal("org A admin must not view org B's template")
		}
		if !CanViewTemplate(ctx, q, outsiderUser.ID.String(), orgTemplate) {
			t.Fatal("org B member should view org B's template")
		}
		if !CanViewTemplate(ctx, q, adminUser.ID.String(), globalTemplate) {
			t.Fatal("platform templates should be visible to authenticated users")
		}
		if err := RequireManageTemplate(ctx, q, adminUser.ID.String(), orgTemplate); !errors.Is(err, ErrNotMember) {
			t.Fatalf("cross-tenant manage got %v, want ErrNotMember", err)
		}
		if err := RequireManageTemplate(ctx, q, outsiderUser.ID.String(), orgTemplate); !errors.Is(err, ErrAdminRequired) {
			t.Fatalf("non-admin manage got %v, want ErrAdminRequired", err)
		}
		if err := RequireManageTemplate(ctx, q, ownerUser.ID.String(), globalTemplate); !errors.Is(err, ErrAdminRequired) {
			t.Fatalf("platform template manage got %v, want ErrAdminRequired", err)
		}
	})

	_ = memberUser
}

func mustOrg(t *testing.T, ctx context.Context, pool *pgxpool.Pool, q *repo.Queries, prefix string) uuid.UUID {
	t.Helper()
	org, err := q.CreateOrganization(ctx, repo.CreateOrganizationParams{
		Name:      prefix + "-" + uuid.NewString()[:8],
		OwnerRole: "business_owner",
	})
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, org.ID)
	})
	return org.ID
}

func mustRole(t *testing.T, ctx context.Context, q *repo.Queries, name string) repo.Role {
	t.Helper()
	role, err := q.GetRoleByName(ctx, name)
	if err != nil {
		t.Fatalf("get role %s: %v", name, err)
	}
	return role
}

func mustUser(t *testing.T, ctx context.Context, q *repo.Queries, orgID uuid.UUID, role repo.Role) repo.User {
	t.Helper()
	id := uuid.NewString()
	user, err := q.CreateUser(ctx, repo.CreateUserParams{
		FirstName:      "Test",
		LastName:       "User",
		Email:          "authz-" + id + "@example.invalid",
		Password:       "not-a-real-hash",
		Phone:          "+1" + id[:10],
		RoleID:         role.ID,
		OrganizationID: pgtype.UUID{Bytes: orgID, Valid: true},
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return user
}

func createMembership(ctx context.Context, q *repo.Queries, orgID, userID, roleID uuid.UUID) error {
	_, err := q.CreateOrganizationMember(ctx, repo.CreateOrganizationMemberParams{
		OrganizationID: orgID,
		UserID:         userID,
		RoleID:         roleID,
	})
	return err
}
