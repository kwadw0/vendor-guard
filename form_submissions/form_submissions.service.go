package form_submissions

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"preuvio/internal/audit"
	"preuvio/internal/authz"
	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var ErrSubmissionNotFound = errors.New("submission not found")
var ErrAccessDenied = errors.New("access denied")
var ErrAssignmentRequired = errors.New("no live assignment for this form and partner")
var ErrAlreadySubmitted = errors.New("assignment already submitted and form disallows resubmission")
var ErrFormNotActive = errors.New("form is not active")
var ErrPartnerInactive = errors.New("partner is not active")
var ErrInvalidTransition = errors.New("invalid review state transition")
var ErrReviewForbidden = errors.New("reviewer permission required")
var ErrCommentNotFound = errors.New("review comment not found")
var ErrCommentFieldNotFound = errors.New("field not found in submission snapshot")
var ErrPoolRequired = errors.New("database pool required")

type FormSubmissionService interface {
	CreateSubmission(ctx context.Context, formID string, dto CreateFormSubmissionDto, userID string) (FormSubmissionResponse, error)
	GetSubmissionByID(ctx context.Context, id string, userID string) (FormSubmissionResponse, error)
	GetSubmissionEnrichedByID(ctx context.Context, id string, userID string) (EnrichedSubmissionResponse, error)
	GetSubmissionsByFormID(ctx context.Context, formID string, userID string) ([]FormSubmissionResponse, error)
	GetSubmissionsByPartnerID(ctx context.Context, partnerID string, userID string) ([]FormSubmissionResponse, error)
	ListSubmissions(ctx context.Context, userID string, q SubmissionListQuery) (PaginatedSubmissionsResponse, error)
	ReviewSubmission(ctx context.Context, id string, dto ReviewFormSubmissionDto, userID string) (FormSubmissionResponse, error)
	ReopenSubmission(ctx context.Context, id string, userID string) (FormSubmissionResponse, error)
	CreateComment(ctx context.Context, submissionID string, dto CreateReviewCommentDto, userID string) (ReviewCommentResponse, error)
	ListComments(ctx context.Context, submissionID string, userID string) ([]ReviewCommentResponse, error)
	DeleteComment(ctx context.Context, submissionID string, commentID string, userID string) error
}

type formSubmissionService struct {
	repo *repo.Queries
	pool *pgxpool.Pool
}

func NewService(queries *repo.Queries) FormSubmissionService {
	return &formSubmissionService{repo: queries}
}

func NewServiceWithPool(pool *pgxpool.Pool, queries *repo.Queries) FormSubmissionService {
	return &formSubmissionService{repo: queries, pool: pool}
}

