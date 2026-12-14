package partners

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"preuvio/auth/jwt"
	"preuvio/internal/audit"
	"preuvio/internal/authz"
	"preuvio/internal/repo"
	"preuvio/mail"
	"preuvio/utils"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	ErrInvitationNotFound    = errors.New("invitation not found or expired")
	ErrInvitationExpired     = errors.New("invitation has expired")
	ErrInvitationAlreadyUsed = errors.New("invitation already accepted")
	ErrPartnerMismatch       = errors.New("partner does not belong to your organization")
	ErrPartnerUserExists     = errors.New("a user with this email already belongs to an organization")
	ErrRoleNotAssignable     = errors.New("owner and admin roles cannot be assigned to partner users")
)

type InviteService interface {
	InviteUser(ctx context.Context, partnerID, invitedByUserID string, dto InvitePartnerUserDto) (InvitationResponse, error)
	AcceptInvitation(ctx context.Context, dto AcceptInviteDto) (*TokenResponse, error)
	GetInvitationsByPartner(ctx context.Context, partnerID, userID string) ([]InvitationResponse, error)
}

type inviteService struct {
	repo      *repo.Queries
	jwtSecret string
	mailer    mail.Mailer
}

func NewInviteService(r *repo.Queries, jwtSecret string, mailers ...mail.Mailer) InviteService {
	s := &inviteService{repo: r, jwtSecret: jwtSecret}
	if len(mailers) > 0 {
		s.mailer = mailers[0]
	}
	return s
}

func generateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *inviteService) InviteUser(ctx context.Context, partnerID, invitedByUserID string, dto InvitePartnerUserDto) (InvitationResponse, error) {
	partnerUUID, err := uuid.Parse(partnerID)
	if err != nil {
		return InvitationResponse{}, err
	}

	invitedByUUID, err := uuid.Parse(invitedByUserID)
	if err != nil {
		return InvitationResponse{}, err
	}

	roleUUID, err := uuid.Parse(dto.RoleID)
	if err != nil {
		return InvitationResponse{}, err
	}

	// Verify the inviter belongs to the partner's organization first, so we
	// can validate the role against that tenant.
	inviterOrg, err := s.repo.GetOrganizationByUserID(ctx, invitedByUUID)
	if err != nil {
		return InvitationResponse{}, errors.New("only organization members can invite partner users")
	}

	// Partner users are external: never hand them an org-management role or a
	// role owned by another organization.
	role, err := authz.ResolveAssignableRole(ctx, s.repo, roleUUID, inviterOrg.ID)
	if err != nil {
		return InvitationResponse{}, ErrRoleNotAssignable
	}
	if role.Name == "owner" || role.Name == "admin" {
		return InvitationResponse{}, ErrRoleNotAssignable
	}

	partner, err := s.repo.GetPartnerById(ctx, partnerUUID)
	if err != nil {
		return InvitationResponse{}, ErrPartnerMismatch
	}

	if partner.OrganizationID != inviterOrg.ID {
		return InvitationResponse{}, ErrPartnerMismatch
	}

	token, err := generateToken()
	if err != nil {
		return InvitationResponse{}, err
	}

	// Supersede older pending invites for the same partner+email so the
	// list never shows stale "pending" rows alongside the live one.
	_ = s.repo.ExpireSupersededPartnerInvitations(ctx, repo.ExpireSupersededPartnerInvitationsParams{
		PartnerID: partnerUUID,
		Email:     dto.Email,
		ID:        uuid.Nil,
	})

	expiresAt := time.Now().Add(7 * 24 * time.Hour)

	invitation, err := s.repo.CreatePartnerInvitation(ctx, repo.CreatePartnerInvitationParams{
		PartnerID: partnerUUID,
		Email:     dto.Email,
		Token:     token,
		InvitedBy: invitedByUUID,
		RoleID:    roleUUID,
		ExpiresAt: pgtype.Timestamptz{Time: expiresAt, Valid: true},
	})
	if err != nil {
		return InvitationResponse{}, err
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: inviterOrg.ID,
		ActorID:        invitedByUUID,
		Action:         "partner.invite.created",
		EntityType:     "partner_invitation",
		EntityID:       invitation.ID,
		After: map[string]any{
			"partner_id": partnerUUID,
			"email":      dto.Email,
			"role_id":    roleUUID,
			"expires_at": expiresAt,
		},
	})
	// Invitation link via email (best-effort: never fail invite on mail error)
	if s.mailer != nil {
		if err := s.mailer.SendPartnerInviteEmail(ctx, dto.Email, partner.Name, token); err != nil {
			slog.Warn("failed to queue partner invite email", "email", dto.Email, "partner_id", partnerID, "error", err)
		}
	}
	return mapInvitationToResponse(invitation), nil
}

