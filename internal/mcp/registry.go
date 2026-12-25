package mcp

import (
	"context"
	"fmt"
	"sync"
)

// ToolHandler defines the interface for an MCP tool
type ToolHandler interface {
	// Name returns the tool name
	Name() string

	// Description returns a human-readable description of the tool
	Description() string

	// InputSchema returns the JSON Schema for the tool's input parameters
	InputSchema() map[string]any

	// RequiredScopes returns the scopes required to execute this tool
	RequiredScopes() []string

	// Execute executes the tool with the given arguments and returns a result
	Execute(ctx context.Context, args map[string]any, authCtx *AuthContext) (*ToolResult, error)
}

// ReadOnlyCallChecker is implemented by tools whose calls may or may not
// change data depending on the arguments: invoking a stored procedure or an
// edge function reads or writes according to the target. CallIsReadOnly
// answers for one specific call. A tool that does not implement it is
// treated as a write by callers that need a safe default.
type ReadOnlyCallChecker interface {
	// CallIsReadOnly reports whether this call is declared read-only by what
	// it targets. An error means the answer is unknown; the caller then
	// treats the call as a write.
	CallIsReadOnly(ctx context.Context, args map[string]any, authCtx *AuthContext) (bool, error)
}

// ToolRegistry manages MCP tools
type ToolRegistry struct {
	tools map[string]ToolHandler
	mu    sync.RWMutex
}

// TenantScoped is implemented by tools and resources that belong to a
// specific tenant. OwnerTenantID returns the owning tenant ID, or an empty
// string for operator-installed/legacy registrations without a tenant.
type TenantScoped interface {
	OwnerTenantID() string
}

// tenantAllowsAccess reports whether an auth context may see a tenant-scoped
// registration. Service roles and instance admins see everything; an empty
// owner means the registration is not tenant-restricted; otherwise the owner
// must match the caller's tenant.
func tenantAllowsAccess(authCtx *AuthContext, handler any) bool {
	scoped, ok := handler.(TenantScoped)
	if !ok {
		return true
	}
	if authCtx == nil {
		return false
	}
	if authCtx.IsServiceRole || authCtx.UserRole == "admin" || authCtx.UserRole == "instance_admin" {
		return true
	}
	owner := scoped.OwnerTenantID()
	if owner == "" {
		return true
	}
	return authCtx.TenantID != "" && owner == authCtx.TenantID
}

// NewToolRegistry creates a new tool registry
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{
		tools: make(map[string]ToolHandler),
	}
}

// Register adds a tool to the registry
func (r *ToolRegistry) Register(tool ToolHandler) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[tool.Name()] = tool
}

// Unregister removes a tool from the registry by name
func (r *ToolRegistry) Unregister(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.tools, name)
}

// GetTool returns a tool by name, or nil if not found
func (r *ToolRegistry) GetTool(name string) ToolHandler {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.tools[name]
}

// ListTools returns all tools that the user has access to
func (r *ToolRegistry) ListTools(authCtx *AuthContext) []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var tools []Tool
	for _, handler := range r.tools {
		// Tenant isolation: hide other tenants' custom tools
		if !tenantAllowsAccess(authCtx, handler) {
			continue
		}

		// Check if user has required scopes
		if !authCtx.HasScopes(handler.RequiredScopes()...) {
			continue
		}

		tools = append(tools, Tool{
			Name:        handler.Name(),
			Description: handler.Description(),
			InputSchema: handler.InputSchema(),
		})
	}

	return tools
}

// ResourceProvider defines the interface for an MCP resource provider
type ResourceProvider interface {
	// URI returns the resource URI (can be a pattern for templates)
	URI() string

	// Name returns a human-readable name for the resource
	Name() string

	// Description returns a human-readable description of the resource
	Description() string

	// MimeType returns the MIME type of the resource content
	MimeType() string

	// RequiredScopes returns the scopes required to read this resource
	RequiredScopes() []string

	// Read reads the resource contents
	Read(ctx context.Context, authCtx *AuthContext) ([]Content, error)
}