func (s *formSubmissionService) CreateSubmission(ctx context.Context, formID string, dto CreateFormSubmissionDto, userID string) (FormSubmissionResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return FormSubmissionResponse{}, err
	}

	formUUID, err := uuid.Parse(formID)
	if err != nil {
		return FormSubmissionResponse{}, err
	}
	if s.pool == nil {
		return FormSubmissionResponse{}, ErrPoolRequired
	}

	// One transaction: lock the assignment, validate, insert the submission,
	// flip the assignment. A crash can no longer leave the two out of sync.
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return FormSubmissionResponse{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.repo.WithTx(tx)

	partner, err := qtx.GetPartnerByUserID(ctx, userUUID)
	if err != nil {
		return FormSubmissionResponse{}, ErrAccessDenied
	}

	form, err := qtx.GetFormByID(ctx, formUUID)
	if err != nil {
		return FormSubmissionResponse{}, ErrSubmissionNotFound
	}
	if form.OrganizationID != partner.OrganizationID {
		return FormSubmissionResponse{}, ErrAccessDenied
	}
	if form.Status != "active" {
		return FormSubmissionResponse{}, ErrFormNotActive
	}
	if partner.Status.Valid {
		switch string(partner.Status.PartnerStatus) {
		case "inactive", "suspended":
			return FormSubmissionResponse{}, ErrPartnerInactive
		}
	}

	// The assignment is the permission slip and the lock that serializes
	// concurrent submits for the same form/partner pair.
	assignment, err := qtx.GetLiveAssignmentForUpdate(ctx, repo.GetLiveAssignmentForUpdateParams{
		FormID:    formUUID,
		PartnerID: partner.ID,
	})
	if err != nil {
		return FormSubmissionResponse{}, ErrAssignmentRequired
	}
	if assignment.Status == "submitted" && !form.AllowResubmit {
		return FormSubmissionResponse{}, ErrAlreadySubmitted
	}

	// Content validation: answers must match the form definition
	// (known keys, required present, values shaped per field type,
	// select-family values within configured options).
	fields, err := qtx.GetFormFieldsByFormID(ctx, pgtype.UUID{Bytes: formUUID, Valid: true})
	if err != nil {
		return FormSubmissionResponse{}, err
	}
	if verrs := validateResponses(fields, dto.Responses); len(verrs) > 0 {
		return FormSubmissionResponse{}, verrs
	}

	responsesJSON, err := json.Marshal(dto.Responses)
	if err != nil {
		return FormSubmissionResponse{}, err
	}
	snapshotJSON, err := buildFormSnapshot(ctx, qtx, form)
	if err != nil {
		return FormSubmissionResponse{}, err
	}

	// Version chain: a resubmission links to the submission it revises.
	version := int32(1)
	var parentID pgtype.UUID
	latest, err := qtx.GetLatestSubmissionForPair(ctx, repo.GetLatestSubmissionForPairParams{
		FormID:    formUUID,
		PartnerID: partner.ID,
	})
	switch {
	case err == nil:
		version = latest.Version + 1
		parentID = pgtype.UUID{Bytes: latest.ID, Valid: true}
	case errors.Is(err, pgx.ErrNoRows):
	default:
		return FormSubmissionResponse{}, err
	}

	now := time.Now()
	submission, err := qtx.CreateFormSubmission(ctx, repo.CreateFormSubmissionParams{
		FormID:    formUUID,
		PartnerID: partner.ID,
		SubmittedBy: pgtype.UUID{
			Bytes: userUUID,
			Valid: true,
		},
		Status:    "pending",
		Responses: responsesJSON,
		SubmittedAt: pgtype.Timestamptz{
			Time:  now,
			Valid: true,
		},
		ParentSubmissionID: parentID,
		Version:            version,
		FormSnapshot:       snapshotJSON,
	})
	if err != nil {
		return FormSubmissionResponse{}, err
	}

	if _, err := qtx.UpdateAssignmentStatus(ctx, repo.UpdateAssignmentStatusParams{
		ID:          assignment.ID,
		Status:      "submitted",
		SubmittedAt: pgtype.Timestamptz{Time: now, Valid: true},
	}); err != nil {
		return FormSubmissionResponse{}, err
	}
	if err := audit.Record(ctx, qtx, audit.Event{
		OrganizationID: form.OrganizationID,
		ActorID:        userUUID,
		Action:         "submission.created",
		EntityType:     "submission",
		EntityID:       submission.ID,
		After: map[string]any{
			"form_id":    formUUID,
			"partner_id": partner.ID,
			"status":     submission.Status,
			"version":    version,
		},
	}); err != nil {
		return FormSubmissionResponse{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return FormSubmissionResponse{}, err
	}
	return mapSubmissionToResponse(submission), nil
}

func (s *formSubmissionService) GetSubmissionByID(ctx context.Context, id string, userID string) (FormSubmissionResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return FormSubmissionResponse{}, err
	}

	submissionUUID, err := uuid.Parse(id)
	if err != nil {
		return FormSubmissionResponse{}, err
	}

	submission, err := s.repo.GetFormSubmissionByID(ctx, submissionUUID)
	if err != nil {
		return FormSubmissionResponse{}, ErrSubmissionNotFound
	}

	org, orgErr := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if orgErr == nil {
		form, err := s.repo.GetFormByIDIncludingDeleted(ctx, submission.FormID)
		if err != nil || form.OrganizationID != org.ID {
			return FormSubmissionResponse{}, ErrAccessDenied
		}
		return mapSubmissionToResponse(submission), nil
	}

	partner, pErr := s.repo.GetPartnerByUserID(ctx, userUUID)
	if pErr == nil && submission.PartnerID == partner.ID {
		return mapSubmissionToResponse(submission), nil
	}

	return FormSubmissionResponse{}, ErrAccessDenied
}

