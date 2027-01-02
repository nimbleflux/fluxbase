package api

import (
	"errors"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/nimbleflux/fluxbase/internal/auth"
	apperrors "github.com/nimbleflux/fluxbase/internal/errors"
	"github.com/nimbleflux/fluxbase/internal/middleware"
)

type UserManagementHandler struct {
	userMgmtService *auth.UserManagementService
	authService     *auth.Service
}

func NewUserManagementHandler(userMgmtService *auth.UserManagementService, authService *auth.Service) *UserManagementHandler {
	return &UserManagementHandler{
		userMgmtService: userMgmtService,
		authService:     authService,
	}
}

func (h *UserManagementHandler) requireService(c fiber.Ctx) error {
	if h.userMgmtService == nil {
		return fiber.NewError(fiber.StatusServiceUnavailable, "User management service not initialized")
	}
	return nil
}

func (h *UserManagementHandler) ListUsers(c fiber.Ctx) error {
	const defaultLimit = 100
	const maxLimit = 1000

	excludeAdmins := fiber.Query[bool](c, "exclude_admins", false)
	search := c.Query("search", "")
	limit := fiber.Query[int](c, "limit", defaultLimit)
	offset := fiber.Query[int](c, "offset", 0)
	userType := c.Query("type", "app")

	limit, offset = NormalizePaginationParams(limit, offset, defaultLimit, maxLimit)

	if err := h.requireService(c); err != nil {
		return err
	}

	users, err := h.userMgmtService.ListEnrichedUsers(c.RequestCtx(), userType, userTenantScope(c))
	if err != nil {
		return SendInternalError(c, "Failed to list users")
	}

	if users == nil {
		users = []*auth.EnrichedUser{}
	}

	filteredUsers := users

	if excludeAdmins {
		nonAdminUsers := make([]*auth.EnrichedUser, 0)
		for _, user := range filteredUsers {
			if user.Role != "admin" {
				nonAdminUsers = append(nonAdminUsers, user)
			}
		}
		filteredUsers = nonAdminUsers
	}

	if search != "" {
		searchLower := strings.ToLower(search)
		searchResults := make([]*auth.EnrichedUser, 0)
		for _, user := range filteredUsers {
			emailLower := strings.ToLower(user.Email)
			if strings.Contains(emailLower, searchLower) {
				searchResults = append(searchResults, user)
			}
		}
		filteredUsers = searchResults
	}

	total := len(filteredUsers)

	if offset >= len(filteredUsers) {
		filteredUsers = []*auth.EnrichedUser{}
	} else {
		filteredUsers = filteredUsers[offset:]
	}

	if len(filteredUsers) > limit {
		filteredUsers = filteredUsers[:limit]
	}

	return apperrors.SendPaginated(c, "users", filteredUsers, total, limit, offset)
}

// userTenantScope is the tenant that user listings and lookups are scoped to:
// the request's tenant, except for an instance admin working in the default
// tenant, who sees every user. The lookups themselves run with the service
// role, so this is what keeps a tenant admin to their own tenant's users.
func userTenantScope(c fiber.Ctx) string {
	tenantID := middleware.GetTenantID(c)
	tenantSource, _ := c.Locals("tenant_source").(string)
	isInstanceAdmin, _ := c.Locals("is_instance_admin").(bool)
	isDefaultTenant, _ := c.Locals("is_default_tenant").(bool)

	if isInstanceAdmin && (tenantSource == "default" || isDefaultTenant) {
		return ""
	}
	return tenantID
}

func (h *UserManagementHandler) GetUserByID(c fiber.Ctx) error {
	userID := c.Params("id")
	userType := c.Query("type", "app")

	if err := uuid.Validate(userID); err != nil {
		return SendBadRequest(c, "User id must be a UUID", "INVALID_USER_ID")
	}
	if err := h.requireService(c); err != nil {
		return err
	}

	user, err := h.userMgmtService.GetEnrichedUserByIDForTenant(c.RequestCtx(), userID, userType, userTenantScope(c))
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return SendNotFound(c, "User not found")
		}
		return SendInternalError(c, "Failed to get user")
	}

	return c.JSON(user)
}

