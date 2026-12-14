package form_submissions

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"sync"
	"testing"

	"preuvio/internal/audit"
	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

type submissionTestEnv struct {
	ctx         context.Context
	pool        *pgxpool.Pool
	q           *repo.Queries
	svc         FormSubmissionService
	orgID       uuid.UUID
	formID      uuid.UUID
	partnerID   uuid.UUID
	assignment  repo.FormAssignment
	owner       repo.User
	member      repo.User
	partnerUser repo.User
}

// newSubmissionTestEnv builds one tenant with an active form, a field, an
// assignment and three users: owner, member, and the vendor's user.
func newSubmissionTestEnv(t *testing.T) *submissionTestEnv {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping database integration test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	q := repo.New(pool)
	recorder := audit.NewRecorder(slog.New(slog.NewTextHandler(io.Discard, nil)), pool)
	ctx = audit.WithRecorder(ctx, recorder)
	ctx = audit.WithRequestMeta(ctx, "203.0.113.9", "submission-test-agent")

	ownerRole := mustTestRole(t, ctx, q, "owner")
	memberRole := mustTestRole(t, ctx, q, "member")

	org, err := q.CreateOrganization(ctx, repo.CreateOrganizationParams{
		Name:      "submission-test-" + uuid.NewString()[:8],
		OwnerRole: "business_owner",
	})
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	owner := createTestUser(t, ctx, q, pgtype.UUID{Bytes: org.ID, Valid: true}, ownerRole.ID)
	member := createTestUser(t, ctx, q, pgtype.UUID{Bytes: org.ID, Valid: true}, memberRole.ID)
	createTestMembership(t, ctx, q, org.ID, owner.ID, ownerRole.ID)
	createTestMembership(t, ctx, q, org.ID, member.ID, memberRole.ID)

	partner, err := q.CreatePartners(ctx, repo.CreatePartnersParams{
		OrganizationID: org.ID,
		Name:           "vendor-" + uuid.NewString()[:8],
		Email:          "vendor-" + uuid.NewString()[:8] + "@example.invalid",
	})
	if err != nil {
		t.Fatalf("create partner: %v", err)
	}
	partnerUser := createTestUser(t, ctx, q, pgtype.UUID{}, memberRole.ID)
	partnerUser, err = q.UpdateUserPartner(ctx, repo.UpdateUserPartnerParams{
		ID:        partnerUser.ID,
		PartnerID: pgtype.UUID{Bytes: partner.ID, Valid: true},
	})
	if err != nil {
		t.Fatalf("link partner user: %v", err)
	}

	form, err := q.CreateForm(ctx, repo.CreateFormParams{
		OrganizationID: org.ID,
		Title:          "Security questionnaire",
		Status:         "active",
		AllowResubmit:  false,
	})
	if err != nil {
		t.Fatalf("create form: %v", err)
	}
	section, err := q.CreateFormSection(ctx, repo.CreateFormSectionParams{
		FormID: pgtype.UUID{Bytes: form.ID, Valid: true},
		Title:  "Access control",
	})
	if err != nil {
		t.Fatalf("create section: %v", err)
	}
	if _, err := q.CreateFormField(ctx, repo.CreateFormFieldParams{
		FormID:    pgtype.UUID{Bytes: form.ID, Valid: true},
		SectionID: section.ID,
		FieldType: "text",
		Label:     "MFA enforced?",
		Key:       "question_1",
	}); err != nil {
		t.Fatalf("create field: %v", err)
	}

	assignment, err := q.AssignFormToPartner(ctx, repo.AssignFormToPartnerParams{
		FormID:     form.ID,
		PartnerID:  partner.ID,
		AssignedBy: pgtype.UUID{Bytes: owner.ID, Valid: true},
	})
	if err != nil {
		t.Fatalf("assign form: %v", err)
	}

	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM form_submissions WHERE form_id = $1`, form.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM form_assignments WHERE form_id = $1`, form.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM forms WHERE id = $1`, form.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM partners WHERE id = $1`, partner.ID)
		_, _ = pool.Exec(ctx, `ALTER TABLE audit_events DISABLE TRIGGER trg_audit_events_append_only`)
		_, _ = pool.Exec(ctx, `DELETE FROM audit_events WHERE organization_id = $1`, org.ID)
		_, _ = pool.Exec(ctx, `DELETE FROM audit_chain_heads WHERE organization_id = $1`, org.ID)
		_, _ = pool.Exec(ctx, `ALTER TABLE audit_events ENABLE TRIGGER trg_audit_events_append_only`)
		_, _ = pool.Exec(ctx, `DELETE FROM users WHERE id = ANY($1)`,
			[]uuid.UUID{owner.ID, member.ID, partnerUser.ID})
		_, _ = pool.Exec(ctx, `DELETE FROM organizations WHERE id = $1`, org.ID)
	})

	return &submissionTestEnv{
		ctx:         ctx,
		pool:        pool,
		q:           q,
		svc:         NewServiceWithPool(pool, q),
		orgID:       org.ID,
		formID:      form.ID,
		partnerID:   partner.ID,
		assignment:  assignment,
		owner:       owner,
		member:      member,
		partnerUser: partnerUser,
	}
}