func (s *formSubmissionService) GetSubmissionEnrichedByID(ctx context.Context, id string, userID string) (EnrichedSubmissionResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return EnrichedSubmissionResponse{}, err
	}
	submissionUUID, err := uuid.Parse(id)
	if err != nil {
		return EnrichedSubmissionResponse{}, err
	}
	// Verify access via same logic as GetSubmissionByID but use enriched row
	row, err := s.repo.GetSubmissionEnrichedByID(ctx, submissionUUID)
	if err != nil {
		return EnrichedSubmissionResponse{}, ErrSubmissionNotFound
	}
	// Access check
	org, orgErr := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if orgErr == nil {
		// org member: verify submission belongs to org via form org
		form, err := s.repo.GetFormByIDIncludingDeleted(ctx, row.FormID)
		if err != nil || form.OrganizationID != org.ID {
			return EnrichedSubmissionResponse{}, ErrAccessDenied
		}
		return mapEnrichedRowToResponse(row), nil
	}
	partner, pErr := s.repo.GetPartnerByUserID(ctx, userUUID)
	if pErr == nil && row.PartnerID == partner.ID {
		return mapEnrichedRowToResponse(row), nil
	}
	return EnrichedSubmissionResponse{}, ErrAccessDenied
}

func (s *formSubmissionService) GetSubmissionsByFormID(ctx context.Context, formID string, userID string) ([]FormSubmissionResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return nil, err
	}

	formUUID, err := uuid.Parse(formID)
	if err != nil {
		return nil, err
	}

	org, err := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if err != nil {
		return nil, ErrAccessDenied
	}

	form, err := s.repo.GetFormByIDIncludingDeleted(ctx, formUUID)
	if err != nil || form.OrganizationID != org.ID {
		return nil, ErrAccessDenied
	}

	submissions, err := s.repo.GetFormSubmissionsByFormID(ctx, formUUID)
	if err != nil {
		return nil, err
	}

	response := make([]FormSubmissionResponse, 0, len(submissions))
	for _, sub := range submissions {
		response = append(response, mapSubmissionToResponse(sub))
	}
	return response, nil
}

func (s *formSubmissionService) GetSubmissionsByPartnerID(ctx context.Context, partnerID string, userID string) ([]FormSubmissionResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return nil, err
	}

	partnerUUID, err := uuid.Parse(partnerID)
	if err != nil {
		return nil, err
	}

	// Org members may read submissions of partners in their own org
	// (vendor profile page); partner users may read only their own.
	if org, orgErr := s.repo.GetOrganizationByUserID(ctx, userUUID); orgErr == nil {
		partner, err := s.repo.GetPartnerByIDIncludingDeleted(ctx, partnerUUID)
		if err != nil {
			return nil, ErrAccessDenied
		}
		if partner.OrganizationID != org.ID {
			return nil, ErrAccessDenied
		}
	} else {
		partner, err := s.repo.GetPartnerByUserID(ctx, userUUID)
		if err != nil || partner.ID != partnerUUID {
			return nil, ErrAccessDenied
		}
	}

	submissions, err := s.repo.GetFormSubmissionsByPartnerID(ctx, partnerUUID)
	if err != nil {
		return nil, err
	}

	response := make([]FormSubmissionResponse, 0, len(submissions))
	for _, sub := range submissions {
		response = append(response, mapSubmissionToResponse(sub))
	}
	return response, nil
}