func (h *UserManagementHandler) InviteUser(c fiber.Ctx) error {
	var req auth.InviteUserRequest
	if err := ParseBody(c, &req); err != nil {
		return err
	}

	userType := c.Query("type", "app")

	// Role assignment is gated by the caller's privilege; runs before
	// requireService so the policy holds regardless of service availability.
	inviterRole, _ := GetUserRole(c)
	isInstanceAdmin := IsInstanceAdmin(c)
	effectiveRole, err := auth.AuthorizeInviteRole(userType, inviterRole, isInstanceAdmin, req.Role)
	if err != nil {
		if errors.Is(err, auth.ErrRoleEscalationForbidden) {
			return SendForbidden(c, err.Error(), ErrCodeInsufficientPermissions)
		}
		return SendBadRequest(c, err.Error(), ErrCodeInvalidRole)
	}
	req.Role = effectiveRole

	// Instance-level callers may target any tenant; everyone else is bound
	// to their own tenant context.
	if req.TenantID == "" || !auth.CallerIsInstanceLevel(inviterRole, isInstanceAdmin) {
		req.TenantID = middleware.GetTenantID(c)
	}

	if err := h.requireService(c); err != nil {
		return err
	}

	resp, err := h.userMgmtService.InviteUser(c.RequestCtx(), req, userType)
	if err != nil {
		return SendInternalError(c, "Failed to invite user")
	}

	return c.Status(fiber.StatusCreated).JSON(resp)
}

func (h *UserManagementHandler) DeleteUser(c fiber.Ctx) error {
	userID := c.Params("id")
	userType := c.Query("type", "app")

	if err := h.requireService(c); err != nil {
		return err
	}

	err := h.userMgmtService.DeleteUser(c.RequestCtx(), userID, userType)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return SendNotFound(c, "User not found")
		}
		return SendInternalError(c, "Failed to delete user")
	}

	return c.Status(fiber.StatusOK).JSON(fiber.Map{
		"message": "User deleted successfully",
	})
}

func (h *UserManagementHandler) UpdateUserRole(c fiber.Ctx) error {
	userID := c.Params("id")
	userType := c.Query("type", "app")

	var req struct {
		Role string `json:"role"`
	}
	if err := ParseBody(c, &req); err != nil {
		return err
	}

	if err := h.requireService(c); err != nil {
		return err
	}

	user, err := h.userMgmtService.UpdateUserRole(c.RequestCtx(), userID, req.Role, userType)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return SendNotFound(c, "User not found")
		}
		return SendInternalError(c, "Failed to update user role")
	}

	return c.JSON(user)
}

func (h *UserManagementHandler) UpdateUser(c fiber.Ctx) error {
	userID := c.Params("id")
	userType := c.Query("type", "app")

	var req auth.UpdateAdminUserRequest
	if err := ParseBody(c, &req); err != nil {
		return err
	}

	// Defense in depth (#401): role changes are a privilege-escalation vector.
	// The underlying update runs with elevated privileges and no tenant
	// predicate, so only instance-level administrators may pass a role here —
	// the route configuration restricts this endpoint to the same roles, but
	// the guard must not depend on route config staying put. Role changes for
	// other principals go through PATCH /users/:id/role.
	if req.Role != nil {
		userRole, _ := c.Locals("user_role").(string)
		if userRole != "admin" && userRole != "instance_admin" {
			return SendForbidden(c, "Only instance-level administrators can change user roles", ErrCodeAccessDenied)
		}
	}

	if err := h.requireService(c); err != nil {
		return err
	}

	user, err := h.userMgmtService.UpdateUser(c.RequestCtx(), userID, req, userType)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return SendNotFound(c, "User not found")
		}
		return SendInternalError(c, "Failed to update user")
	}

	return c.JSON(user)
}

func (h *UserManagementHandler) ResetUserPassword(c fiber.Ctx) error {
	userID := c.Params("id")
	userType := c.Query("type", "app")

	if err := h.requireService(c); err != nil {
		return err
	}

	result, err := h.userMgmtService.ResetUserPassword(c.RequestCtx(), userID, userType)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return SendNotFound(c, "User not found")
		}
		return SendInternalError(c, "Failed to reset user password")
	}

	return c.JSON(fiber.Map{
		"message": result,
	})
}

func (h *UserManagementHandler) LockUser(c fiber.Ctx) error {
	userID := c.Params("id")
	userType := c.Query("type", "app")

	if err := h.requireService(c); err != nil {
		return err
	}

	err := h.userMgmtService.LockUser(c.RequestCtx(), userID, userType)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return SendNotFound(c, "User not found")
		}
		return SendInternalError(c, "Failed to lock user")
	}

	return apperrors.SendSuccess(c, "User account locked successfully")
}

func (h *UserManagementHandler) UnlockUser(c fiber.Ctx) error {
	userID := c.Params("id")
	userType := c.Query("type", "app")

	if err := h.requireService(c); err != nil {
		return err
	}

	err := h.userMgmtService.UnlockUser(c.RequestCtx(), userID, userType)
	if err != nil {
		if errors.Is(err, auth.ErrUserNotFound) {
			return SendNotFound(c, "User not found")
		}
		return SendInternalError(c, "Failed to unlock user")
	}

	return apperrors.SendSuccess(c, "User account unlocked successfully")
}

// fiber:context-methods migrated
