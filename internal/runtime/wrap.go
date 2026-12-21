package runtime

import (
	"encoding/json"
	"fmt"
)

// wrapCode wraps user code with the runtime bridge including SDK clients and utilities
func (r *DenoRuntime) wrapCode(userCode string, req ExecutionRequest) string {
	switch r.runtimeType {
	case RuntimeTypeFunction:
		return r.wrapFunctionCode(userCode, req)
	case RuntimeTypeJob:
		return r.wrapJobCode(userCode, req)
	default:
		return userCode
	}
}

// wrapFunctionCode wraps user code for edge function execution
func (r *DenoRuntime) wrapFunctionCode(userCode string, req ExecutionRequest) string {
	reqJSON, _ := json.Marshal(req)

	// Extract import/export statements from user code
	imports, codeWithoutImports := extractImports(userCode)
	codeWithoutImports = bindDefaultExport(codeWithoutImports)

	return fmt.Sprintf(`
// Fluxbase Edge Function Runtime Bridge
%s

// Environment configuration
// --allow-env only names the variables this execution was given, and reading
// any other one throws NotCapable instead of returning undefined. The URL and
// tokens are optional (the SDK is simply unavailable without them), so they go
// through _env.
const _env = (name) => {
  try {
    return Deno.env.get(name) || '';
  } catch {
    return '';
  }
};
const _fluxbaseUrl = _env('FLUXBASE_URL');
const _userToken = _env('FLUXBASE_USER_TOKEN');
const _serviceToken = _env('FLUXBASE_SERVICE_TOKEN');

// Secrets helper for accessing encrypted settings secrets
// User secrets (FLUXBASE_USER_*) and system secrets (FLUXBASE_SETTING_*)
const secrets = {
  // Normalize key: "openai_api_key" or "ai.openai.key" -> "OPENAI_API_KEY" or "AI_OPENAI_KEY"
  _normalize(key) {
    return key.toUpperCase().replace(/\./g, '_');
  },

  // Get user-specific secret only (no fallback)
  // A secret that isn't configured was never injected into the execution
  // env, and with a scoped --allow-env its name isn't permitted either —
  // Deno.env.get THROWS NotCapable instead of returning undefined. Treat
  // that as absent so get()'s user→system fallback and getRequired()'s
  // clean "not found" error keep working.
  getUser(key) {
    try {
      return Deno.env.get('FLUXBASE_USER_' + this._normalize(key));
    } catch {
      return undefined;
    }
  },

  // Get system-level secret only (no fallback)
  getSystem(key) {
    try {
      return Deno.env.get('FLUXBASE_SETTING_' + this._normalize(key));
    } catch {
      return undefined;
    }
  },

  // Get with automatic fallback: user -> system
  get(key) {
    return this.getUser(key) ?? this.getSystem(key);
  },

  // Get required with automatic fallback, throws if not found
  getRequired(key) {
    const value = this.get(key);
    if (value === undefined) {
      throw new Error("Required secret '" + key + "' not found. Set it via SDK or CLI.");
    }
    return value;
  }
};

// Embedded Fluxbase SDK for function runtime
%s

// User client - respects RLS based on invoker's permissions
const _fluxbase = _createFluxbaseClient(_fluxbaseUrl, _userToken, 'UserClient');

// Service client - scoped to the execution's tenant, enforces RLS
const _tenantId = %s.tenant_id || null;
const _fluxbaseService = _tenantId
  ? _createFluxbaseClient(_fluxbaseUrl, _serviceToken, 'ServiceClient', { 'X-FB-Tenant': _tenantId })
  : null;

// Tenant utilities
const _tenantUtils = {
  _currentTenantId: _tenantId,
  getCurrentTenantId() {
    return this._currentTenantId;
  },
  hasTenantContext() {
    return this._currentTenantId !== null;
  }
};

// Function utilities object - matching job utilities API
const _functionUtils = {
  // Report progress (0-100)
  reportProgress: (percent, message, data) => {
    const progress = { percent, message, data };
    console.log('__PROGRESS__::' + JSON.stringify(progress));
  },

  // Check if function was cancelled
  checkCancellation: () => {
    return Deno.env.get('FLUXBASE_FUNCTION_CANCELLED') === 'true';
  },

  // Alias for checkCancellation (matches job API)
  isCancelled: async () => {
    return Deno.env.get('FLUXBASE_FUNCTION_CANCELLED') === 'true';
  },

  // Get execution context
  getExecutionContext: () => {
    const request = %s;
    return {
      execution_id: Deno.env.get('FLUXBASE_EXECUTION_ID') || request.id,
      function_name: Deno.env.get('FLUXBASE_FUNCTION_NAME') || request.name,
      namespace: Deno.env.get('FLUXBASE_FUNCTION_NAMESPACE') || request.namespace,
      user: request.user_id ? {
        id: request.user_id,
        email: request.user_email,
        role: request.user_role
      } : null,
      // Multi-tenancy context
      tenant: request.tenant_id ? {
        id: request.tenant_id,
        role: request.tenant_role
      } : null,
      is_instance_admin: request.is_instance_admin || false
    };
  },

  // Get request payload (convenience method for JSON body)
  getPayload: () => {
    const request = %s;
    try {
      return JSON.parse(request.body || '{}');
    } catch {
      return {};
    }
  },

  // AI capabilities - allows functions to use AI completions and embeddings
  ai: {
    // Chat completion with an AI provider
    // Usage: const response = await utils.ai.chat({ messages: [...], provider: "openai", model: "gpt-4" });
    async chat(options) {
      const url = _fluxbaseUrl + '/api/v1/internal/ai/chat';
      const body = {
        messages: options.messages || [],
        provider: options.provider,
        model: options.model,
        max_tokens: options.maxTokens || options.max_tokens,
        temperature: options.temperature,
      };
      const response = await fetch(url, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Authorization': 'Bearer ' + _serviceToken,
        },
        body: JSON.stringify(body),
      });
      if (!response.ok) {
        const errorText = await response.text();
        throw new Error('AI chat failed: ' + response.status + ' ' + errorText);
      }
      return response.json();
    },

    // Generate embeddings for text
    // Usage: const { embedding } = await utils.ai.embed({ text: "Hello world" });
    async embed(options) {
      const url = _fluxbaseUrl + '/api/v1/internal/ai/embed';
      const body = {
        text: options.text,
        provider: options.provider,
      };
      const response = await fetch(url, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Authorization': 'Bearer ' + _serviceToken,
        },
        body: JSON.stringify(body),
      });
      if (!response.ok) {
        const errorText = await response.text();
        throw new Error('AI embed failed: ' + response.status + ' ' + errorText);
      }
      return response.json();
    },

    // List available AI providers
    // Usage: const { providers, default: defaultProvider } = await utils.ai.listProviders();
    async listProviders() {
      const url = _fluxbaseUrl + '/api/v1/internal/ai/providers';
      const response = await fetch(url, {
        method: 'GET',
        headers: {
          'Authorization': 'Bearer ' + _serviceToken,
        },
      });
      if (!response.ok) {
        const errorText = await response.text();
        throw new Error('AI listProviders failed: ' + response.status + ' ' + errorText);
      }
      return response.json();
    },
  },
};

// Expose Fluxbase as a global object for user code (documented API)
// Includes tenant utilities for multi-tenant operations
const Fluxbase = {
  ..._functionUtils,
  tenant: _tenantUtils
};

// User function code (imports extracted)
%s
;

// Execute function handler
// The lone semicolon above ends the user's last statement. Without it a
// declaration that needs no semicolon of its own (a const bound to a function
// expression) absorbs the parenthesis below and is called immediately with
// the bridge as its argument.
(async () => {
  try {
    // Get request context
    const request = %s;

    // Create a Web Request object for the new handler signature
    const webRequest = new Request(request.url || 'http://localhost', {
      method: request.method || 'POST',
      headers: request.headers || { 'Content-Type': 'application/json' },
      body: request.method !== 'GET' && request.method !== 'HEAD' ? request.body : undefined
    });

    // Add user context to request object for convenience
    webRequest.user = request.user_id ? {
      id: request.user_id,
      email: request.user_email,
      role: request.user_role,
      session_id: request.session_id
    } : null;

    // Also keep legacy request format available
    webRequest.legacy = request;

    let result;

    // Call handler with unified signature: handler(request, fluxbase, fluxbaseService, utils)
    // Supports 'handler', 'default', or 'main' function exports (same as jobs)
    if (typeof handler === 'function') {
      result = await handler(webRequest, _fluxbase, _fluxbaseService, _functionUtils);
    }
    // Try to call default export
    else if (typeof default_handler === 'function') {
      result = await default_handler(webRequest, _fluxbase, _fluxbaseService, _functionUtils);
    }
    // Try to call main function
    else if (typeof main === 'function') {
      result = await main(webRequest, _fluxbase, _fluxbaseService, _functionUtils);
    }
    else {
      throw new Error("No handler function found. Export a 'handler', 'default', or 'main' function.");
    }

    // Normalize response
    let response;
    if (result instanceof Response) {
      // Web Response object
      const body = await result.text();
      response = {
        status: result.status,
        headers: Object.fromEntries(result.headers.entries()),
        body: body
      };
    } else if (result && typeof result === 'object' && result.status !== undefined) {
      // Already in {status, headers, body} format
      response = result;
    } else {
      // Plain object or primitive - wrap as JSON response
      response = {
        status: 200,
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(result)
      };
    }

    // Output response with prefix for reliable parsing
    console.log('__RESULT__::' + JSON.stringify(response));
    Deno.exit(0);

  } catch (error) {
    // Output error with prefix for reliable parsing
    console.error('Function execution error:', error.message);
    console.log('__RESULT__::' + JSON.stringify({
      status: 500,
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ error: error.message, stack: error.stack })
    }));
    Deno.exit(1);
  }
})();
`, imports, embeddedSDK, string(reqJSON), string(reqJSON), string(reqJSON), codeWithoutImports, string(reqJSON))
}