func (s *formSubmissionService) ListSubmissions(ctx context.Context, userID string, q SubmissionListQuery) (PaginatedSubmissionsResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return PaginatedSubmissionsResponse{}, err
	}

	// Resolve scoping: org member gets all org submissions, partner gets own only
	var orgID uuid.UUID
	var forcedPartnerID *uuid.UUID

	org, orgErr := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if orgErr == nil {
		orgID = org.ID
	} else {
		partner, pErr := s.repo.GetPartnerByUserID(ctx, userUUID)
		if pErr == nil {
			// Partner role: scope to their organization and force partner_id
			orgID = partner.OrganizationID
			forcedPartnerID = &partner.ID
		} else {
			// No org and no partner: return 200 empty per spec (user decided 200 empty not 403)
			return PaginatedSubmissionsResponse{
				Submissions: []EnrichedSubmissionResponse{},
				Total:       0,
				Page:        1,
				PageSize:    20,
			}, nil
		}
	}

	// Defaults: page 1, limit 20, max 50, sort submitted_at desc
	page := q.Page
	if page < 1 {
		page = 1
	}
	limit := q.Limit
	if limit < 1 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	sortCol := q.Sort
	if sortCol == "" {
		sortCol = "submitted_at"
	}
	sortOrder := q.Order
	if sortOrder == "" {
		sortOrder = "desc"
	}
	offset := int32((page - 1) * limit)

	// Build nullable pgtype params
	var formID pgtype.UUID
	if forcedPartnerID != nil {
		// Partner role: ignore q.PartnerID, force own
		formID = parseNullableUUID(q.FormID)
		// partner param will be forced below
	} else {
		formID = parseNullableUUID(q.FormID)
	}
	partnerID := parseNullableUUID(q.PartnerID)
	if forcedPartnerID != nil {
		partnerID = pgtype.UUID{Bytes: *forcedPartnerID, Valid: true}
	}
	status := pgtype.Text{String: q.Status, Valid: q.Status != ""}
	queryText := pgtype.Text{String: q.Q, Valid: q.Q != ""}
	dateFrom := parseNullableTimestamptz(q.DateFrom)
	dateTo := parseNullableTimestamptz(q.DateTo)

	rows, err := s.repo.ListSubmissionsEnriched(ctx, repo.ListSubmissionsEnrichedParams{
		OrganizationID: orgID,
		FormID:         formID,
		Status:         status,
		PartnerID:      partnerID,
		Q:              queryText,
		DateFrom:       dateFrom,
		DateTo:         dateTo,
		SortCol:        sortCol,
		SortOrder:      sortOrder,
		LimitVal:       int32(limit),
		OffsetVal:      offset,
	})
	if err != nil {
		return PaginatedSubmissionsResponse{}, err
	}

	total := 0
	if len(rows) > 0 {
		total = int(rows[0].TotalCount)
	}
	totalPages := 0
	if total > 0 {
		totalPages = (total + limit - 1) / limit
		_ = totalPages
	}

	enriched := make([]EnrichedSubmissionResponse, 0, len(rows))
	for _, r := range rows {
		enriched = append(enriched, EnrichedSubmissionResponse{
			FormSubmissionResponse: mapSubmissionToResponse(repo.FormSubmission{
				ID:                 r.ID,
				FormID:             r.FormID,
				PartnerID:          r.PartnerID,
				SubmittedBy:        r.SubmittedBy,
				Status:             r.Status,
				Responses:          r.Responses,
				SubmittedAt:        r.SubmittedAt,
				ReviewedAt:         r.ReviewedAt,
				ReviewedBy:         r.ReviewedBy,
				ParentSubmissionID: r.ParentSubmissionID,
				Version:            r.Version,
				CreatedAt:          r.CreatedAt,
				UpdatedAt:          r.UpdatedAt,
			}),
			FormTitle:    r.FormTitle,
			FormStatus:   r.FormStatus,
			PartnerName:  r.PartnerName,
			PartnerEmail: r.PartnerEmail,
		})
	}

	return PaginatedSubmissionsResponse{
		Submissions: enriched,
		Total:       total,
		Page:        page,
		PageSize:    limit,
	}, nil
}

// reviewTransitions is the submission state machine. A terminal state must be
// reopened before it can be reviewed again.
var reviewTransitions = map[string]map[string]bool{
	"pending":   {"in_review": true},
	"in_review": {"approved": true, "rejected": true, "revision_required": true},
}

func canReviewTransition(from, to string) bool {
	return reviewTransitions[from][to]
}

func isReopenable(status string) bool {
	switch status {
	case "approved", "rejected", "revision_required":
		return true
	default:
		return false
	}
}

