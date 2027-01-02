package auth

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Regression tests: role assignment on the admin invite/invitation
// endpoints must always be compared against the caller's privilege.

func TestAuthorizeInviteRole_AppUsers(t *testing.T) {
	tests := []struct {
		name          string
		callerRole    string
		instanceAdmin bool
		requested     string
		want          string
		wantForbidden bool
		wantInvalid   bool
	}{
		// A tenant_admin may only invite plain users and tenant-scoped admins
		// (the two roles the admin UI offers for app users).
		{name: "tenant admin invites default", callerRole: "tenant_admin", requested: "", want: ""},
		{name: "tenant admin invites authenticated", callerRole: "tenant_admin", requested: "authenticated", want: "authenticated"},
		{name: "tenant admin invites app tenant_admin", callerRole: "tenant_admin", requested: "tenant_admin", want: "tenant_admin"},
		{name: "tenant admin cannot invite admin", callerRole: "tenant_admin", requested: "admin", wantForbidden: true},
		{name: "tenant admin cannot invite service_role", callerRole: "tenant_admin", requested: "service_role", wantInvalid: true},
		{name: "tenant admin cannot invite instance_admin", callerRole: "tenant_admin", requested: "instance_admin", wantInvalid: true},
		{name: "tenant admin cannot invite unknown role", callerRole: "tenant_admin", requested: "superadmin", wantInvalid: true},

		// Instance-level callers may grant the remaining app roles, but never
		// service_role or instance_admin: a JWT minted with either bypasses
		// admin-route role checks or is mistaken for a platform token.
		{name: "instance admin invites default", callerRole: "instance_admin", instanceAdmin: true, requested: "", want: ""},
		{name: "instance admin invites authenticated", callerRole: "instance_admin", instanceAdmin: true, requested: "authenticated", want: "authenticated"},
		{name: "instance admin invites tenant_admin", callerRole: "instance_admin", instanceAdmin: true, requested: "tenant_admin", want: "tenant_admin"},
		{name: "app admin caller invites admin", callerRole: "admin", requested: "admin", want: "admin"},
		{name: "instance admin cannot invite service_role", callerRole: "instance_admin", instanceAdmin: true, requested: "service_role", wantInvalid: true},
		{name: "instance admin cannot invite instance_admin", callerRole: "instance_admin", instanceAdmin: true, requested: "instance_admin", wantInvalid: true},
		{name: "instance admin cannot invite unknown role", callerRole: "instance_admin", instanceAdmin: true, requested: "superadmin", wantInvalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := AuthorizeInviteRole("app", tt.callerRole, tt.instanceAdmin, tt.requested)
			if tt.wantForbidden {
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrRoleEscalationForbidden)
				return
			}
			if tt.wantInvalid {
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrInvalidInviteRole)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAuthorizeInviteRole_PlatformUsers(t *testing.T) {
	tests := []struct {
		name          string
		callerRole    string
		instanceAdmin bool
		requested     string
		want          string
		wantForbidden bool
		wantInvalid   bool
	}{
		// A tenant_admin may only invite dashboard_user accounts (finding #4:
		// the empty role previously defaulted to instance_admin).
		{name: "tenant admin invites default", callerRole: "tenant_admin", requested: "", want: "dashboard_user"},
		{name: "tenant admin invites dashboard_user", callerRole: "tenant_admin", requested: "dashboard_user", want: "dashboard_user"},
		{name: "tenant admin cannot invite instance_admin", callerRole: "tenant_admin", requested: "instance_admin", wantForbidden: true},
		{name: "tenant admin cannot invite tenant_admin", callerRole: "tenant_admin", requested: "tenant_admin", wantForbidden: true},
		{name: "tenant admin cannot invite unknown role", callerRole: "tenant_admin", requested: "superadmin", wantInvalid: true},

		// Instance-level callers may mint any dashboard role.
		{name: "instance admin invites instance_admin", callerRole: "instance_admin", instanceAdmin: true, requested: "instance_admin", want: "instance_admin"},
		{name: "instance admin invites tenant_admin", callerRole: "instance_admin", instanceAdmin: true, requested: "tenant_admin", want: "tenant_admin"},
		{name: "instance admin invites default", callerRole: "instance_admin", instanceAdmin: true, requested: "", want: "dashboard_user"},
		{name: "instance admin cannot invite unknown role", callerRole: "instance_admin", instanceAdmin: true, requested: "service_role", wantInvalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := AuthorizeInviteRole("platform", tt.callerRole, tt.instanceAdmin, tt.requested)
			if tt.wantForbidden {
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrRoleEscalationForbidden)
				return
			}
			if tt.wantInvalid {
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrInvalidInviteRole)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestAuthorizeInviteRole_UnknownUserType(t *testing.T) {
	_, err := AuthorizeInviteRole("widget", "instance_admin", true, "authenticated")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrInvalidInviteRole)
}

func TestAuthorizeInvitationRole(t *testing.T) {
	tests := []struct {
		name          string
		callerRole    string
		instanceAdmin bool
		requested     string
		want          string
		wantForbidden bool
		wantInvalid   bool
	}{
		// Finding #2/#3: the previous gate blocked tenant_admin invitations
		// from non-instance-admins but let the same callers mint
		// instance_admin invitations. The hierarchy is now enforced.
		{name: "tenant admin cannot mint instance_admin", callerRole: "tenant_admin", requested: "instance_admin", wantForbidden: true},
		{name: "tenant admin cannot mint tenant_admin", callerRole: "tenant_admin", requested: "tenant_admin", wantForbidden: true},
		{name: "tenant admin defaults to dashboard_user", callerRole: "tenant_admin", requested: "", want: "dashboard_user"},
		{name: "tenant admin mints dashboard_user", callerRole: "tenant_admin", requested: "dashboard_user", want: "dashboard_user"},
		{name: "app tenant_admin caller cannot mint instance_admin", callerRole: "tenant_admin", requested: "instance_admin", wantForbidden: true},

		{name: "instance admin mints instance_admin", callerRole: "instance_admin", instanceAdmin: true, requested: "instance_admin", want: "instance_admin"},
		{name: "instance admin mints tenant_admin", callerRole: "instance_admin", instanceAdmin: true, requested: "tenant_admin", want: "tenant_admin"},
		{name: "instance admin defaults to dashboard_user", callerRole: "instance_admin", instanceAdmin: true, requested: "", want: "dashboard_user"},
		{name: "app admin caller mints tenant_admin", callerRole: "admin", requested: "tenant_admin", want: "tenant_admin"},
		{name: "instance admin cannot mint unknown role", callerRole: "instance_admin", instanceAdmin: true, requested: "service_role", wantInvalid: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := AuthorizeInvitationRole(tt.callerRole, tt.instanceAdmin, tt.requested)
			if tt.wantForbidden {
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrRoleEscalationForbidden)
				return
			}
			if tt.wantInvalid {
				require.Error(t, err)
				assert.ErrorIs(t, err, ErrInvalidInviteRole)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestValidateInviteRole_ServiceSide(t *testing.T) {
	// Defense in depth: the service rejects privileged or unknown roles for
	// auth.users accounts even if a future caller skips the handler gate.
	assert.NoError(t, ValidateInviteRole("app", "authenticated"))
	assert.NoError(t, ValidateInviteRole("app", "tenant_admin"))
	assert.NoError(t, ValidateInviteRole("app", ""))
	assert.ErrorIs(t, ValidateInviteRole("app", "service_role"), ErrInvalidInviteRole)
	assert.ErrorIs(t, ValidateInviteRole("app", "instance_admin"), ErrInvalidInviteRole)
	assert.ErrorIs(t, ValidateInviteRole("app", "superadmin"), ErrInvalidInviteRole)

	assert.NoError(t, ValidateInviteRole("platform", "instance_admin"))
	assert.NoError(t, ValidateInviteRole("platform", "tenant_admin"))
	assert.NoError(t, ValidateInviteRole("platform", "dashboard_user"))
	assert.ErrorIs(t, ValidateInviteRole("platform", "service_role"), ErrInvalidInviteRole)
}

func TestValidateManagedUserRole_UpdateUserRole(t *testing.T) {
	assert.NoError(t, ValidateManagedUserRole("app", "authenticated"))
	assert.NoError(t, ValidateManagedUserRole("app", "admin"))
	assert.ErrorIs(t, ValidateManagedUserRole("app", "service_role"), ErrInvalidInviteRole)
	assert.ErrorIs(t, ValidateManagedUserRole("app", "instance_admin"), ErrInvalidInviteRole)

	assert.NoError(t, ValidateManagedUserRole("platform", "dashboard_user"))
	assert.NoError(t, ValidateManagedUserRole("platform", "tenant_admin"))
	assert.NoError(t, ValidateManagedUserRole("platform", "instance_admin"))
	assert.ErrorIs(t, ValidateManagedUserRole("platform", "service_role"), ErrInvalidInviteRole)
}

func TestInvitationRequiresAdminApproval(t *testing.T) {
	assert.True(t, InvitationRequiresAdminApproval("instance_admin"))
	assert.True(t, InvitationRequiresAdminApproval("tenant_admin"))
	assert.False(t, InvitationRequiresAdminApproval("dashboard_user"))
	assert.False(t, InvitationRequiresAdminApproval(""))
}

func TestValidateDashboardRole_IncludesDashboardUser(t *testing.T) {
	// dashboard_user is a valid dashboard role (platform.sql CHECK); the
	// invitation allowlist must accept it so tenant_admins can invite
	// read-only dashboard users.
	require.NoError(t, ValidateDashboardRole("dashboard_user"))
	require.Error(t, ValidateDashboardRole("service_role"))
	require.Error(t, ValidateDashboardRole(""))
}

func TestCallerIsInstanceLevel(t *testing.T) {
	assert.True(t, CallerIsInstanceLevel("instance_admin", false))
	assert.True(t, CallerIsInstanceLevel("admin", false))
	assert.True(t, CallerIsInstanceLevel("dashboard_user", true))
	assert.False(t, CallerIsInstanceLevel("tenant_admin", false))
	assert.False(t, CallerIsInstanceLevel("", false))
}

func TestErrRoleSentinels(t *testing.T) {
	assert.True(t, errors.Is(ErrInvalidInviteRole, ErrInvalidInviteRole))
	assert.True(t, errors.Is(ErrRoleEscalationForbidden, ErrRoleEscalationForbidden))
	assert.NotErrorIs(t, ErrInvalidInviteRole, ErrRoleEscalationForbidden)
}