func (e *submissionTestEnv) submit(t *testing.T) repo.FormSubmission {
	t.Helper()
	res, err := e.svc.CreateSubmission(e.ctx, e.formID.String(), CreateFormSubmissionDto{
		Responses: map[string]interface{}{"question_1": "yes"},
	}, e.partnerUser.ID.String())
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	submission, err := e.q.GetFormSubmissionByID(e.ctx, uuid.MustParse(res.ID))
	if err != nil {
		t.Fatalf("reload submission: %v", err)
	}
	return submission
}

func TestSubmissionSubmitIsAtomicAndVersioned(t *testing.T) {
	env := newSubmissionTestEnv(t)

	first := env.submit(t)
	if first.Version != 1 || first.ParentSubmissionID.Valid {
		t.Fatalf("first submission version=%d parent=%v, want version 1 without parent", first.Version, first.ParentSubmissionID)
	}

	// Sequential duplicate is rejected while the assignment is submitted.
	if _, err := env.svc.CreateSubmission(env.ctx, env.formID.String(), CreateFormSubmissionDto{
		Responses: map[string]interface{}{"question_1": "again"},
	}, env.partnerUser.ID.String()); !errors.Is(err, ErrAlreadySubmitted) {
		t.Fatalf("duplicate submit got %v, want ErrAlreadySubmitted", err)
	}

	// Reopen the assignment, then race two submits: the row lock must let
	// exactly one through.
	if _, err := env.pool.Exec(env.ctx,
		`UPDATE form_assignments SET status = 'assigned', submitted_at = NULL WHERE id = $1`,
		env.assignment.ID); err != nil {
		t.Fatalf("reset assignment: %v", err)
	}

	var wg sync.WaitGroup
	results := make([]error, 2)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, results[i] = env.svc.CreateSubmission(env.ctx, env.formID.String(), CreateFormSubmissionDto{
				Responses: map[string]interface{}{"question_1": "race"},
			}, env.partnerUser.ID.String())
		}(i)
	}
	wg.Wait()

	successes, rejected := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, ErrAlreadySubmitted):
			rejected++
		default:
			t.Fatalf("unexpected race error: %v", err)
		}
	}
	if successes != 1 || rejected != 1 {
		t.Fatalf("got %d successes / %d rejected, want 1/1", successes, rejected)
	}

	// Revision loop: request changes, assignment reopens, next submit links.
	if _, err := env.svc.ReviewSubmission(env.ctx, first.ID.String(), ReviewFormSubmissionDto{Status: "in_review"}, env.owner.ID.String()); err != nil {
		t.Fatalf("start review: %v", err)
	}
	if _, err := env.svc.ReviewSubmission(env.ctx, first.ID.String(), ReviewFormSubmissionDto{Status: "revision_required"}, env.owner.ID.String()); err != nil {
		t.Fatalf("request revision: %v", err)
	}
	assignment, err := env.q.GetLiveAssignment(env.ctx, repo.GetLiveAssignmentParams{
		FormID:    env.formID,
		PartnerID: env.partnerID,
	})
	if err != nil || assignment.Status != "assigned" {
		t.Fatalf("assignment after revision: status=%v err=%v, want assigned", assignment.Status, err)
	}

	// The latest version is the race winner; the revision is the next version.
	latest, err := env.q.GetLatestSubmissionForPair(env.ctx, repo.GetLatestSubmissionForPairParams{
		FormID:    env.formID,
		PartnerID: env.partnerID,
	})
	if err != nil {
		t.Fatalf("latest submission: %v", err)
	}
	revised := env.submit(t)
	if revised.Version != latest.Version+1 || !revised.ParentSubmissionID.Valid || revised.ParentSubmissionID.Bytes != latest.ID {
		t.Fatalf("revision version=%d parent=%v, want version %d parent %s",
			revised.Version, revised.ParentSubmissionID, latest.Version+1, latest.ID)
	}

	// The whole flow emitted a valid audit chain.
	verified, err := audit.NewAdminService(env.q).Verify(env.ctx, env.owner.ID.String())
	if err != nil {
		t.Fatalf("verify audit chain: %v", err)
	}
	if !verified.OK || verified.Checked == 0 {
		t.Fatalf("audit chain = %+v, want OK with events", verified)
	}
}