func (s *formSubmissionService) ReviewSubmission(ctx context.Context, id string, dto ReviewFormSubmissionDto, userID string) (FormSubmissionResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return FormSubmissionResponse{}, err
	}

	submissionUUID, err := uuid.Parse(id)
	if err != nil {
		return FormSubmissionResponse{}, err
	}

	membership, err := authz.RequireReviewer(ctx, s.repo, userID)
	if err != nil {
		return FormSubmissionResponse{}, ErrReviewForbidden
	}
	if s.pool == nil {
		return FormSubmissionResponse{}, ErrPoolRequired
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return FormSubmissionResponse{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.repo.WithTx(tx)

	submission, err := qtx.GetFormSubmissionForUpdate(ctx, submissionUUID)
	if err != nil {
		return FormSubmissionResponse{}, ErrSubmissionNotFound
	}
	form, err := qtx.GetFormByIDIncludingDeleted(ctx, submission.FormID)
	if err != nil || form.OrganizationID != membership.OrganizationID {
		return FormSubmissionResponse{}, ErrAccessDenied
	}
	if !canReviewTransition(submission.Status, dto.Status) {
		return FormSubmissionResponse{}, ErrInvalidTransition
	}

	var updated repo.FormSubmission
	if dto.Status == "in_review" {
		updated, err = qtx.MarkFormSubmissionInReview(ctx, submissionUUID)
	} else {
		updated, err = qtx.ReviewFormSubmission(ctx, repo.ReviewFormSubmissionParams{
			ID:         submissionUUID,
			Status:     dto.Status,
			ReviewedBy: pgtype.UUID{Bytes: userUUID, Valid: true},
		})
	}
	if err != nil {
		return FormSubmissionResponse{}, err
	}

	// revision_required reopens the vendor's assignment so they can resubmit.
	if dto.Status == "revision_required" {
		assignment, aErr := qtx.GetLiveAssignment(ctx, repo.GetLiveAssignmentParams{
			FormID:    submission.FormID,
			PartnerID: submission.PartnerID,
		})
		if aErr != nil {
			return FormSubmissionResponse{}, ErrAssignmentRequired
		}
		if _, err := qtx.UpdateAssignmentStatus(ctx, repo.UpdateAssignmentStatusParams{
			ID:          assignment.ID,
			Status:      "assigned",
			SubmittedAt: pgtype.Timestamptz{Valid: false},
		}); err != nil {
			return FormSubmissionResponse{}, err
		}
	}

	if err := audit.Record(ctx, qtx, audit.Event{
		OrganizationID: form.OrganizationID,
		ActorID:        userUUID,
		Action:         "submission.reviewed",
		EntityType:     "submission",
		EntityID:       submissionUUID,
		Before:         map[string]any{"status": submission.Status},
		After:          map[string]any{"status": updated.Status},
	}); err != nil {
		return FormSubmissionResponse{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return FormSubmissionResponse{}, err
	}
	return mapSubmissionToResponse(updated), nil
}

func (s *formSubmissionService) ReopenSubmission(ctx context.Context, id string, userID string) (FormSubmissionResponse, error) {
	submissionUUID, err := uuid.Parse(id)
	if err != nil {
		return FormSubmissionResponse{}, err
	}
	membership, err := authz.RequireReviewer(ctx, s.repo, userID)
	if err != nil {
		return FormSubmissionResponse{}, ErrReviewForbidden
	}
	if s.pool == nil {
		return FormSubmissionResponse{}, ErrPoolRequired
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return FormSubmissionResponse{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.repo.WithTx(tx)

	submission, err := qtx.GetFormSubmissionForUpdate(ctx, submissionUUID)
	if err != nil {
		return FormSubmissionResponse{}, ErrSubmissionNotFound
	}
	form, err := qtx.GetFormByIDIncludingDeleted(ctx, submission.FormID)
	if err != nil || form.OrganizationID != membership.OrganizationID {
		return FormSubmissionResponse{}, ErrAccessDenied
	}
	if !isReopenable(submission.Status) {
		return FormSubmissionResponse{}, ErrInvalidTransition
	}
	// Only the newest submission in a revision chain can be reopened.
	latest, err := qtx.GetLatestSubmissionForPair(ctx, repo.GetLatestSubmissionForPairParams{
		FormID:    submission.FormID,
		PartnerID: submission.PartnerID,
	})
	if err != nil || latest.ID != submission.ID {
		return FormSubmissionResponse{}, ErrInvalidTransition
	}
	// A reopened revision freezes the assignment again so a resubmission
	// cannot race the second review.
	if submission.Status == "revision_required" {
		assignment, aErr := qtx.GetLiveAssignment(ctx, repo.GetLiveAssignmentParams{
			FormID:    submission.FormID,
			PartnerID: submission.PartnerID,
		})
		if aErr == nil && assignment.Status == "assigned" {
			submittedAt := submission.SubmittedAt
			if _, err := qtx.UpdateAssignmentStatus(ctx, repo.UpdateAssignmentStatusParams{
				ID:          assignment.ID,
				Status:      "submitted",
				SubmittedAt: submittedAt,
			}); err != nil {
				return FormSubmissionResponse{}, err
			}
		}
	}

	updated, err := qtx.ReopenFormSubmission(ctx, submissionUUID)
	if err != nil {
		return FormSubmissionResponse{}, err
	}
	if err := audit.Record(ctx, qtx, audit.Event{
		OrganizationID: form.OrganizationID,
		ActorID:        audit.Actor(userID),
		Action:         "submission.reopened",
		EntityType:     "submission",
		EntityID:       submissionUUID,
		Before:         map[string]any{"status": submission.Status},
		After:          map[string]any{"status": updated.Status},
	}); err != nil {
		return FormSubmissionResponse{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return FormSubmissionResponse{}, err
	}
	return mapSubmissionToResponse(updated), nil
}

func (s *formSubmissionService) CreateComment(ctx context.Context, submissionID string, dto CreateReviewCommentDto, userID string) (ReviewCommentResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return ReviewCommentResponse{}, err
	}
	submissionUUID, err := uuid.Parse(submissionID)
	if err != nil {
		return ReviewCommentResponse{}, ErrSubmissionNotFound
	}
	membership, err := authz.RequireReviewer(ctx, s.repo, userID)
	if err != nil {
		return ReviewCommentResponse{}, ErrReviewForbidden
	}
	submission, err := s.repo.GetFormSubmissionByID(ctx, submissionUUID)
	if err != nil {
		return ReviewCommentResponse{}, ErrSubmissionNotFound
	}
	form, err := s.repo.GetFormByIDIncludingDeleted(ctx, submission.FormID)
	if err != nil || form.OrganizationID != membership.OrganizationID {
		return ReviewCommentResponse{}, ErrAccessDenied
	}
	if dto.FieldKey != "" && !snapshotHasField(submission.FormSnapshot, dto.FieldKey) {
		return ReviewCommentResponse{}, ErrCommentFieldNotFound
	}

	comment, err := s.repo.CreateReviewComment(ctx, repo.CreateReviewCommentParams{
		SubmissionID: submissionUUID,
		FieldKey:     pgtype.Text{String: dto.FieldKey, Valid: dto.FieldKey != ""},
		AuthorID:     userUUID,
		Body:         dto.Body,
		IsInternal:   dto.IsInternal,
	})
	if err != nil {
		return ReviewCommentResponse{}, err
	}
	author, err := s.repo.GetUserByID(ctx, userUUID)
	if err != nil {
		return ReviewCommentResponse{}, err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: form.OrganizationID,
		ActorID:        userUUID,
		Action:         "comment.created",
		EntityType:     "review_comment",
		EntityID:       comment.ID,
		After: map[string]any{
			"submission_id": submissionUUID,
			"field_key":     dto.FieldKey,
			"is_internal":   dto.IsInternal,
			"body":          dto.Body,
		},
	})
	return mapCommentToResponse(comment, author), nil
}

func (s *formSubmissionService) ListComments(ctx context.Context, submissionID string, userID string) ([]ReviewCommentResponse, error) {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return nil, err
	}
	submissionUUID, err := uuid.Parse(submissionID)
	if err != nil {
		return nil, ErrSubmissionNotFound
	}
	submission, err := s.repo.GetFormSubmissionByID(ctx, submissionUUID)
	if err != nil {
		return nil, ErrSubmissionNotFound
	}
	form, err := s.repo.GetFormByIDIncludingDeleted(ctx, submission.FormID)
	if err != nil {
		return nil, ErrSubmissionNotFound
	}

	// Org staff see internal notes; the owning vendor sees only shared ones.
	includeInternal := false
	if org, orgErr := s.repo.GetOrganizationByUserID(ctx, userUUID); orgErr == nil && form.OrganizationID == org.ID {
		includeInternal = true
	} else if partner, pErr := s.repo.GetPartnerByUserID(ctx, userUUID); pErr != nil || submission.PartnerID != partner.ID {
		return nil, ErrAccessDenied
	}

	rows, err := s.repo.ListReviewComments(ctx, repo.ListReviewCommentsParams{
		SubmissionID:    submissionUUID,
		IncludeInternal: includeInternal,
	})
	if err != nil {
		return nil, err
	}
	response := make([]ReviewCommentResponse, 0, len(rows))
	for _, r := range rows {
		response = append(response, mapCommentRowToResponse(r))
	}
	return response, nil
}

func (s *formSubmissionService) DeleteComment(ctx context.Context, submissionID string, commentID string, userID string) error {
	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return err
	}
	submissionUUID, err := uuid.Parse(submissionID)
	if err != nil {
		return ErrSubmissionNotFound
	}
	commentUUID, err := uuid.Parse(commentID)
	if err != nil {
		return ErrCommentNotFound
	}
	comment, err := s.repo.GetReviewCommentByID(ctx, commentUUID)
	if err != nil || comment.SubmissionID != submissionUUID {
		return ErrCommentNotFound
	}
	submission, err := s.repo.GetFormSubmissionByID(ctx, submissionUUID)
	if err != nil {
		return ErrSubmissionNotFound
	}
	form, err := s.repo.GetFormByIDIncludingDeleted(ctx, submission.FormID)
	if err != nil {
		return ErrSubmissionNotFound
	}
	membership, err := authz.GetMembership(ctx, s.repo, userID)
	if err != nil || form.OrganizationID != membership.OrganizationID {
		return ErrAccessDenied
	}
	if comment.AuthorID != userUUID && !membership.IsAdmin() {
		return ErrAccessDenied
	}
	if err := s.repo.DeleteReviewComment(ctx, commentUUID); err != nil {
		return err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: form.OrganizationID,
		ActorID:        userUUID,
		Action:         "comment.deleted",
		EntityType:     "review_comment",
		EntityID:       commentUUID,
		Before: map[string]any{
			"submission_id": submissionUUID,
			"field_key":     comment.FieldKey.String,
			"body":          comment.Body,
		},
	})
	return nil
}

