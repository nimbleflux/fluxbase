package api

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"

	"github.com/nimbleflux/fluxbase/internal/auth"
	apperrors "github.com/nimbleflux/fluxbase/internal/errors"
	"github.com/nimbleflux/fluxbase/internal/middleware"
)

type ClientKeyHandler struct {
	clientKeyService *auth.ClientKeyService
}

func NewClientKeyHandler(clientKeyService *auth.ClientKeyService) *ClientKeyHandler {
	return &ClientKeyHandler{
		clientKeyService: clientKeyService,
	}
}

type CreateClientKeyRequest struct {
	Name               string     `json:"name"`
	Description        *string    `json:"description,omitempty"`
	Scopes             []string   `json:"scopes"`
	RateLimitPerMinute int        `json:"rate_limit_per_minute"`
	ExpiresAt          *time.Time `json:"expires_at,omitempty"`
}

type UpdateClientKeyRequest struct {
	Name               *string  `json:"name,omitempty"`
	Description        *string  `json:"description,omitempty"`
	Scopes             []string `json:"scopes,omitempty"`
	RateLimitPerMinute *int     `json:"rate_limit_per_minute,omitempty"`
}

func (h *ClientKeyHandler) requireService(c fiber.Ctx) error {
	if h.clientKeyService == nil {
		return fiber.NewError(fiber.StatusServiceUnavailable, "Client key service not initialized")
	}
	return nil
}

// ownerFilter returns the caller's user id for ownership-scoped mutations,
// or nil for instance-level callers (same privilege model as ListClientKeys).
// Non-admin callers without a user identity are refused.
func (h *ClientKeyHandler) ownerFilter(c fiber.Ctx) (*uuid.UUID, error) {
	role, _ := c.Locals("user_role").(string)
	switch role {
	case "admin", "instance_admin", "service_role", "tenant_service":
		return nil, nil
	}
	userID, err := uuid.Parse(middleware.GetUserID(c))
	if err != nil {
		return nil, fiber.NewError(fiber.StatusForbidden, "Client keys are user-scoped; a user identity is required")
	}
	return &userID, nil
}

func (h *ClientKeyHandler) CreateClientKey(c fiber.Ctx) error {
	var req CreateClientKeyRequest
	if err := ParseBody(c, &req); err != nil {
		return err
	}

	if req.Name == "" {
		return SendMissingField(c, "Name")
	}

	if err := h.requireService(c); err != nil {
		return err
	}

	// App users get keys bound to their auth.users identity; dashboard
	// platform admins keep the legacy unbound mint (their id references
	// platform.users, which client_keys.user_id cannot reference); other
	// identity-less principals are refused.
	var userIDPtr *uuid.UUID
	if c.Locals("session_id") != nil {
		userID, err := uuid.Parse(middleware.GetUserID(c))
		if err != nil {
			return SendInvalidID(c, "user ID")
		}
		userIDPtr = &userID
	} else {
		role, _ := c.Locals("user_role").(string)
		switch role {
		case "admin", "instance_admin", "tenant_admin", "dashboard_user":
		default:
			return SendForbidden(c, "Client keys require a user identity", ErrCodeAccessDenied)
		}
	}

	clientKey, err := h.clientKeyService.GenerateClientKey(
		c.RequestCtx(),
		req.Name,
		req.Description,
		userIDPtr,
		req.Scopes,
		req.RateLimitPerMinute,
		req.ExpiresAt,
	)
	if err != nil {
		return SendInternalError(c, "Failed to create client key")
	}

	return c.Status(fiber.StatusCreated).JSON(clientKey)
}

