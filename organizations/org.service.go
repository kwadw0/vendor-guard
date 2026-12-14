package organizations

import (
	"context"
	"errors"

	"preuvio/internal/audit"
	"preuvio/internal/authz"
	appErrors "preuvio/internal/common"
	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrOrganizationNotFound = errors.New("organization not found")
	ErrAccessDenied         = errors.New("access denied")
	ErrAlreadyMember        = errors.New("you already belong to an organization")
	ErrNameExists           = errors.New("organization name already exists")
)

type OrganizationService interface {
	CreateOrganization(ctx context.Context, dto CreateOrganizationDto, userID string) (OrganizationResponseDto, error)
	GetOrganizationById(ctx context.Context, id uuid.UUID, userID string) (OrganizationResponseDto, error)
	GetOrganizationByUserID(ctx context.Context, userID string) (OrganizationResponseDto, error)
	GetAllOrganizations(ctx context.Context, userID string) ([]OrganizationResponseDto, error)
	UpdateOrganization(ctx context.Context, id uuid.UUID, dto UpdateOrganizationDto, userID string) (OrganizationResponseDto, error)
	DeleteOrganization(ctx context.Context, id uuid.UUID, userID string) error
}

type organizationService struct {
	queries *repo.Queries
	pool    *pgxpool.Pool
}

func NewOrganizationService(pool *pgxpool.Pool, queries *repo.Queries) OrganizationService {
	return &organizationService{queries: queries, pool: pool}
}