// formSnapshot is the immutable form definition stored with each submission.
type formSnapshot struct {
	CapturedAt time.Time         `json:"captured_at"`
	Form       snapshotForm      `json:"form"`
	Sections   []snapshotSection `json:"sections"`
}

type snapshotForm struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"`
}

type snapshotSection struct {
	ID          string          `json:"id"`
	Title       string          `json:"title"`
	Description string          `json:"description,omitempty"`
	SortOrder   int             `json:"sort_order"`
	Fields      []snapshotField `json:"fields"`
}

type snapshotField struct {
	ID          string          `json:"id"`
	Key         string          `json:"key"`
	Label       string          `json:"label"`
	FieldType   string          `json:"field_type"`
	Description string          `json:"description,omitempty"`
	Placeholder string          `json:"placeholder,omitempty"`
	IsRequired  bool            `json:"is_required"`
	SortOrder   int             `json:"sort_order"`
	Validation  json.RawMessage `json:"validation,omitempty"`
	Options     json.RawMessage `json:"options,omitempty"`
}

// buildFormSnapshot freezes the form definition at submit time so old answers
// stay interpretable after the form is edited.
func buildFormSnapshot(ctx context.Context, q *repo.Queries, form repo.Form) ([]byte, error) {
	sections, err := q.GetFormSectionsByFormID(ctx, pgtype.UUID{Bytes: form.ID, Valid: true})
	if err != nil {
		return nil, err
	}
	fields, err := q.GetFormFieldsByFormID(ctx, pgtype.UUID{Bytes: form.ID, Valid: true})
	if err != nil {
		return nil, err
	}
	fieldsBySection := make(map[uuid.UUID][]snapshotField, len(sections))
	for _, f := range fields {
		fieldsBySection[f.SectionID] = append(fieldsBySection[f.SectionID], snapshotField{
			ID:          f.ID.String(),
			Key:         f.Key,
			Label:       f.Label,
			FieldType:   f.FieldType,
			Description: f.Description.String,
			Placeholder: f.Placeholder.String,
			IsRequired:  f.IsRequired,
			SortOrder:   int(f.SortOrder),
			Validation:  json.RawMessage(f.Validation),
			Options:     json.RawMessage(f.Options),
		})
	}
	snapshotSections := make([]snapshotSection, 0, len(sections))
	for _, sec := range sections {
		snapshotSections = append(snapshotSections, snapshotSection{
			ID:          sec.ID.String(),
			Title:       sec.Title,
			Description: sec.Description.String,
			SortOrder:   int(sec.SortOrder),
			Fields:      fieldsBySection[sec.ID],
		})
	}
	return json.Marshal(formSnapshot{
		CapturedAt: time.Now().UTC(),
		Form: snapshotForm{
			ID:          form.ID.String(),
			Title:       form.Title,
			Description: form.Description.String,
			Status:      form.Status,
		},
		Sections: snapshotSections,
	})
}

