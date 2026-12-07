package roles

import (
	"context"
	"errors"
	"strings"
	"time"

	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	ErrRoleNotFound = errors.New("role not found")
	ErrRoleExists   = errors.New("role with this name already exists")
	ErrForbidden    = errors.New("access denied: requires admin or owner role")
	ErrNotOrgMember = errors.New("access denied: requires organization membership")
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

func (s *roleService) requireAdmin(ctx context.Context, userID string) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return ErrForbidden
	}
	user, err := s.queries.GetUserByID(ctx, uid)
	if err != nil {
		return ErrForbidden
	}
	role, err := s.queries.GetRoleByID(ctx, user.RoleID)
	if err != nil {
		return ErrForbidden
	}
	if role.Name != "owner" && role.Name != "admin" {
		return ErrForbidden
	}
	return nil
}

// requireOrgMember gates read-only role lookups. The invite flow needs to
// resolve role UUIDs to names, but only for org members — the same check the
// invite service makes. Mutations stay owner/admin-only.
func (s *roleService) requireOrgMember(ctx context.Context, userID string) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return ErrNotOrgMember
	}
	if _, err := s.queries.GetOrganizationByUserID(ctx, uid); err != nil {
		return ErrNotOrgMember
	}
	return nil
}

func (s *roleService) CreateRole(ctx context.Context, dto CreateRoleDto, userID string) (RoleResponseDto, error) {
	if err := s.requireAdmin(ctx, userID); err != nil {
		return RoleResponseDto{}, err
	}
	if _, err := s.queries.GetRoleByName(ctx, dto.Name); err == nil {
		return RoleResponseDto{}, ErrRoleExists
	}
	role, err := s.queries.CreateRole(ctx, repo.CreateRoleParams{
		Name:        dto.Name,
		Description: toPgText(dto.Description),
	})
	if err != nil {
		if isUniqueViolation(err) {
			return RoleResponseDto{}, ErrRoleExists
		}
		return RoleResponseDto{}, err
	}
	return mapToDto(role), nil
}

func (s *roleService) ListRoles(ctx context.Context, userID string) ([]RoleResponseDto, error) {
	if err := s.requireOrgMember(ctx, userID); err != nil {
		return nil, err
	}
	roles, err := s.queries.ListRoles(ctx)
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
	if err := s.requireOrgMember(ctx, userID); err != nil {
		return RoleResponseDto{}, err
	}
	rid, err := uuid.Parse(id)
	if err != nil {
		return RoleResponseDto{}, ErrRoleNotFound
	}
	role, err := s.queries.GetRoleByID(ctx, rid)
	if err != nil {
		return RoleResponseDto{}, ErrRoleNotFound
	}
	return mapToDto(role), nil
}

func (s *roleService) UpdateRole(ctx context.Context, id string, dto UpdateRoleDto, userID string) (RoleResponseDto, error) {
	if err := s.requireAdmin(ctx, userID); err != nil {
		return RoleResponseDto{}, err
	}
	rid, err := uuid.Parse(id)
	if err != nil {
		return RoleResponseDto{}, ErrRoleNotFound
	}
	existing, err := s.queries.GetRoleByID(ctx, rid)
	if err != nil {
		return RoleResponseDto{}, ErrRoleNotFound
	}
	name := existing.Name
	if dto.Name != nil {
		name = *dto.Name
	}
	description := existing.Description.String
	if dto.Description != nil {
		description = *dto.Description
	}
	updated, err := s.queries.UpdateRole(ctx, repo.UpdateRoleParams{
		ID:          rid,
		Name:        name,
		Description: toPgText(description),
	})
	if err != nil {
		if isUniqueViolation(err) {
			return RoleResponseDto{}, ErrRoleExists
		}
		return RoleResponseDto{}, err
	}
	return mapToDto(updated), nil
}

func (s *roleService) DeleteRole(ctx context.Context, id string, userID string) error {
	if err := s.requireAdmin(ctx, userID); err != nil {
		return err
	}
	rid, err := uuid.Parse(id)
	if err != nil {
		return ErrRoleNotFound
	}
	if _, err := s.queries.GetRoleByID(ctx, rid); err != nil {
		return ErrRoleNotFound
	}
	_, err = s.queries.DeleteRole(ctx, rid)
	return err
}

func toPgText(s string) pgtype.Text {
	return pgtype.Text{String: s, Valid: s != ""}
}

func mapToDto(r repo.Role) RoleResponseDto {
	return RoleResponseDto{
		ID:          r.ID.String(),
		Name:        r.Name,
		Description: r.Description.String,
		CreatedAt:   r.CreatedAt.Time.Format(time.RFC3339),
		UpdatedAt:   r.UpdatedAt.Time.Format(time.RFC3339),
	}
}

func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	// pgx surfaces unique violations with SQLSTATE 23505 in the message.
	return strings.Contains(err.Error(), "23505") ||
		strings.Contains(err.Error(), "duplicate key")
}
