package roles

import (
	"context"
	"errors"
	"strings"
	"time"

	"preuvio/internal/audit"
	"preuvio/internal/authz"
	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	ErrRoleNotFound = errors.New("role not found")
	ErrRoleExists   = errors.New("role with this name already exists")
	ErrForbidden    = errors.New("access denied: requires admin or owner role")
	ErrNotOrgMember = errors.New("access denied: requires organization membership")
	ErrRoleInUse    = errors.New("role is assigned to users or invitations")
	ErrReservedName = errors.New("role name is reserved for a built-in role")
)

type RoleService interface {
	CreateRole(ctx context.Context, dto CreateRoleDto, userID string) (RoleResponseDto, error)
	ListRoles(ctx context.Context, userID string) ([]RoleResponseDto, error)
	GetRoleByID(ctx context.Context, id string, userID string) (RoleResponseDto, error)
	UpdateRole(ctx context.Context, id string, dto UpdateRoleDto, userID string) (RoleResponseDto, error)
	DeleteRole(ctx context.Context, id string, userID string) error
}

type roleService struct {
	queries *repo.Queries
}

func NewService(queries *repo.Queries) RoleService {
	return &roleService{queries: queries}
}

func (s *roleService) CreateRole(ctx context.Context, dto CreateRoleDto, userID string) (RoleResponseDto, error) {
	membership, err := authz.RequireAdmin(ctx, s.queries, userID)
	if err != nil {
		return RoleResponseDto{}, ErrForbidden
	}

	name := strings.TrimSpace(dto.Name)
	if authz.IsReservedRoleName(name) {
		return RoleResponseDto{}, ErrReservedName
	}

	if _, err := s.queries.GetRoleByNameAndOrg(ctx, repo.GetRoleByNameAndOrgParams{
		Name:           name,
		OrganizationID: pgtype.UUID{Bytes: membership.OrganizationID, Valid: true},
	}); err == nil {
		return RoleResponseDto{}, ErrRoleExists
	}

	role, err := s.queries.CreateRole(ctx, repo.CreateRoleParams{
		Name:           name,
		Description:    toPgText(dto.Description),
		OrganizationID: pgtype.UUID{Bytes: membership.OrganizationID, Valid: true},
	})
	if err != nil {
		if isUniqueViolation(err) {
			return RoleResponseDto{}, ErrRoleExists
		}
		return RoleResponseDto{}, err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: membership.OrganizationID,
		ActorID:        audit.Actor(userID),
		Action:         "role.created",
		EntityType:     "role",
		EntityID:       role.ID,
		After:          role,
	})
	return mapToDto(role), nil
}

func (s *roleService) ListRoles(ctx context.Context, userID string) ([]RoleResponseDto, error) {
	membership, err := authz.GetMembership(ctx, s.queries, userID)
	if err != nil {
		return nil, ErrNotOrgMember
	}

	roles, err := s.queries.ListRoles(ctx, pgtype.UUID{Bytes: membership.OrganizationID, Valid: true})
	if err != nil {
		return nil, err
	}

	dtos := make([]RoleResponseDto, 0, len(roles))
	for _, r := range roles {
		dtos = append(dtos, mapToDto(r))
	}
	return dtos, nil
}

func (s *roleService) GetRoleByID(ctx context.Context, id string, userID string) (RoleResponseDto, error) {
	membership, err := authz.GetMembership(ctx, s.queries, userID)
	if err != nil {
		return RoleResponseDto{}, ErrNotOrgMember
	}

	rid, err := uuid.Parse(id)
	if err != nil {
		return RoleResponseDto{}, ErrRoleNotFound
	}
	role, err := s.queries.GetRoleByID(ctx, repo.GetRoleByIDParams{
		ID:             rid,
		OrganizationID: membership.OrganizationID,
	})
	if err != nil {
		return RoleResponseDto{}, ErrRoleNotFound
	}
	return mapToDto(role), nil
}

