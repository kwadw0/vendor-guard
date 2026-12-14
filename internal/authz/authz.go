// Package authz centralizes tenant and role checks so every service applies
// the same rules: an authenticated user only reaches the organizations they
// belong to, and only owners/admins mutate org-wide resources.
package authz

import (
	"context"
	"errors"
	"strings"

	"preuvio/internal/repo"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

var (
	ErrNotMember        = errors.New("access denied: not an organization member")
	ErrAdminRequired    = errors.New("access denied: requires owner or admin role")
	ErrOwnerRequired    = errors.New("access denied: requires owner role")
	ErrReviewerRequired = errors.New("access denied: requires reviewer role")
	ErrInvalidRole      = errors.New("role does not belong to this organization")
)

// reservedRoleNames cannot be used by custom org roles: authorization checks
// compare role names, so allowing these would create privilege confusion.
var reservedRoleNames = map[string]struct{}{
	"owner":   {},
	"admin":   {},
	"member":  {},
	"manager": {},
	"viewer":  {},
}

// IsReservedRoleName reports whether name is reserved for built-in roles.
func IsReservedRoleName(name string) bool {
	_, ok := reservedRoleNames[strings.ToLower(strings.TrimSpace(name))]
	return ok
}

type Membership struct {
	OrganizationID uuid.UUID
	UserID         uuid.UUID
	RoleID         uuid.UUID
	RoleName       string
}

func (m Membership) IsAdmin() bool {
	return m.RoleName == "owner" || m.RoleName == "admin"
}

func (m Membership) IsOwner() bool {
	return m.RoleName == "owner"
}

// IsReviewer reports whether the member may act on submissions: owners,
// admins and managers review; members and viewers stay read-only.
func (m Membership) IsReviewer() bool {
	switch m.RoleName {
	case "owner", "admin", "manager":
		return true
	default:
		return false
	}
}

// GetMembership returns the caller's organization membership or ErrNotMember.
func GetMembership(ctx context.Context, q *repo.Queries, userID string) (Membership, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return Membership{}, ErrNotMember
	}
	row, err := q.GetOrganizationMembershipByUserID(ctx, uid)
	if err != nil {
		return Membership{}, ErrNotMember
	}
	return Membership{
		OrganizationID: row.OrganizationID,
		UserID:         row.UserID,
		RoleID:         row.RoleID,
		RoleName:       row.RoleName,
	}, nil
}

// OrgID returns the caller's organization as an optional SQL filter value.
// Users without a membership (partner users) get an invalid UUID, which hides
// org-owned rows while keeping the platform library visible.
func OrgID(ctx context.Context, q *repo.Queries, userID string) pgtype.UUID {
	m, err := GetMembership(ctx, q, userID)
	if err != nil {
		return pgtype.UUID{}
	}
	return pgtype.UUID{Bytes: m.OrganizationID, Valid: true}
}

// RequireAdmin returns the caller's membership when they are an owner or admin.
func RequireAdmin(ctx context.Context, q *repo.Queries, userID string) (Membership, error) {
	m, err := GetMembership(ctx, q, userID)
	if err != nil {
		return Membership{}, err
	}
	if !m.IsAdmin() {
		return Membership{}, ErrAdminRequired
	}
	return m, nil
}

// RequireReviewer returns the caller's membership when they may review
// submissions (owner, admin or manager).
func RequireReviewer(ctx context.Context, q *repo.Queries, userID string) (Membership, error) {
	m, err := GetMembership(ctx, q, userID)
	if err != nil {
		return Membership{}, err
	}
	if !m.IsReviewer() {
		return Membership{}, ErrReviewerRequired
	}
	return m, nil
}

// RequireOrgMember verifies the caller belongs to orgID (any role).
func RequireOrgMember(ctx context.Context, q *repo.Queries, userID string, orgID uuid.UUID) (Membership, error) {
	m, err := GetMembership(ctx, q, userID)
	if err != nil {
		return Membership{}, err
	}
	if m.OrganizationID != orgID {
		return Membership{}, ErrNotMember
	}
	return m, nil
}

// RequireOrgAdmin verifies the caller is an owner/admin of orgID.
func RequireOrgAdmin(ctx context.Context, q *repo.Queries, userID string, orgID uuid.UUID) (Membership, error) {
	m, err := RequireOrgMember(ctx, q, userID, orgID)
	if err != nil {
		return Membership{}, err
	}
	if !m.IsAdmin() {
		return Membership{}, ErrAdminRequired
	}
	return m, nil
}

// RequireOrgOwner verifies the caller is the owner of orgID.
func RequireOrgOwner(ctx context.Context, q *repo.Queries, userID string, orgID uuid.UUID) (Membership, error) {
	m, err := RequireOrgMember(ctx, q, userID, orgID)
	if err != nil {
		return Membership{}, err
	}
	if !m.IsOwner() {
		return Membership{}, ErrOwnerRequired
	}
	return m, nil
}

// SameOrg verifies actor and target share an organization. It returns the
// actor's membership so callers can check role authority in the same pass.
func SameOrg(ctx context.Context, q *repo.Queries, actorID, targetID string) (Membership, error) {
	actor, err := GetMembership(ctx, q, actorID)
	if err != nil {
		return Membership{}, err
	}
	targetUID, err := uuid.Parse(targetID)
	if err != nil {
		return Membership{}, ErrNotMember
	}
	target, err := q.GetOrganizationMembershipByUserID(ctx, targetUID)
	if err != nil || target.OrganizationID != actor.OrganizationID {
		return Membership{}, ErrNotMember
	}
	return actor, nil
}

// ResolveAssignableRole loads roleID and ensures it is either a built-in
// platform role or a role owned by orgID.
func ResolveAssignableRole(ctx context.Context, q *repo.Queries, roleID, orgID uuid.UUID) (repo.Role, error) {
	role, err := q.GetRoleByID(ctx, repo.GetRoleByIDParams{
		ID:             roleID,
		OrganizationID: orgID,
	})
	if err != nil {
		return repo.Role{}, ErrInvalidRole
	}
	if role.OrganizationID.Valid && role.OrganizationID.Bytes != orgID {
		return repo.Role{}, ErrInvalidRole
	}
	return role, nil
}

// CanViewTemplate reports whether userID may read a template. The platform
// library (organization_id IS NULL) is visible to any authenticated user; an
// org-owned template is visible only to that org's members.
func CanViewTemplate(ctx context.Context, q *repo.Queries, userID string, t repo.FormTemplate) bool {
	if !t.OrganizationID.Valid {
		return true
	}
	m, err := GetMembership(ctx, q, userID)
	return err == nil && m.OrganizationID == t.OrganizationID.Bytes
}

// RequireManageTemplate verifies userID may modify template-owned resources
// such as sections and fields. The platform library is read-only through the
// API; org-owned templates require an owner/admin of the owning org.
func RequireManageTemplate(ctx context.Context, q *repo.Queries, userID string, t repo.FormTemplate) error {
	if !t.OrganizationID.Valid {
		return ErrAdminRequired
	}
	m, err := RequireAdmin(ctx, q, userID)
	if err != nil {
		return err
	}
	if m.OrganizationID != t.OrganizationID.Bytes {
		return ErrNotMember
	}
	return nil
}