// TemplateResourceProvider extends ResourceProvider with template capabilities
type TemplateResourceProvider interface {
	ResourceProvider

	// IsTemplate returns true for template resources
	IsTemplate() bool

	// MatchURI checks if a URI matches and extracts parameters
	MatchURI(uri string) (map[string]string, bool)

	// ReadWithParams reads the resource with extracted parameters
	ReadWithParams(ctx context.Context, authCtx *AuthContext, params map[string]string) ([]Content, error)
}

// ResourceRegistry manages MCP resources
type ResourceRegistry struct {
	providers []ResourceProvider
	mu        sync.RWMutex
}

// NewResourceRegistry creates a new resource registry
func NewResourceRegistry() *ResourceRegistry {
	return &ResourceRegistry{
		providers: make([]ResourceProvider, 0),
	}
}

// Register adds a resource provider to the registry
func (r *ResourceRegistry) Register(provider ResourceProvider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers = append(r.providers, provider)
}

// Unregister removes a resource provider from the registry by URI
func (r *ResourceRegistry) Unregister(uri string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i, provider := range r.providers {
		if provider.URI() == uri {
			r.providers = append(r.providers[:i], r.providers[i+1:]...)
			return
		}
	}
}

// GetProvider returns the provider that handles the given URI, or nil if not found
func (r *ResourceRegistry) GetProvider(uri string) ResourceProvider {
	r.mu.RLock()
	defer r.mu.RUnlock()

	// First try exact match (non-templates)
	for _, provider := range r.providers {
		if provider.URI() == uri {
			return provider
		}
	}

	// Then try template match
	for _, provider := range r.providers {
		if tp, ok := provider.(TemplateResourceProvider); ok && tp.IsTemplate() {
			if _, matched := tp.MatchURI(uri); matched {
				return provider
			}
		}
	}

	return nil
}

// ListResources returns all static resources that the user has access to
func (r *ResourceRegistry) ListResources(authCtx *AuthContext) []Resource {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var resources []Resource
	for _, provider := range r.providers {
		// Skip templates - they're listed separately
		if tp, ok := provider.(TemplateResourceProvider); ok && tp.IsTemplate() {
			continue
		}

		// Tenant isolation: hide other tenants' custom resources
		if !tenantAllowsAccess(authCtx, provider) {
			continue
		}

		// Check if user has required scopes
		if !authCtx.HasScopes(provider.RequiredScopes()...) {
			continue
		}

		resources = append(resources, Resource{
			URI:         provider.URI(),
			Name:        provider.Name(),
			Description: provider.Description(),
			MimeType:    provider.MimeType(),
		})
	}

	return resources
}

// ListTemplates returns all resource templates that the user has access to
func (r *ResourceRegistry) ListTemplates(authCtx *AuthContext) []ResourceTemplate {
	r.mu.RLock()
	defer r.mu.RUnlock()

	var templates []ResourceTemplate
	for _, provider := range r.providers {
		// Only include templates
		tp, ok := provider.(TemplateResourceProvider)
		if !ok || !tp.IsTemplate() {
			continue
		}

		// Tenant isolation: hide other tenants' custom resources
		if !tenantAllowsAccess(authCtx, provider) {
			continue
		}

		// Check if user has required scopes
		if !authCtx.HasScopes(provider.RequiredScopes()...) {
			continue
		}

		templates = append(templates, ResourceTemplate{
			URITemplate: provider.URI(),
			Name:        provider.Name(),
			Description: provider.Description(),
			MimeType:    provider.MimeType(),
		})
	}

	return templates
}

// ReadResource reads a resource by URI, checking authorization
func (r *ResourceRegistry) ReadResource(ctx context.Context, uri string, authCtx *AuthContext) ([]Content, error) {
	provider := r.GetProvider(uri)
	if provider == nil {
		return nil, fmt.Errorf("resource not found: %s", uri)
	}

	// Check required scopes
	if !authCtx.HasScopes(provider.RequiredScopes()...) {
		return nil, fmt.Errorf("access denied: missing required scopes for resource %s", uri)
	}

	// Check if it's a template provider that needs parameter extraction
	if tp, ok := provider.(TemplateResourceProvider); ok && tp.IsTemplate() {
		params, matched := tp.MatchURI(uri)
		if matched {
			return tp.ReadWithParams(ctx, authCtx, params)
		}
	}

	// Read the resource directly
	return provider.Read(ctx, authCtx)
}