func (s *roleService) UpdateRole(ctx context.Context, id string, dto UpdateRoleDto, userID string) (RoleResponseDto, error) {
	membership, err := authz.RequireAdmin(ctx, s.queries, userID)
	if err != nil {
		return RoleResponseDto{}, ErrForbidden
	}

	rid, err := uuid.Parse(id)
	if err != nil {
		return RoleResponseDto{}, ErrRoleNotFound
	}
	existing, err := s.queries.GetRoleByID(ctx, repo.GetRoleByIDParams{
		ID:             rid,
		OrganizationID: membership.OrganizationID,
	})
	if err != nil {
		return RoleResponseDto{}, ErrRoleNotFound
	}
	if !existing.OrganizationID.Valid || existing.OrganizationID.Bytes != membership.OrganizationID {
		return RoleResponseDto{}, ErrForbidden
	}

	name := existing.Name
	if dto.Name != nil {
		name = strings.TrimSpace(*dto.Name)
		if authz.IsReservedRoleName(name) {
			return RoleResponseDto{}, ErrReservedName
		}
		if name != existing.Name {
			if _, err := s.queries.GetRoleByNameAndOrg(ctx, repo.GetRoleByNameAndOrgParams{
				Name:           name,
				OrganizationID: pgtype.UUID{Bytes: membership.OrganizationID, Valid: true},
			}); err == nil {
				return RoleResponseDto{}, ErrRoleExists
			}
		}
	}
	description := existing.Description.String
	if dto.Description != nil {
		description = *dto.Description
	}

	updated, err := s.queries.UpdateRole(ctx, repo.UpdateRoleParams{
		ID:             rid,
		Name:           name,
		Description:    toPgText(description),
		OrganizationID: pgtype.UUID{Bytes: membership.OrganizationID, Valid: true},
	})
	if err != nil {
		if isUniqueViolation(err) {
			return RoleResponseDto{}, ErrRoleExists
		}
		return RoleResponseDto{}, err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: membership.OrganizationID,
		ActorID:        audit.Actor(userID),
		Action:         "role.updated",
		EntityType:     "role",
		EntityID:       rid,
		Before:         existing,
		After:          updated,
	})
	return mapToDto(updated), nil
}

func (s *roleService) DeleteRole(ctx context.Context, id string, userID string) error {
	membership, err := authz.RequireAdmin(ctx, s.queries, userID)
	if err != nil {
		return ErrForbidden
	}

	rid, err := uuid.Parse(id)
	if err != nil {
		return ErrRoleNotFound
	}
	existing, err := s.queries.GetRoleByID(ctx, repo.GetRoleByIDParams{
		ID:             rid,
		OrganizationID: membership.OrganizationID,
	})
	if err != nil {
		return ErrRoleNotFound
	}
	if !existing.OrganizationID.Valid || existing.OrganizationID.Bytes != membership.OrganizationID {
		return ErrForbidden
	}

	// Never delete a role that is still referenced.
	members, err := s.queries.CountOrganizationMembersByRole(ctx, rid)
	if err != nil {
		return err
	}
	users, err := s.queries.CountUsersByRole(ctx, rid)
	if err != nil {
		return err
	}
	invites, err := s.queries.CountPartnerInvitationsByRole(ctx, rid)
	if err != nil {
		return err
	}
	if members > 0 || users > 0 || invites > 0 {
		return ErrRoleInUse
	}

	_, err = s.queries.DeleteRole(ctx, repo.DeleteRoleParams{
		ID:             rid,
		OrganizationID: pgtype.UUID{Bytes: membership.OrganizationID, Valid: true},
	})
	if err != nil {
		return err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: membership.OrganizationID,
		ActorID:        audit.Actor(userID),
		Action:         "role.deleted",
		EntityType:     "role",
		EntityID:       rid,
		Before:         existing,
	})
	return nil
}

func toPgText(s string) pgtype.Text {
	return pgtype.Text{String: s, Valid: s != ""}
}

func mapToDto(r repo.Role) RoleResponseDto {
	orgID := ""
	if r.OrganizationID.Valid {
		orgID = uuid.UUID(r.OrganizationID.Bytes).String()
	}
	return RoleResponseDto{
		ID:             r.ID.String(),
		Name:           r.Name,
		Description:    r.Description.String,
		OrganizationID: orgID,
		CreatedAt:      r.CreatedAt.Time.Format(time.RFC3339),
		UpdatedAt:      r.UpdatedAt.Time.Format(time.RFC3339),
	}
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "23505") ||
		strings.Contains(err.Error(), "duplicate key")
}