// wrapJobCode wraps user code for job function execution
func (r *DenoRuntime) wrapJobCode(userCode string, req ExecutionRequest) string {
	reqJSON, _ := json.Marshal(req)

	// Extract imports (same pattern as functions)
	imports, codeWithoutImports := extractImports(userCode)
	codeWithoutImports = bindDefaultExport(codeWithoutImports)

	return fmt.Sprintf(`
// Fluxbase Job Runtime Bridge
%s

// Environment configuration
// Same _env guard as the function bridge: optional variables may be absent
// from --allow-env, where a direct read throws NotCapable.
const _env = (name) => {
  try {
    return Deno.env.get(name) || '';
  } catch {
    return '';
  }
};
const _fluxbaseUrl = _env('FLUXBASE_URL');
const _jobToken = _env('FLUXBASE_JOB_TOKEN');
const _serviceToken = _env('FLUXBASE_SERVICE_TOKEN');

// Secrets helper for accessing encrypted settings secrets
// User secrets (FLUXBASE_USER_*) and system secrets (FLUXBASE_SETTING_*)
const secrets = {
  // Normalize key: "openai_api_key" or "ai.openai.key" -> "OPENAI_API_KEY" or "AI_OPENAI_KEY"
  _normalize(key) {
    return key.toUpperCase().replace(/\./g, '_');
  },

  // Get user-specific secret only (no fallback)
  // A secret that isn't configured was never injected into the execution
  // env, and with a scoped --allow-env its name isn't permitted either —
  // Deno.env.get THROWS NotCapable instead of returning undefined. Treat
  // that as absent so get()'s user→system fallback and getRequired()'s
  // clean "not found" error keep working.
  getUser(key) {
    try {
      return Deno.env.get('FLUXBASE_USER_' + this._normalize(key));
    } catch {
      return undefined;
    }
  },

  // Get system-level secret only (no fallback)
  getSystem(key) {
    try {
      return Deno.env.get('FLUXBASE_SETTING_' + this._normalize(key));
    } catch {
      return undefined;
    }
  },

  // Get with automatic fallback: user -> system
  get(key) {
    return this.getUser(key) ?? this.getSystem(key);
  },

  // Get required with automatic fallback, throws if not found
  getRequired(key) {
    const value = this.get(key);
    if (value === undefined) {
      throw new Error("Required secret '" + key + "' not found. Set it via SDK or CLI.");
    }
    return value;
  }
};

// Embedded Fluxbase SDK for job runtime
%s

// User client - respects RLS based on job submitter's permissions
const _fluxbase = _createFluxbaseClient(_fluxbaseUrl, _jobToken, 'UserClient');

// Service client - scoped to the execution's tenant, enforces RLS
const _jobTenantId = (%s).tenant_id || null;
const _fluxbaseService = _jobTenantId
  ? _createFluxbaseClient(_fluxbaseUrl, _serviceToken, 'ServiceClient', { 'X-FB-Tenant': _jobTenantId })
  : null;

// Tenant utilities
const _tenantUtils = {
  _currentTenantId: _jobTenantId,
  getCurrentTenantId() {
    return this._currentTenantId;
  },
  hasTenantContext() {
    return this._currentTenantId !== null;
  }
};

// Job utilities object - using arrow functions for consistent behavior
const _jobUtils = {
  // Report progress (0-100)
  reportProgress: (percent, message, data) => {
    const progress = { percent, message, data };
    console.log('__PROGRESS__::' + JSON.stringify(progress));
  },

  // Check if job was cancelled
  checkCancellation: () => {
    return Deno.env.get('FLUXBASE_JOB_CANCELLED') === 'true';
  },

  // Alias for checkCancellation (matches types.d.ts)
  isCancelled: async () => {
    return Deno.env.get('FLUXBASE_JOB_CANCELLED') === 'true';
  },

  // Get job context
  getJobContext: () => {
    const jobContext = %s;
    return {
      job_id: jobContext.id,
      job_name: jobContext.name,
      namespace: jobContext.namespace,
      retry_count: jobContext.retry_count,
      payload: jobContext.payload || {},
      user: jobContext.user_id ? {
        id: jobContext.user_id,
        email: jobContext.user_email,
        role: jobContext.user_role
      } : null,
      // Multi-tenancy context
      tenant: jobContext.tenant_id ? {
        id: jobContext.tenant_id,
        role: jobContext.tenant_role
      } : null,
      is_instance_admin: jobContext.is_instance_admin || false
    };
  },

  // Get job payload (convenience method)
  getJobPayload: () => {
    const jobContext = %s;
    return jobContext.payload || {};
  },

  // AI capabilities - allows jobs to use AI completions and embeddings
  ai: {
    // Chat completion with an AI provider
    // Usage: const response = await utils.ai.chat({ messages: [...], provider: "openai", model: "gpt-4" });
    async chat(options) {
      const url = _fluxbaseUrl + '/api/v1/internal/ai/chat';
      const body = {
        messages: options.messages || [],
        provider: options.provider,
        model: options.model,
        max_tokens: options.maxTokens || options.max_tokens,
        temperature: options.temperature,
      };
      const response = await fetch(url, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Authorization': 'Bearer ' + _serviceToken,
        },
        body: JSON.stringify(body),
      });
      if (!response.ok) {
        const errorText = await response.text();
        throw new Error('AI chat failed: ' + response.status + ' ' + errorText);
      }
      return response.json();
    },

    // Generate embeddings for text
    // Usage: const { embedding } = await utils.ai.embed({ text: "Hello world" });
    async embed(options) {
      const url = _fluxbaseUrl + '/api/v1/internal/ai/embed';
      const body = {
        text: options.text,
        provider: options.provider,
      };
      const response = await fetch(url, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          'Authorization': 'Bearer ' + _serviceToken,
        },
        body: JSON.stringify(body),
      });
      if (!response.ok) {
        const errorText = await response.text();
        throw new Error('AI embed failed: ' + response.status + ' ' + errorText);
      }
      return response.json();
    },

    // List available AI providers
    // Usage: const { providers, default: defaultProvider } = await utils.ai.listProviders();
    async listProviders() {
      const url = _fluxbaseUrl + '/api/v1/internal/ai/providers';
      const response = await fetch(url, {
        method: 'GET',
        headers: {
          'Authorization': 'Bearer ' + _serviceToken,
        },
      });
      if (!response.ok) {
        const errorText = await response.text();
        throw new Error('AI listProviders failed: ' + response.status + ' ' + errorText);
      }
      return response.json();
    },
  },
};

// Expose Fluxbase as a global object for user code (documented API)
// Includes tenant utilities for multi-tenant operations
const Fluxbase = {
  ..._jobUtils,
  tenant: _tenantUtils
};

// User job code (imports extracted)
%s
;

// Execute job handler
// Same lone semicolon as the function bridge: it ends the user's last
// statement so the invocation below cannot be parsed as a call on it.
(async () => {
  try {
    // Get job context
    const jobContext = %s;

    // Create a Request object for compatibility with edge functions
    const request = new Request(jobContext.base_url || 'http://localhost', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(jobContext.payload || {})
    });

    let result;

    // Try to call handler function with SDK clients
    // New signature: handler(req, fluxbase, fluxbaseService, job)
    if (typeof handler === 'function') {
      result = await handler(request, _fluxbase, _fluxbaseService, _jobUtils);
    }
    // Try to call default export
    else if (typeof default_handler === 'function') {
      result = await default_handler(request, _fluxbase, _fluxbaseService, _jobUtils);
    }
    // Try to call main function
    else if (typeof main === 'function') {
      result = await main(jobContext.payload, _fluxbase, _fluxbaseService, _jobUtils);
    }
    else {
      throw new Error("No handler function found. Export a 'handler', 'default', or 'main' function.");
    }

    // Normalize result
    let finalResult = result;
    if (result instanceof Response) {
      // Native Response object - must await the body stream
      try {
        const bodyText = await result.text();
        try {
          finalResult = JSON.parse(bodyText);
        } catch {
          finalResult = { body: bodyText, status: result.status };
        }
      } catch (streamError) {
        console.error('Failed to read Response body:', streamError.message);
        finalResult = { error: 'Failed to read response body', status: result.status };
      }
    } else if (result && typeof result === 'object' && result.status !== undefined && typeof result.body === 'string') {
      // Already serialized response format {status, headers, body}
      try {
        finalResult = JSON.parse(result.body);
      } catch {
        finalResult = result.body;
      }
    }

    // Output final result as JSON with prefix for reliable parsing
    console.log('__RESULT__::' + JSON.stringify({
      success: true,
      result: finalResult
    }));
    Deno.exit(0);

  } catch (error) {
    // Output error with prefix for reliable parsing
    console.error('Job execution error:', error.message);
    console.log('__RESULT__::' + JSON.stringify({
      success: false,
      error: error.message,
      stack: error.stack
    }));
    Deno.exit(1);
  }
})();
`, imports, embeddedSDK, string(reqJSON), string(reqJSON), string(reqJSON), codeWithoutImports, string(reqJSON))
}
