package authz

import "testing"

func TestIsReservedRoleName(t *testing.T) {
	for _, name := range []string{"owner", "ADMIN", " Member ", "manager", "viewer"} {
		if !IsReservedRoleName(name) {
			t.Fatalf("%q should be reserved", name)
		}
	}
	for _, name := range []string{"auditor", "reviewer", "vendor-manager", ""} {
		if IsReservedRoleName(name) {
			t.Fatalf("%q should not be reserved", name)
		}
	}
}

func TestMembershipRoleChecks(t *testing.T) {
	tests := []struct {
		role    string
		isAdmin bool
		isOwner bool
	}{
		{role: "owner", isAdmin: true, isOwner: true},
		{role: "admin", isAdmin: true, isOwner: false},
		{role: "member", isAdmin: false, isOwner: false},
		{role: "auditor", isAdmin: false, isOwner: false},
	}
	for _, tc := range tests {
		m := Membership{RoleName: tc.role}
		if m.IsAdmin() != tc.isAdmin {
			t.Fatalf("%s: IsAdmin = %v, want %v", tc.role, m.IsAdmin(), tc.isAdmin)
		}
		if m.IsOwner() != tc.isOwner {
			t.Fatalf("%s: IsOwner = %v, want %v", tc.role, m.IsOwner(), tc.isOwner)
		}
	}
}
