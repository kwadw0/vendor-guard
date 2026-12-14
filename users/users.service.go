package users

import (
	"context"
	"errors"

	"preuvio/internal/audit"
	"preuvio/internal/authz"
	appErrors "preuvio/internal/common"
	"preuvio/internal/repo"
	"preuvio/utils"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrAccessDenied     = errors.New("access denied")
	ErrCannotDeleteSelf = errors.New("cannot delete your own account")
	ErrOwnerProtected   = errors.New("only the owner can modify the owner account")
	ErrInvalidRole      = errors.New("role does not belong to this organization")
	ErrPhoneExists      = errors.New("phone already exists")
)

type UserService interface {
	CreateUser(ctx context.Context, dto CreateUserDto, actorID string) (UserResponseDto, error)
	GetUser(ctx context.Context, userID string, actorID string) (UserResponseDto, error)
	GetAllUsers(ctx context.Context, actorID string) ([]UserResponseDto, error)
	UpdateUser(ctx context.Context, userID string, dto UpdateUserDto, actorID string) (UserResponseDto, error)
	DeleteUser(ctx context.Context, userID string, actorID string) error
}

type userService struct {
	repo *repo.Queries
	pool *pgxpool.Pool
}

func NewService(pool *pgxpool.Pool, queries *repo.Queries) UserService {
	return &userService{repo: queries, pool: pool}
}