func (s *inviteService) AcceptInvitation(ctx context.Context, dto AcceptInviteDto) (*TokenResponse, error) {
	invitation, err := s.repo.GetPartnerInvitationByToken(ctx, dto.Token)
	if err != nil {
		return nil, ErrInvitationNotFound
	}

	if invitation.Status != "pending" {
		if invitation.Status == "accepted" {
			return nil, ErrInvitationAlreadyUsed
		}
		return nil, ErrInvitationNotFound
	}

	if invitation.ExpiresAt.Time.Before(time.Now()) {
		_, _ = s.repo.UpdatePartnerInvitationStatus(ctx, repo.UpdatePartnerInvitationStatusParams{
			ID:     invitation.ID,
			Status: "expired",
		})
		return nil, ErrInvitationExpired
	}

	// Check if user already exists with this email
	existingUser, err := s.repo.GetUserByEmail(ctx, invitation.Email)
	if err == nil {
		if existingUser.OrganizationID.Valid {
			return nil, ErrPartnerUserExists
		}
		if existingUser.PartnerID.Valid {
			return nil, errors.New("a user with this email already belongs to a partner")
		}
	}

	hashPass, err := utils.HashPassword(dto.Password)
	if err != nil {
		return nil, err
	}

	var user repo.User

	partnerUUID := pgtype.UUID{Bytes: invitation.PartnerID, Valid: true}

	if existingUser.ID != uuid.Nil {
		// Link existing user to partner
		user, err = s.repo.UpdateUserPartner(ctx, repo.UpdateUserPartnerParams{
			ID:        existingUser.ID,
			PartnerID: partnerUUID,
		})
		if err != nil {
			return nil, err
		}
	} else {
		// Create new user
		user, err = s.repo.CreateUser(ctx, repo.CreateUserParams{
			FirstName: dto.FirstName,
			LastName:  dto.LastName,
			Email:     invitation.Email,
			Password:  hashPass,
			Phone:     dto.Phone,
			RoleID:    invitation.RoleID,
		})
		if err != nil {
			return nil, err
		}
		// Link user to partner
		user, err = s.repo.UpdateUserPartner(ctx, repo.UpdateUserPartnerParams{
			ID:        user.ID,
			PartnerID: partnerUUID,
		})
		if err != nil {
			return nil, err
		}
	}

	// Mark invitation as accepted
	_, err = s.repo.UpdatePartnerInvitationStatus(ctx, repo.UpdatePartnerInvitationStatusParams{
		ID:     invitation.ID,
		Status: "accepted",
	})
	if err != nil {
		return nil, err
	}

	// First accepted invitation onboards the vendor: pending -> active.
	// Best-effort so a status write can never fail the accept itself.
	// Suspended/inactive vendors are never auto-reactivated.
	partner, partnerErr := s.repo.GetPartnerById(ctx, invitation.PartnerID)
	if partnerErr == nil {
		if partner.Status.Valid && string(partner.Status.PartnerStatus) == "pending" {
			if _, sErr := s.repo.UpdatePartnerStatus(ctx, repo.UpdatePartnerStatusParams{
				ID: invitation.PartnerID,
				Status: repo.NullPartnerStatus{
					PartnerStatus: repo.PartnerStatusActive,
					Valid:         true,
				},
			}); sErr != nil {
				slog.Warn("failed to auto-activate partner on invite accept",
					"partner_id", invitation.PartnerID.String(), "error", sErr)
			}
		}
	}

	// Expire any other pending invites for the same partner+email —
	// otherwise the list keeps showing stale "pending" rows next to this one.
	_ = s.repo.ExpireSupersededPartnerInvitations(ctx, repo.ExpireSupersededPartnerInvitationsParams{
		PartnerID: invitation.PartnerID,
		Email:     invitation.Email,
		ID:        invitation.ID,
	})

	// Generate JWT tokens
	tokens, err := jwt.GenerateTokenPair(user.ID.String(), user.RoleID.String(), s.jwtSecret, 15, 7)
	if err != nil {
		return nil, err
	}

	// Save refresh token
	_, err = s.repo.UpdateUserRefreshToken(ctx, repo.UpdateUserRefreshTokenParams{
		ID: user.ID,
		RefreshToken: pgtype.Text{
			String: tokens.RefreshToken,
			Valid:  true,
		},
		RefreshTokenExpiresAt: pgtype.Timestamptz{
			Time:  tokens.RefreshExp,
			Valid: true,
		},
	})
	if err != nil {
		return nil, err
	}

	orgID := audit.PlatformOrganizationID
	if partnerErr == nil {
		orgID = partner.OrganizationID
	}
	audit.Try(ctx, audit.Event{
		OrganizationID: orgID,
		ActorID:        user.ID,
		Action:         "partner.invite.accepted",
		EntityType:     "user",
		EntityID:       user.ID,
		After: map[string]any{
			"partner_id": invitation.PartnerID,
			"email":      invitation.Email,
		},
	})

	return &TokenResponse{
		AccessToken:  tokens.AccessToken,
		RefreshToken: tokens.RefreshToken,
	}, nil
}

func (s *inviteService) GetInvitationsByPartner(ctx context.Context, partnerID, userID string) ([]InvitationResponse, error) {
	partnerUUID, err := uuid.Parse(partnerID)
	if err != nil {
		return nil, err
	}

	userUUID, err := uuid.Parse(userID)
	if err != nil {
		return nil, err
	}

	org, err := s.repo.GetOrganizationByUserID(ctx, userUUID)
	if err != nil {
		return nil, ErrAccessDenied
	}

	partner, err := s.repo.GetPartnerById(ctx, partnerUUID)
	if err != nil {
		return nil, err
	}

	if partner.OrganizationID != org.ID {
		return nil, ErrAccessDenied
	}

	invitations, err := s.repo.GetPartnerInvitationsByPartner(ctx, partnerUUID)
	if err != nil {
		return nil, err
	}

	response := make([]InvitationResponse, 0, len(invitations))
	for _, inv := range invitations {
		response = append(response, mapInvitationToResponse(inv))
	}
	return response, nil
}

func mapInvitationToResponse(inv repo.PartnerInvitation) InvitationResponse {
	return InvitationResponse{
		ID:        inv.ID.String(),
		PartnerID: inv.PartnerID.String(),
		Email:     inv.Email,
		RoleID:    inv.RoleID.String(),
		Status:    inv.Status,
		ExpiresAt: inv.ExpiresAt.Time.Format(time.RFC3339),
		CreatedAt: inv.CreatedAt.Time.Format(time.RFC3339),
	}
}