// snapshotHasField returns true when the snapshot is missing (legacy
// submissions) or contains the answer key.
func snapshotHasField(raw []byte, key string) bool {
	if len(raw) == 0 {
		return true
	}
	var snap formSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return true
	}
	for _, section := range snap.Sections {
		for _, field := range section.Fields {
			if field.Key == key {
				return true
			}
		}
	}
	return false
}

func parseNullableUUID(s string) pgtype.UUID {
	if s == "" {
		return pgtype.UUID{Valid: false}
	}
	id, err := uuid.Parse(s)
	if err != nil {
		return pgtype.UUID{Valid: false}
	}
	return pgtype.UUID{Bytes: id, Valid: true}
}

func parseNullableTimestamptz(s string) pgtype.Timestamptz {
	if s == "" {
		return pgtype.Timestamptz{Valid: false}
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		// Try date-only
		t2, err2 := time.Parse("2006-01-02", s)
		if err2 != nil {
			return pgtype.Timestamptz{Valid: false}
		}
		t = t2
	}
	return pgtype.Timestamptz{Time: t, Valid: true}
}

func mapEnrichedRowToResponse(r repo.GetSubmissionEnrichedByIDRow) EnrichedSubmissionResponse {
	var responses map[string]interface{}
	if r.Responses != nil {
		_ = json.Unmarshal(r.Responses, &responses)
	}
	var snapshot map[string]interface{}
	if len(r.FormSnapshot) > 0 {
		_ = json.Unmarshal(r.FormSnapshot, &snapshot)
	}
	return EnrichedSubmissionResponse{
		FormSubmissionResponse: FormSubmissionResponse{
			ID:                 r.ID.String(),
			FormID:             r.FormID.String(),
			PartnerID:          r.PartnerID.String(),
			SubmittedBy:        uuid.UUID(r.SubmittedBy.Bytes).String(),
			Status:             r.Status,
			Responses:          responses,
			SubmittedAt:        formatOptionalTime(r.SubmittedAt.Time),
			ReviewedAt:         formatOptionalTime(r.ReviewedAt.Time),
			ReviewedBy:         uuid.UUID(r.ReviewedBy.Bytes).String(),
			ParentSubmissionID: formatOptionalUUID(r.ParentSubmissionID),
			Version:            int(r.Version),
			CreatedAt:          r.CreatedAt.Time.Format(time.RFC3339),
			UpdatedAt:          r.UpdatedAt.Time.Format(time.RFC3339),
		},
		FormTitle:    r.FormTitle,
		FormStatus:   r.FormStatus,
		PartnerName:  r.PartnerName,
		PartnerEmail: r.PartnerEmail,
		FormSnapshot: snapshot,
	}
}