func TestSubmissionSnapshotIsImmutable(t *testing.T) {
	env := newSubmissionTestEnv(t)
	submission := env.submit(t)

	if _, err := env.q.UpdateForm(env.ctx, repo.UpdateFormParams{
		ID:          env.formID,
		Title:       "Renamed after submit",
		Description: pgtype.Text{String: "changed", Valid: true},
		Status:      "active",
	}); err != nil {
		t.Fatalf("update form: %v", err)
	}

	reloaded, err := env.q.GetFormSubmissionByID(env.ctx, submission.ID)
	if err != nil {
		t.Fatalf("reload submission: %v", err)
	}
	var snap formSnapshot
	if err := json.Unmarshal(reloaded.FormSnapshot, &snap); err != nil {
		t.Fatalf("snapshot is not valid JSON: %v", err)
	}
	if snap.Form.Title != "Security questionnaire" {
		t.Fatalf("snapshot title = %q, want the title at submit time", snap.Form.Title)
	}
	if len(snap.Sections) != 1 || len(snap.Sections[0].Fields) != 1 || snap.Sections[0].Fields[0].Key != "question_1" {
		t.Fatalf("snapshot did not capture the form definition: %+v", snap.Sections)
	}
}

func TestReviewStateMachineAndPermissions(t *testing.T) {
	env := newSubmissionTestEnv(t)
	submission := env.submit(t)

	if _, err := env.svc.ReviewSubmission(env.ctx, submission.ID.String(), ReviewFormSubmissionDto{Status: "in_review"}, env.member.ID.String()); !errors.Is(err, ErrReviewForbidden) {
		t.Fatalf("member review got %v, want ErrReviewForbidden", err)
	}
	if _, err := env.svc.ReviewSubmission(env.ctx, submission.ID.String(), ReviewFormSubmissionDto{Status: "approved"}, env.owner.ID.String()); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("pending -> approved got %v, want ErrInvalidTransition", err)
	}
	if _, err := env.svc.ReviewSubmission(env.ctx, submission.ID.String(), ReviewFormSubmissionDto{Status: "in_review"}, env.owner.ID.String()); err != nil {
		t.Fatalf("pending -> in_review: %v", err)
	}
	if _, err := env.svc.ReviewSubmission(env.ctx, submission.ID.String(), ReviewFormSubmissionDto{Status: "approved"}, env.owner.ID.String()); err != nil {
		t.Fatalf("in_review -> approved: %v", err)
	}
	if _, err := env.svc.ReviewSubmission(env.ctx, submission.ID.String(), ReviewFormSubmissionDto{Status: "rejected"}, env.owner.ID.String()); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("re-review of terminal state got %v, want ErrInvalidTransition", err)
	}
	if _, err := env.svc.ReopenSubmission(env.ctx, submission.ID.String(), env.owner.ID.String()); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if _, err := env.svc.ReviewSubmission(env.ctx, submission.ID.String(), ReviewFormSubmissionDto{Status: "rejected"}, env.owner.ID.String()); err != nil {
		t.Fatalf("review after reopen: %v", err)
	}
}