func (s *organizationService) CreateOrganization(ctx context.Context, dto CreateOrganizationDto, userID string) (OrganizationResponseDto, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return OrganizationResponseDto{}, appErrors.ErrInvalidUser
	}

	user, err := s.queries.GetUserByID(ctx, uid)
	if err != nil {
		return OrganizationResponseDto{}, appErrors.ErrUserNotFound
	}
	if user.PartnerID.Valid {
		return OrganizationResponseDto{}, ErrAccessDenied
	}
	if _, err := s.queries.GetOrganizationMembershipByUserID(ctx, uid); err == nil {
		return OrganizationResponseDto{}, ErrAlreadyMember
	}

	ownerRole, err := s.queries.GetRoleByName(ctx, "owner")
	if err != nil {
		return OrganizationResponseDto{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrganizationResponseDto{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.queries.WithTx(tx)

	org, err := qtx.CreateOrganization(ctx, repo.CreateOrganizationParams{
		Name:                dto.Name,
		Description:         toPgText(dto.Description),
		WebsiteUrl:          toPgText(dto.WebsiteURL),
		Industry:            toPgText(dto.Industry),
		TeamSize:            toPgText(dto.TeamSize),
		PrimaryCustomerType: toPgText(dto.PrimaryCustomerType),
		OwnerRole:           dto.OwnerRole,
	})
	if err != nil {
		if appErrors.IsUniqueViolation(err) {
			return OrganizationResponseDto{}, ErrNameExists
		}
		return OrganizationResponseDto{}, err
	}

	// Membership is authoritative; users.organization_id stays in sync for
	// the legacy column and existing queries.
	if _, err := qtx.CreateOrganizationMember(ctx, repo.CreateOrganizationMemberParams{
		OrganizationID: org.ID,
		UserID:         uid,
		RoleID:         ownerRole.ID,
	}); err != nil {
		return OrganizationResponseDto{}, err
	}
	if _, err := qtx.UpdateUserOrganization(ctx, repo.UpdateUserOrganizationParams{
		ID:             uid,
		OrganizationID: pgtype.UUID{Bytes: org.ID, Valid: true},
	}); err != nil {
		return OrganizationResponseDto{}, err
	}
	if err := audit.Record(ctx, qtx, audit.Event{
		OrganizationID: org.ID,
		ActorID:        uid,
		Action:         "organization.created",
		EntityType:     "organization",
		EntityID:       org.ID,
		After:          org,
	}); err != nil {
		return OrganizationResponseDto{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return OrganizationResponseDto{}, err
	}
	return mapToDto(org), nil
}

func (s *organizationService) GetOrganizationById(ctx context.Context, id uuid.UUID, userID string) (OrganizationResponseDto, error) {
	if _, err := authz.RequireOrgMember(ctx, s.queries, userID, id); err != nil {
		return OrganizationResponseDto{}, ErrAccessDenied
	}
	org, err := s.queries.GetOrganizationById(ctx, id)
	if err != nil {
		return OrganizationResponseDto{}, ErrOrganizationNotFound
	}
	return mapToDto(org), nil
}

func (s *organizationService) GetOrganizationByUserID(ctx context.Context, userID string) (OrganizationResponseDto, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return OrganizationResponseDto{}, appErrors.ErrInvalidUser
	}
	org, err := s.queries.GetOrganizationByUserID(ctx, uid)
	if err != nil {
		return OrganizationResponseDto{}, ErrOrganizationNotFound
	}
	return mapToDto(org), nil
}

// GetAllOrganizations returns only organizations the caller belongs to.
func (s *organizationService) GetAllOrganizations(ctx context.Context, userID string) ([]OrganizationResponseDto, error) {
	org, err := s.GetOrganizationByUserID(ctx, userID)
	if err != nil {
		if errors.Is(err, ErrOrganizationNotFound) {
			return []OrganizationResponseDto{}, nil
		}
		return nil, err
	}
	return []OrganizationResponseDto{org}, nil
}

func (s *organizationService) UpdateOrganization(ctx context.Context, id uuid.UUID, dto UpdateOrganizationDto, userID string) (OrganizationResponseDto, error) {
	if _, err := authz.RequireOrgAdmin(ctx, s.queries, userID, id); err != nil {
		return OrganizationResponseDto{}, ErrAccessDenied
	}

	existing, err := s.queries.GetOrganizationById(ctx, id)
	if err != nil {
		return OrganizationResponseDto{}, ErrOrganizationNotFound
	}

	name := existing.Name
	if dto.Name != nil {
		name = *dto.Name
	}
	description := existing.Description.String
	if dto.Description != nil {
		description = *dto.Description
	}
	websiteURL := existing.WebsiteUrl.String
	if dto.WebsiteURL != nil {
		websiteURL = *dto.WebsiteURL
	}
	industry := existing.Industry.String
	if dto.Industry != nil {
		industry = *dto.Industry
	}
	teamSize := existing.TeamSize.String
	if dto.TeamSize != nil {
		teamSize = *dto.TeamSize
	}
	primaryCustomerType := existing.PrimaryCustomerType.String
	if dto.PrimaryCustomerType != nil {
		primaryCustomerType = *dto.PrimaryCustomerType
	}
	ownerRole := existing.OwnerRole
	if dto.OwnerRole != nil {
		ownerRole = *dto.OwnerRole
	}

	org, err := s.queries.UpdateOrganization(ctx, repo.UpdateOrganizationParams{
		ID:                  id,
		Name:                name,
		Description:         toPgText(description),
		WebsiteUrl:          toPgText(websiteURL),
		Industry:            toPgText(industry),
		TeamSize:            toPgText(teamSize),
		PrimaryCustomerType: toPgText(primaryCustomerType),
		OwnerRole:           ownerRole,
	})
	if err != nil {
		if appErrors.IsUniqueViolation(err) {
			return OrganizationResponseDto{}, ErrNameExists
		}
		return OrganizationResponseDto{}, err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: id,
		ActorID:        audit.Actor(userID),
		Action:         "organization.updated",
		EntityType:     "organization",
		EntityID:       id,
		Before:         existing,
		After:          org,
	})
	return mapToDto(org), nil
}

func (s *organizationService) DeleteOrganization(ctx context.Context, id uuid.UUID, userID string) error {
	if _, err := authz.RequireOrgOwner(ctx, s.queries, userID, id); err != nil {
		return ErrAccessDenied
	}
	existing, err := s.queries.GetOrganizationById(ctx, id)
	if err != nil {
		return ErrOrganizationNotFound
	}
	if err := s.queries.DeleteOrganization(ctx, id); err != nil {
		return err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: id,
		ActorID:        audit.Actor(userID),
		Action:         "organization.deleted",
		EntityType:     "organization",
		EntityID:       id,
		Before:         existing,
	})
	return nil
}

// --- helpers ---

func toPgText(s string) pgtype.Text {
	return pgtype.Text{String: s, Valid: s != ""}
}

func mapToDto(org repo.Organization) OrganizationResponseDto {
	return OrganizationResponseDto{
		ID:                  org.ID,
		Name:                org.Name,
		Description:         org.Description.String,
		WebsiteURL:          org.WebsiteUrl.String,
		Industry:            org.Industry.String,
		TeamSize:            org.TeamSize.String,
		PrimaryCustomerType: org.PrimaryCustomerType.String,
		OwnerRole:           org.OwnerRole,
		IsActive:            org.IsActive,
		CreatedAt:           org.CreatedAt.Time,
		UpdatedAt:           org.UpdatedAt.Time,
	}
}
