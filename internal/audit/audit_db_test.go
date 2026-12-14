package audit

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"

	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestAuditChainIntegration(t *testing.T) {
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
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	org := mustAuditOrg(t, ctx, q)
	ownerRole := mustAuditRole(t, ctx, q, "owner")
	user := mustAuditUser(t, ctx, q, org.ID, ownerRole.ID)
	if _, err := q.CreateOrganizationMember(ctx, repo.CreateOrganizationMemberParams{
		OrganizationID: org.ID,
		UserID:         user.ID,
		RoleID:         ownerRole.ID,
	}); err != nil {
		t.Fatalf("membership: %v", err)
	}

	recorder := NewRecorder(logger, pool)
	recCtx := WithRecorder(ctx, recorder)
	recCtx = WithRequestMeta(recCtx, "203.0.113.7", "audit-test-agent")

	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `ALTER TABLE audit_events DISABLE TRIGGER trg_audit_events_append_only`)
		_, _ = pool.Exec(ctx, `DELETE FROM audit_events WHERE organization_id = $1`, org.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM audit_chain_heads WHERE organization_id = $1`, org.ID)
		_, _ = pool.Exec(ctx, `ALTER TABLE audit_events ENABLE TRIGGER trg_audit_events_append_only`)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, user.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, org.ID)
	})

	record := func(after map[string]any) {
		t.Helper()
		if err := recorder.recordStandalone(recCtx, Event{
			OrganizationID: org.ID,
			ActorID:        user.ID,
			Action:         "test.event",
			EntityType:     "test_entity",
			EntityID:       uuid.New(),
			After:          after,
		}); err != nil {
			t.Fatalf("record: %v", err)
		}
	}

	record(map[string]any{"step": 1})
	record(map[string]any{"step": 2, "password": "hunter2"})

	// Concurrent writers exercise the chain-head lock.
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := recorder.recordStandalone(recCtx, Event{
				OrganizationID: org.ID,
				ActorID:        user.ID,
				Action:         "test.concurrent",
				EntityType:     "test_entity",
				EntityID:       uuid.New(),
				After:          map[string]any{"worker": i},
			}); err != nil {
				t.Errorf("concurrent record: %v", err)
			}
		}(i)
	}
	wg.Wait()

	admin := NewAdminService(q)
	verified, err := admin.Verify(ctx, user.ID.String())
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if !verified.OK || verified.Checked != 7 {
		t.Fatalf("verify = %+v, want OK with 7 events", verified)
	}

	list, err := admin.List(ctx, user.ID.String(), ListFilter{Limit: 10})
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if list.Total != 7 {
		t.Fatalf("list total = %d, want 7", list.Total)
	}
	foundRedaction := false
	for _, event := range list.Events {
		raw := jsonString(event.After)
		if strings.Contains(raw, "hunter2") {
			t.Fatalf("password leaked into audit event: %s", raw)
		}
		if strings.Contains(raw, "[REDACTED]") {
			foundRedaction = true
		}
	}
	if !foundRedaction {
		t.Fatal("expected a redacted field in the audit list")
	}

	// Tampering with a stored event must break verification.
	if _, err := pool.Exec(ctx, `ALTER TABLE audit_events DISABLE TRIGGER trg_audit_events_append_only`); err != nil {
		t.Fatalf("disable trigger: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE audit_events SET action = 'tampered' WHERE organization_id = $1 AND chain_seq = 2`, org.ID); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	if _, err := pool.Exec(ctx, `ALTER TABLE audit_events ENABLE TRIGGER trg_audit_events_append_only`); err != nil {
		t.Fatalf("enable trigger: %v", err)
	}
	broken, err := admin.Verify(ctx, user.ID.String())
	if err != nil {
		t.Fatalf("verify after tamper: %v", err)
	}
	if broken.OK {
		t.Fatal("verification passed after tampering")
	}
}

func jsonString(value any) string {
	if value == nil {
		return ""
	}
	raw, _ := Redact(value)
	return string(raw)
}

func mustAuditOrg(t *testing.T, ctx context.Context, q *repo.Queries) repo.Organization {
	t.Helper()
	org, err := q.CreateOrganization(ctx, repo.CreateOrganizationParams{
		Name:      "audit-test-" + uuid.NewString()[:8],
		OwnerRole: "business_owner",
	})
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	return org
}

func mustAuditRole(t *testing.T, ctx context.Context, q *repo.Queries, name string) repo.Role {
	t.Helper()
	role, err := q.GetRoleByName(ctx, name)
	if err != nil {
		t.Fatalf("get role %s: %v", name, err)
	}
	return role
}

func mustAuditUser(t *testing.T, ctx context.Context, q *repo.Queries, orgID, roleID uuid.UUID) repo.User {
	t.Helper()
	id := uuid.NewString()
	user, err := q.CreateUser(ctx, repo.CreateUserParams{
		FirstName:      "Audit",
		LastName:       "Tester",
		Email:          "audit-" + id + "@example.invalid",
		Password:       "not-a-real-hash",
		Phone:          "+1" + id[:10],
		RoleID:         roleID,
		OrganizationID: pgtype.UUID{Bytes: orgID, Valid: true},
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return user
}