func TestReviewComments(t *testing.T) {
	env := newSubmissionTestEnv(t)
	submission := env.submit(t)

	internal, err := env.svc.CreateComment(env.ctx, submission.ID.String(), CreateReviewCommentDto{
		FieldKey:   "question_1",
		Body:       "Please attach evidence",
		IsInternal: true,
	}, env.owner.ID.String())
	if err != nil {
		t.Fatalf("create internal comment: %v", err)
	}
	if _, err := env.svc.CreateComment(env.ctx, submission.ID.String(), CreateReviewCommentDto{
		Body: "member note",
	}, env.member.ID.String()); !errors.Is(err, ErrReviewForbidden) {
		t.Fatalf("member comment got %v, want ErrReviewForbidden", err)
	}
	if _, err := env.svc.CreateComment(env.ctx, submission.ID.String(), CreateReviewCommentDto{
		FieldKey: "no_such_key",
		Body:     "bad key",
	}, env.owner.ID.String()); !errors.Is(err, ErrCommentFieldNotFound) {
		t.Fatalf("unknown field got %v, want ErrCommentFieldNotFound", err)
	}
	if _, err := env.svc.CreateComment(env.ctx, submission.ID.String(), CreateReviewCommentDto{
		Body: "Shared feedback",
	}, env.owner.ID.String()); err != nil {
		t.Fatalf("create shared comment: %v", err)
	}

	vendorView, err := env.svc.ListComments(env.ctx, submission.ID.String(), env.partnerUser.ID.String())
	if err != nil {
		t.Fatalf("vendor list comments: %v", err)
	}
	for _, c := range vendorView {
		if c.IsInternal {
			t.Fatal("vendor must not see internal comments")
		}
	}
	ownerView, err := env.svc.ListComments(env.ctx, submission.ID.String(), env.owner.ID.String())
	if err != nil {
		t.Fatalf("owner list comments: %v", err)
	}
	if len(ownerView) != 2 || len(vendorView) != 1 {
		t.Fatalf("owner sees %d comments, vendor sees %d; want 2 and 1", len(ownerView), len(vendorView))
	}

	if err := env.svc.DeleteComment(env.ctx, submission.ID.String(), internal.ID, env.member.ID.String()); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("non-author member delete got %v, want ErrAccessDenied", err)
	}
	if err := env.svc.DeleteComment(env.ctx, submission.ID.String(), internal.ID, env.owner.ID.String()); err != nil {
		t.Fatalf("author delete: %v", err)
	}
}

func mustTestRole(t *testing.T, ctx context.Context, q *repo.Queries, name string) repo.Role {
	t.Helper()
	role, err := q.GetRoleByName(ctx, name)
	if err != nil {
		t.Fatalf("get role %s: %v", name, err)
	}
	return role
}

func createTestUser(t *testing.T, ctx context.Context, q *repo.Queries, orgID pgtype.UUID, roleID uuid.UUID) repo.User {
	t.Helper()
	id := uuid.NewString()
	user, err := q.CreateUser(ctx, repo.CreateUserParams{
		FirstName:      "Test",
		LastName:       "User",
		Email:          "submission-" + id + "@example.invalid",
		Password:       "not-a-real-hash",
		Phone:          "+1" + id[:10],
		RoleID:         roleID,
		OrganizationID: orgID,
	})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}
	return user
}

func createTestMembership(t *testing.T, ctx context.Context, q *repo.Queries, orgID, userID, roleID uuid.UUID) {
	t.Helper()
	if _, err := q.CreateOrganizationMember(ctx, repo.CreateOrganizationMemberParams{
		OrganizationID: orgID,
		UserID:         userID,
		RoleID:         roleID,
	}); err != nil {
		t.Fatalf("create membership: %v", err)
	}
}