func (h *ClientKeyHandler) ListClientKeys(c fiber.Ctx) error {
	currentUserID := middleware.GetUserID(c)
	role, _ := c.Locals("user_role").(string)
	isAdmin := role == "admin" || role == "instance_admin" || role == "service_role" || role == "tenant_service"

	var userID *uuid.UUID

	if userIDStr := c.Query("user_id"); userIDStr != "" {
		id, err := uuid.Parse(userIDStr)
		if err != nil {
			return SendInvalidID(c, "user ID")
		}

		if !isAdmin && userIDStr != currentUserID {
			return SendForbidden(c, "Cannot view other users' client keys", ErrCodeAccessDenied)
		}
		userID = &id
	} else if !isAdmin && currentUserID != "" {
		id, err := uuid.Parse(currentUserID)
		if err == nil {
			userID = &id
		}
	}

	if err := h.requireService(c); err != nil {
		return err
	}

	clientKeys, err := h.clientKeyService.ListClientKeys(c.RequestCtx(), userID)
	if err != nil {
		return SendInternalError(c, "Failed to list client keys")
	}

	// A nil slice encodes as JSON `null`; clients iterate the result, so an
	// empty list must be `[]`.
	if clientKeys == nil {
		clientKeys = []auth.ClientKey{}
	}

	return c.JSON(clientKeys)
}

func (h *ClientKeyHandler) GetClientKey(c fiber.Ctx) error {
	idStr := c.Params("id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		return SendInvalidID(c, "client key ID")
	}

	currentUserID := middleware.GetUserID(c)
	role, _ := c.Locals("user_role").(string)
	isAdmin := role == "admin" || role == "instance_admin" || role == "service_role" || role == "tenant_service"

	if err := h.requireService(c); err != nil {
		return err
	}

	clientKeys, err := h.clientKeyService.ListClientKeys(c.RequestCtx(), nil)
	if err != nil {
		return SendInternalError(c, "Failed to get client key")
	}

	for _, key := range clientKeys {
		if key.ID == id {
			if !isAdmin && key.UserID != nil && key.UserID.String() != currentUserID {
				return SendForbidden(c, "Cannot view other users' client keys", ErrCodeAccessDenied)
			}
			return c.JSON(key)
		}
	}

	return SendNotFound(c, "Client key not found")
}

func (h *ClientKeyHandler) UpdateClientKey(c fiber.Ctx) error {
	idStr := c.Params("id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		return SendInvalidID(c, "client key ID")
	}

	var req UpdateClientKeyRequest
	if err := ParseBody(c, &req); err != nil {
		return err
	}

	if err := h.requireService(c); err != nil {
		return err
	}

	owner, ferr := h.ownerFilter(c)
	if ferr != nil {
		return ferr
	}

	err = h.clientKeyService.UpdateClientKey(c.RequestCtx(), id, owner, req.Name, req.Description, req.Scopes, req.RateLimitPerMinute)
	if err != nil {
		return SendInternalError(c, "Failed to update client key")
	}

	return apperrors.SendSuccess(c, "Client key updated successfully")
}

func (h *ClientKeyHandler) RevokeClientKey(c fiber.Ctx) error {
	idStr := c.Params("id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		return SendInvalidID(c, "client key ID")
	}

	if err := h.requireService(c); err != nil {
		return err
	}

	owner, ferr := h.ownerFilter(c)
	if ferr != nil {
		return ferr
	}

	err = h.clientKeyService.RevokeClientKey(c.RequestCtx(), id, owner)
	if err != nil {
		return SendInternalError(c, "Failed to revoke client key")
	}

	return apperrors.SendSuccess(c, "Client key revoked successfully")
}

func (h *ClientKeyHandler) DeleteClientKey(c fiber.Ctx) error {
	idStr := c.Params("id")
	id, err := uuid.Parse(idStr)
	if err != nil {
		return SendInvalidID(c, "client key ID")
	}

	if err := h.requireService(c); err != nil {
		return err
	}

	owner, ferr := h.ownerFilter(c)
	if ferr != nil {
		return ferr
	}

	err = h.clientKeyService.DeleteClientKey(c.RequestCtx(), id, owner)
	if err != nil {
		return SendInternalError(c, "Failed to delete client key")
	}

	return c.Status(fiber.StatusNoContent).Send(nil)
}

// fiber:context-methods migrated