// CreateUser adds a member to the caller's organization. It is an admin-only
// operation; the created user inherits the caller's org and cannot be given a
// role outside that org or the built-in platform roles.
func (s *userService) CreateUser(ctx context.Context, dto CreateUserDto, actorID string) (UserResponseDto, error) {
	actor, err := authz.RequireAdmin(ctx, s.repo, actorID)
	if err != nil {
		return UserResponseDto{}, mapAuthzError(err)
	}

	roleUUID, err := uuid.Parse(dto.RoleID)
	if err != nil {
		return UserResponseDto{}, ErrInvalidRole
	}
	role, err := authz.ResolveAssignableRole(ctx, s.repo, roleUUID, actor.OrganizationID)
	if err != nil {
		return UserResponseDto{}, ErrInvalidRole
	}
	if role.Name == "owner" && !actor.IsOwner() {
		return UserResponseDto{}, authz.ErrOwnerRequired
	}

	hashPass, err := utils.HashPassword(dto.Password)
	if err != nil {
		return UserResponseDto{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return UserResponseDto{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	qtx := s.repo.WithTx(tx)
	user, err := qtx.CreateUser(ctx, repo.CreateUserParams{
		FirstName:      dto.FirstName,
		LastName:       dto.LastName,
		Email:          dto.Email,
		Password:       hashPass,
		Phone:          dto.Phone,
		RoleID:         roleUUID,
		AvatarUrl:      pgtype.Text{String: dto.AvatarURL, Valid: dto.AvatarURL != ""},
		OrganizationID: pgtype.UUID{Bytes: actor.OrganizationID, Valid: true},
	})
	if err != nil {
		return UserResponseDto{}, mapCreateError(err)
	}

	if _, err := qtx.CreateOrganizationMember(ctx, repo.CreateOrganizationMemberParams{
		OrganizationID: actor.OrganizationID,
		UserID:         user.ID,
		RoleID:         roleUUID,
	}); err != nil {
		return UserResponseDto{}, err
	}

	if err := audit.Record(ctx, qtx, audit.Event{
		OrganizationID: actor.OrganizationID,
		ActorID:        audit.Actor(actorID),
		Action:         "user.created",
		EntityType:     "user",
		EntityID:       user.ID,
		After:          user,
	}); err != nil {
		return UserResponseDto{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return UserResponseDto{}, err
	}
	return mapUserToResponse(user), nil
}

// GetUser returns a user only when the caller is that user or shares their org.
func (s *userService) GetUser(ctx context.Context, userID string, actorID string) (UserResponseDto, error) {
	if userID == actorID {
		return s.getByID(ctx, userID)
	}
	if _, err := authz.SameOrg(ctx, s.repo, actorID, userID); err != nil {
		return UserResponseDto{}, ErrAccessDenied
	}
	return s.getByID(ctx, userID)
}

func (s *userService) getByID(ctx context.Context, userID string) (UserResponseDto, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return UserResponseDto{}, appErrors.ErrInvalidUser
	}
	user, err := s.repo.GetUserByID(ctx, id)
	if err != nil {
		return UserResponseDto{}, appErrors.ErrUserNotFound
	}
	return mapUserToResponse(user), nil
}

// GetAllUsers lists only the caller's organization members.
func (s *userService) GetAllUsers(ctx context.Context, actorID string) ([]UserResponseDto, error) {
	actor, err := authz.GetMembership(ctx, s.repo, actorID)
	if err != nil {
		return nil, ErrAccessDenied
	}

	users, err := s.repo.ListUsersByOrg(ctx, actor.OrganizationID)
	if err != nil {
		return nil, err
	}

	response := make([]UserResponseDto, 0, len(users))
	for _, user := range users {
		response = append(response, mapUserToResponse(user))
	}
	return response, nil
}

func (s *userService) UpdateUser(ctx context.Context, userID string, dto UpdateUserDto, actorID string) (UserResponseDto, error) {
	targetUUID, err := uuid.Parse(userID)
	if err != nil {
		return UserResponseDto{}, appErrors.ErrInvalidUser
	}

	existingUser, err := s.repo.GetUserByID(ctx, targetUUID)
	if err != nil {
		return UserResponseDto{}, appErrors.ErrUserNotFound
	}

	self := userID == actorID

	if self {
		// Self-service profile updates cannot change identity or privilege.
		if dto.Email != nil || dto.RoleID != nil {
			return UserResponseDto{}, ErrAccessDenied
		}
	} else {
		actor, err := authz.SameOrg(ctx, s.repo, actorID, userID)
		if err != nil {
			return UserResponseDto{}, ErrAccessDenied
		}
		if !actor.IsAdmin() {
			return UserResponseDto{}, authz.ErrAdminRequired
		}
		targetMembership, err := s.repo.GetOrganizationMembershipByUserID(ctx, targetUUID)
		if err != nil {
			return UserResponseDto{}, ErrAccessDenied
		}
		if targetMembership.RoleName == "owner" && !actor.IsOwner() {
			return UserResponseDto{}, ErrOwnerProtected
		}
	}

	roleID := existingUser.RoleID
	var membershipOrg pgtype.UUID
	if dto.RoleID != nil {
		roleUUID, err := uuid.Parse(*dto.RoleID)
		if err != nil {
			return UserResponseDto{}, ErrInvalidRole
		}
		actorMembership, err := authz.GetMembership(ctx, s.repo, actorID)
		if err != nil {
			return UserResponseDto{}, ErrAccessDenied
		}
		role, err := authz.ResolveAssignableRole(ctx, s.repo, roleUUID, actorMembership.OrganizationID)
		if err != nil {
			return UserResponseDto{}, ErrInvalidRole
		}
		if role.Name == "owner" && !actorMembership.IsOwner() {
			return UserResponseDto{}, authz.ErrOwnerRequired
		}
		roleID = roleUUID
		membershipOrg = pgtype.UUID{Bytes: actorMembership.OrganizationID, Valid: true}
	}

	firstName := existingUser.FirstName
	if dto.FirstName != nil {
		firstName = *dto.FirstName
	}
	lastName := existingUser.LastName
	if dto.LastName != nil {
		lastName = *dto.LastName
	}
	email := existingUser.Email
	if dto.Email != nil {
		email = *dto.Email
	}
	phone := existingUser.Phone
	if dto.Phone != nil {
		phone = *dto.Phone
	}
	avatar := existingUser.AvatarUrl.String
	if dto.AvatarURL != nil {
		avatar = *dto.AvatarURL
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return UserResponseDto{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	qtx := s.repo.WithTx(tx)

	updatedUser, err := qtx.UpdateUser(ctx, repo.UpdateUserParams{
		ID:        targetUUID,
		FirstName: firstName,
		LastName:  lastName,
		Email:     email,
		Phone:     phone,
		RoleID:    roleID,
		AvatarUrl: pgtype.Text{String: avatar, Valid: avatar != ""},
	})
	if err != nil {
		return UserResponseDto{}, mapCreateError(err)
	}

	// Changing an email requires re-verification.
	if email != existingUser.Email {
		if _, err := qtx.UnverifyUserEmail(ctx, targetUUID); err != nil {
			return UserResponseDto{}, err
		}
	}

	if membershipOrg.Valid {
		if _, err := qtx.UpdateOrganizationMemberRole(ctx, repo.UpdateOrganizationMemberRoleParams{
			OrganizationID: membershipOrg.Bytes,
			UserID:         targetUUID,
			RoleID:         roleID,
		}); err != nil {
			return UserResponseDto{}, err
		}
	}

	orgID := audit.OrgOrPlatform(existingUser.OrganizationID)
	if err := audit.Record(ctx, qtx, audit.Event{
		OrganizationID: orgID,
		ActorID:        audit.Actor(actorID),
		Action:         "user.updated",
		EntityType:     "user",
		EntityID:       targetUUID,
		Before:         existingUser,
		After:          updatedUser,
	}); err != nil {
		return UserResponseDto{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return UserResponseDto{}, err
	}
	return mapUserToResponse(updatedUser), nil
}

func (s *userService) DeleteUser(ctx context.Context, userID string, actorID string) error {
	if userID == actorID {
		return ErrCannotDeleteSelf
	}
	targetUUID, err := uuid.Parse(userID)
	if err != nil {
		return appErrors.ErrInvalidUser
	}

	actor, err := authz.SameOrg(ctx, s.repo, actorID, userID)
	if err != nil {
		return ErrAccessDenied
	}
	if !actor.IsAdmin() {
		return authz.ErrAdminRequired
	}

	targetMembership, err := s.repo.GetOrganizationMembershipByUserID(ctx, targetUUID)
	if err != nil {
		return ErrAccessDenied
	}
	if targetMembership.RoleName == "owner" && !actor.IsOwner() {
		return ErrOwnerProtected
	}

	targetUser, err := s.repo.GetUserByID(ctx, targetUUID)
	if err != nil {
		return appErrors.ErrUserNotFound
	}
	if err := s.repo.DeleteUser(ctx, targetUUID); err != nil {
		return err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: audit.OrgOrPlatform(targetUser.OrganizationID),
		ActorID:        audit.Actor(actorID),
		Action:         "user.deleted",
		EntityType:     "user",
		EntityID:       targetUUID,
		Before:         targetUser,
	})
	return nil
}

func mapAuthzError(err error) error {
	switch {
	case errors.Is(err, authz.ErrNotMember):
		return ErrAccessDenied
	case errors.Is(err, authz.ErrAdminRequired), errors.Is(err, authz.ErrOwnerRequired):
		return err
	default:
		return ErrAccessDenied
	}
}

func mapCreateError(err error) error {
	if appErrors.IsUniqueViolation(err) {
		if appErrors.UniqueConstraint(err) == "users_phone_key" {
			return ErrPhoneExists
		}
		return appErrors.ErrEmailExists
	}
	return err
}

func mapUserToResponse(u repo.User) UserResponseDto {
	return UserResponseDto{
		ID:             u.ID.String(),
		FirstName:      u.FirstName,
		LastName:       u.LastName,
		Email:          u.Email,
		Phone:          u.Phone,
		RoleID:         u.RoleID.String(),
		OrganizationID: uuid.UUID(u.OrganizationID.Bytes).String(),
		AvatarURL:      u.AvatarUrl.String,
		IsActive:       u.IsActive,
		EmailVerified:  u.EmailVerified,
		CreatedAt:      u.CreatedAt.Time.String(),
		UpdatedAt:      u.UpdatedAt.Time.String(),
	}
}