func mapSubmissionToResponse(s repo.FormSubmission) FormSubmissionResponse {
	var responses map[string]interface{}
	if s.Responses != nil {
		_ = json.Unmarshal(s.Responses, &responses)
	}

	return FormSubmissionResponse{
		ID:                 s.ID.String(),
		FormID:             s.FormID.String(),
		PartnerID:          s.PartnerID.String(),
		SubmittedBy:        uuid.UUID(s.SubmittedBy.Bytes).String(),
		Status:             s.Status,
		Responses:          responses,
		SubmittedAt:        formatOptionalTime(s.SubmittedAt.Time),
		ReviewedAt:         formatOptionalTime(s.ReviewedAt.Time),
		ReviewedBy:         uuid.UUID(s.ReviewedBy.Bytes).String(),
		ParentSubmissionID: formatOptionalUUID(s.ParentSubmissionID),
		Version:            int(s.Version),
		CreatedAt:          s.CreatedAt.Time.Format(time.RFC3339),
		UpdatedAt:          s.UpdatedAt.Time.Format(time.RFC3339),
	}
}

func formatOptionalUUID(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

func mapCommentToResponse(c repo.ReviewComment, author repo.User) ReviewCommentResponse {
	return ReviewCommentResponse{
		ID:           c.ID.String(),
		SubmissionID: c.SubmissionID.String(),
		FieldKey:     c.FieldKey.String,
		AuthorID:     c.AuthorID.String(),
		AuthorName:   author.FirstName + " " + author.LastName,
		Body:         c.Body,
		IsInternal:   c.IsInternal,
		CreatedAt:    c.CreatedAt.Time.Format(time.RFC3339),
		UpdatedAt:    c.UpdatedAt.Time.Format(time.RFC3339),
	}
}

func mapCommentRowToResponse(r repo.ListReviewCommentsRow) ReviewCommentResponse {
	return ReviewCommentResponse{
		ID:           r.ID.String(),
		SubmissionID: r.SubmissionID.String(),
		FieldKey:     r.FieldKey.String,
		AuthorID:     r.AuthorID.String(),
		AuthorName:   r.FirstName + " " + r.LastName,
		Body:         r.Body,
		IsInternal:   r.IsInternal,
		CreatedAt:    r.CreatedAt.Time.Format(time.RFC3339),
		UpdatedAt:    r.UpdatedAt.Time.Format(time.RFC3339),
	}
}
