package auth

import (
	"errors"
	"fmt"
)

// Role-assignment policy for admin invite/invitation endpoints: the
// requested role is always checked against the caller's privilege. App
// (auth.users) accounts may never receive "service_role" or "instance_admin"
// (a JWT with either bypasses admin-route role checks or is treated as a
// platform token); dashboard roles above dashboard_user require an
// instance-level caller. Dashboard invitations inherit the same hierarchy
// because the public accept endpoint applies their stored role.

var (
	// ErrInvalidInviteRole: the requested role is not assignable at all.
	ErrInvalidInviteRole = errors.New("invalid role")
	// ErrRoleEscalationForbidden: the role exists but the caller may not
	// grant it (privilege hierarchy violation).
	ErrRoleEscalationForbidden = errors.New("caller may not assign this role")
)

// validAppInviteRoles are the roles an instance-level caller may explicitly
// assign to an invited auth.users account.
var validAppInviteRoles = []string{"authenticated", "user", "tenant_admin", "admin"}

// tenantAdminAppInviteRoles are the roles a tenant_admin caller may assign to
// invited auth.users accounts (the two roles the admin UI offers for app
// users).
var tenantAdminAppInviteRoles = []string{"authenticated", "tenant_admin"}

// validPlatformInviteRoles mirrors the platform.users role CHECK constraint.
var validPlatformInviteRoles = []string{"instance_admin", "tenant_admin", "dashboard_user"}

// CallerIsInstanceLevel reports whether the caller holds instance-wide
// privileges: the platform instance_admin flag, or an admin-level role
// (dashboard instance_admin/admin, or an app-level admin).
func CallerIsInstanceLevel(callerRole string, isInstanceAdmin bool) bool {
	return isInstanceAdmin || callerRole == "instance_admin" || callerRole == "admin"
}

// AuthorizeInviteRole resolves the effective role for POST /admin/users/invite.
// An empty requested role defers to the service defaults.
func AuthorizeInviteRole(userType, callerRole string, callerIsInstanceAdmin bool, requestedRole string) (string, error) {
	instanceLevel := CallerIsInstanceLevel(callerRole, callerIsInstanceAdmin)
	switch userType {
	case "app":
		if requestedRole == "" {
			return "", nil
		}
		allowed := validAppInviteRoles
		if !instanceLevel {
			allowed = tenantAdminAppInviteRoles
		}
		if !containsRole(allowed, requestedRole) {
			if containsRole(validAppInviteRoles, requestedRole) {
				return "", fmt.Errorf("%w: %q", ErrRoleEscalationForbidden, requestedRole)
			}
			return "", fmt.Errorf("%w: %q is not assignable to app users", ErrInvalidInviteRole, requestedRole)
		}
		return requestedRole, nil
	case "platform":
		if requestedRole == "" {
			return "dashboard_user", nil
		}
		if !containsRole(validPlatformInviteRoles, requestedRole) {
			return "", fmt.Errorf("%w: %q is not a valid dashboard role", ErrInvalidInviteRole, requestedRole)
		}
		if requestedRole != "dashboard_user" && !instanceLevel {
			return "", fmt.Errorf("%w: only instance admins can invite %s users", ErrRoleEscalationForbidden, requestedRole)
		}
		return requestedRole, nil
	default:
		return "", fmt.Errorf("%w: unknown user type %q", ErrInvalidInviteRole, userType)
	}
}

// AuthorizeInvitationRole resolves the effective dashboard role for
// POST /admin/invitations. Only instance-level callers may mint privileged
// invitations; the stored role is applied by the public accept endpoint, so
// the gate runs at creation time (the accept path re-validates the inviter).
func AuthorizeInvitationRole(callerRole string, callerIsInstanceAdmin bool, requestedRole string) (string, error) {
	if requestedRole == "" {
		requestedRole = "dashboard_user"
	}
	if !containsRole(ValidDashboardRoles, requestedRole) {
		return "", fmt.Errorf("%w: %q is not a valid dashboard role", ErrInvalidInviteRole, requestedRole)
	}
	if requestedRole != "dashboard_user" && !CallerIsInstanceLevel(callerRole, callerIsInstanceAdmin) {
		return "", fmt.Errorf("%w: only instance admins can invite %s users", ErrRoleEscalationForbidden, requestedRole)
	}
	return requestedRole, nil
}

// ValidateInviteRole is the service-side allowlist for invited accounts —
// defense in depth against future callers skipping the handler gate.
func ValidateInviteRole(userType, role string) error {
	switch userType {
	case "app":
		if role == "" || containsRole(validAppInviteRoles, role) {
			return nil
		}
	case "platform":
		if containsRole(validPlatformInviteRoles, role) {
			return nil
		}
	}
	return fmt.Errorf("%w: %q for user type %q", ErrInvalidInviteRole, role, userType)
}

// ValidateManagedUserRole allowlists role values for admin role updates
// (PATCH /admin/users/:id/role). App accounts may never hold service_role or
// instance_admin roles; dashboard accounts are bounded by their CHECK set.
func ValidateManagedUserRole(userType, role string) error {
	return ValidateInviteRole(userType, role)
}

// InvitationRequiresAdminApproval reports whether an invitation role grants
// administrative dashboard access. AcceptInvitation must re-check the current
// inviter before applying such a role: the accept endpoint is public and the
// invitation may be hours old.
func InvitationRequiresAdminApproval(role string) bool {
	return role == "instance_admin" || role == "tenant_admin"
}

func containsRole(roles []string, role string) bool {
	for _, r := range roles {
		if r == role {
			return true
		}
	}
	return false
}
