package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/internal/functions"
	"github.com/nimbleflux/fluxbase/internal/mcp"
	"github.com/nimbleflux/fluxbase/internal/rpc"
)

// =============================================================================
// InvokeFunctionTool Tests
// =============================================================================

func TestInvokeFunctionTool_Name(t *testing.T) {
	tool := &InvokeFunctionTool{}
	assert.Equal(t, "invoke_function", tool.Name())
}

func TestInvokeFunctionTool_Description(t *testing.T) {
	tool := &InvokeFunctionTool{}
	desc := tool.Description()
	assert.Contains(t, desc, "Invoke")
	assert.Contains(t, desc, "edge function")
}

func TestInvokeFunctionTool_RequiredScopes(t *testing.T) {
	tool := &InvokeFunctionTool{}
	scopes := tool.RequiredScopes()
	require.Len(t, scopes, 1)
	assert.Equal(t, mcp.ScopeExecuteFunctions, scopes[0])
}

func TestInvokeFunctionTool_InputSchema(t *testing.T) {
	tool := &InvokeFunctionTool{}
	schema := tool.InputSchema()

	// Check type
	assert.Equal(t, "object", schema["type"])

	// Check properties exist
	props, ok := schema["properties"].(map[string]any)
	require.True(t, ok)

	// Check name property
	nameProp, ok := props["name"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "string", nameProp["type"])
	assert.NotEmpty(t, nameProp["description"])

	// Check namespace property
	namespaceProp, ok := props["namespace"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "string", namespaceProp["type"])

	// Check body property
	bodyProp, ok := props["body"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "object", bodyProp["type"])

	// Check method property
	methodProp, ok := props["method"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "string", methodProp["type"])
	assert.Equal(t, "POST", methodProp["default"])

	// Check enum values for method
	enumVals, ok := methodProp["enum"].([]string)
	require.True(t, ok)
	assert.Contains(t, enumVals, "GET")
	assert.Contains(t, enumVals, "POST")
	assert.Contains(t, enumVals, "PUT")
	assert.Contains(t, enumVals, "PATCH")
	assert.Contains(t, enumVals, "DELETE")

	// Check headers property
	headersProp, ok := props["headers"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "object", headersProp["type"])

	// Check required fields
	required, ok := schema["required"].([]string)
	require.True(t, ok)
	assert.Contains(t, required, "name")
	assert.Len(t, required, 1)
}

func TestInvokeFunctionTool_InputSchema_PropertyDescriptions(t *testing.T) {
	tool := &InvokeFunctionTool{}
	schema := tool.InputSchema()
	props := schema["properties"].(map[string]any)

	testCases := []struct {
		name     string
		propName string
		contains string
	}{
		{"name description", "name", "edge function"},
		{"namespace description", "namespace", "namespace"},
		{"body description", "body", "Request body"},
		{"method description", "method", "HTTP method"},
		{"headers description", "headers", "headers"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			prop := props[tc.propName].(map[string]any)
			desc, ok := prop["description"].(string)
			require.True(t, ok, "property %s should have description", tc.propName)
			assert.Contains(t, desc, tc.contains, "property %s description should contain %q", tc.propName, tc.contains)
		})
	}
}

// =============================================================================
// InvokeRPCTool Tests
// =============================================================================

func TestInvokeRPCTool_Name(t *testing.T) {
	tool := &InvokeRPCTool{}
	assert.Equal(t, "invoke_rpc", tool.Name())
}

func TestInvokeRPCTool_Description(t *testing.T) {
	tool := &InvokeRPCTool{}
	desc := tool.Description()
	assert.Contains(t, desc, "Invoke")
	assert.Contains(t, desc, "RPC")
	assert.Contains(t, desc, "procedure")
}

func TestInvokeRPCTool_RequiredScopes(t *testing.T) {
	tool := &InvokeRPCTool{}
	scopes := tool.RequiredScopes()
	require.Len(t, scopes, 1)
	assert.Equal(t, mcp.ScopeExecuteRPC, scopes[0])
}

func TestInvokeRPCTool_InputSchema(t *testing.T) {
	tool := &InvokeRPCTool{}
	schema := tool.InputSchema()

	// Check type
	assert.Equal(t, "object", schema["type"])

	// Check properties exist
	props, ok := schema["properties"].(map[string]any)
	require.True(t, ok)

	// Check name property
	nameProp, ok := props["name"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "string", nameProp["type"])

	// Check namespace property
	namespaceProp, ok := props["namespace"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "string", namespaceProp["type"])

	// Check params property
	paramsProp, ok := props["params"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "object", paramsProp["type"])

	// Check required fields
	required, ok := schema["required"].([]string)
	require.True(t, ok)
	assert.Contains(t, required, "name")
	assert.Len(t, required, 1)
}

func TestInvokeRPCTool_InputSchema_PropertyDescriptions(t *testing.T) {
	tool := &InvokeRPCTool{}
	schema := tool.InputSchema()
	props := schema["properties"].(map[string]any)

	testCases := []struct {
		name     string
		propName string
		contains string
	}{
		{"name description", "name", "RPC procedure"},
		{"namespace description", "namespace", "namespace"},
		{"params description", "params", "Parameters"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			prop := props[tc.propName].(map[string]any)
			desc, ok := prop["description"].(string)
			require.True(t, ok, "property %s should have description", tc.propName)
			assert.Contains(t, desc, tc.contains, "property %s description should contain %q", tc.propName, tc.contains)
		})
	}
}

// =============================================================================
// Constructor Tests
// =============================================================================

func TestNewInvokeFunctionTool(t *testing.T) {
	// Test with nil dependencies (acceptable for metadata-only tests)
	tool := NewInvokeFunctionTool(nil, nil, "http://localhost:8080", "/functions")
	require.NotNil(t, tool)
	assert.Equal(t, "http://localhost:8080", tool.publicURL)
	assert.Equal(t, "/functions", tool.functionsDir)
}

func TestNewInvokeRPCTool(t *testing.T) {
	// Test with nil dependencies (acceptable for metadata-only tests)
	tool := NewInvokeRPCTool(nil, nil)
	require.NotNil(t, tool)
	assert.Nil(t, tool.executor)
	assert.Nil(t, tool.storage)
}

// =============================================================================
// HTTP Method Enum Tests
// =============================================================================

func TestInvokeFunctionTool_HTTPMethodEnum(t *testing.T) {
	tool := &InvokeFunctionTool{}
	schema := tool.InputSchema()
	props := schema["properties"].(map[string]any)
	methodProp := props["method"].(map[string]any)
	enumVals := methodProp["enum"].([]string)

	expectedMethods := []string{"GET", "POST", "PUT", "PATCH", "DELETE"}
	for _, method := range expectedMethods {
		t.Run(method+" is supported", func(t *testing.T) {
			assert.Contains(t, enumVals, method)
		})
	}

	t.Run("exactly 5 methods supported", func(t *testing.T) {
		assert.Len(t, enumVals, 5)
	})
}

// =============================================================================
// ReadOnlyCallChecker Tests
// =============================================================================

// fakeProcedureStore is a procedureLookup stand-in so the read-only question
// can be answered without a database. A nil map entry means "not found".
type fakeProcedureStore struct {
	procs map[string]*rpc.Procedure
	err   error
}

func (s *fakeProcedureStore) GetProcedureByName(_ context.Context, namespace, name string) (*rpc.Procedure, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.procs[namespace+"/"+name], nil
}

func (s *fakeProcedureStore) GetProcedureByNameAnyNamespace(_ context.Context, name string) (*rpc.Procedure, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.procs["/"+name], nil
}

var _ procedureLookup = (*fakeProcedureStore)(nil)

// fakeFunctionStore is a functionLookup stand-in. A nil map entry means "not found".
type fakeFunctionStore struct {
	fns map[string]*functions.EdgeFunction
	err error
}

func (s *fakeFunctionStore) GetFunctionByNamespace(_ context.Context, name, namespace string) (*functions.EdgeFunction, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.fns[namespace+"/"+name], nil
}

func (s *fakeFunctionStore) GetFunction(_ context.Context, name string) (*functions.EdgeFunction, error) {
	if s.err != nil {
		return nil, s.err
	}
	return s.fns["/"+name], nil
}

var _ functionLookup = (*fakeFunctionStore)(nil)

func TestInvokeRPCTool_CallIsReadOnly(t *testing.T) {
	readonly := &rpc.Procedure{
		OriginalCode: "-- @fluxbase:readonly\nSELECT * FROM visits;",
		SQLQuery:     "SELECT * FROM visits;",
	}
	writer := &rpc.Procedure{
		OriginalCode: "-- @fluxbase:readonly\nDELETE FROM visits;",
		SQLQuery:     "DELETE FROM visits;",
	}

	t.Run("declared procedure", func(t *testing.T) {
		tool := NewInvokeRPCTool(nil, nil)
		tool.storage = &fakeProcedureStore{procs: map[string]*rpc.Procedure{"wayli/get-trip-summary": readonly}}

		readOnly, err := tool.CallIsReadOnly(context.Background(),
			map[string]any{"name": "get-trip-summary", "namespace": "wayli"}, nil)
		require.NoError(t, err)
		assert.True(t, readOnly)
	})

	t.Run("mislabelled procedure is not vouched for", func(t *testing.T) {
		// The executor refuses the run; the caller must still treat the call
		// as a write and ask.
		tool := NewInvokeRPCTool(nil, nil)
		tool.storage = &fakeProcedureStore{procs: map[string]*rpc.Procedure{"/add-visit": writer}}

		readOnly, err := tool.CallIsReadOnly(context.Background(), map[string]any{"name": "add-visit"}, nil)
		require.NoError(t, err)
		assert.False(t, readOnly)
	})

	t.Run("procedure without the declaration", func(t *testing.T) {
		tool := NewInvokeRPCTool(nil, nil)
		tool.storage = &fakeProcedureStore{procs: map[string]*rpc.Procedure{
			"/add-visit": {OriginalCode: "INSERT INTO visits (name) VALUES ($name);"},
		}}

		readOnly, err := tool.CallIsReadOnly(context.Background(), map[string]any{"name": "add-visit"}, nil)
		require.NoError(t, err)
		assert.False(t, readOnly)
	})

	t.Run("unknown procedure and lookup failure are writes", func(t *testing.T) {
		tool := NewInvokeRPCTool(nil, nil)
		tool.storage = &fakeProcedureStore{procs: map[string]*rpc.Procedure{}}
		readOnly, err := tool.CallIsReadOnly(context.Background(), map[string]any{"name": "nope"}, nil)
		require.NoError(t, err)
		assert.False(t, readOnly)

		tool.storage = &fakeProcedureStore{err: assert.AnError}
		_, err = tool.CallIsReadOnly(context.Background(), map[string]any{"name": "x"}, nil)
		require.Error(t, err)
	})

	t.Run("no procedure name in the args", func(t *testing.T) {
		tool := NewInvokeRPCTool(nil, nil)
		_, err := tool.CallIsReadOnly(context.Background(), map[string]any{}, nil)
		require.Error(t, err)
	})

	t.Run("no store", func(t *testing.T) {
		tool := NewInvokeRPCTool(nil, nil)
		tool.storage = nil // the constructor wraps the typed nil; clear it
		readOnly, err := tool.CallIsReadOnly(context.Background(), map[string]any{"name": "x"}, nil)
		require.Error(t, err)
		assert.False(t, readOnly)
	})
}

func TestInvokeFunctionTool_CallIsReadOnly(t *testing.T) {
	readonlyFn := &functions.EdgeFunction{OriginalCode: ptr("// @fluxbase:readonly\nexport default handler;")}
	normalFn := &functions.EdgeFunction{OriginalCode: ptr("export default handler;")}

	t.Run("declared function", func(t *testing.T) {
		tool := NewInvokeFunctionTool(nil, nil, "", "")
		tool.storage = &fakeFunctionStore{fns: map[string]*functions.EdgeFunction{"wayli/discover-places": readonlyFn}}

		readOnly, err := tool.CallIsReadOnly(context.Background(),
			map[string]any{"name": "discover-places", "namespace": "wayli"}, nil)
		require.NoError(t, err)
		assert.True(t, readOnly)
	})

	t.Run("function without the declaration", func(t *testing.T) {
		tool := NewInvokeFunctionTool(nil, nil, "", "")
		tool.storage = &fakeFunctionStore{fns: map[string]*functions.EdgeFunction{"/delete-rows": normalFn}}

		readOnly, err := tool.CallIsReadOnly(context.Background(), map[string]any{"name": "delete-rows"}, nil)
		require.NoError(t, err)
		assert.False(t, readOnly)
	})

	t.Run("unknown function and no store are writes", func(t *testing.T) {
		tool := NewInvokeFunctionTool(nil, nil, "", "")
		tool.storage = &fakeFunctionStore{fns: map[string]*functions.EdgeFunction{}}
		readOnly, err := tool.CallIsReadOnly(context.Background(), map[string]any{"name": "nope"}, nil)
		require.NoError(t, err)
		assert.False(t, readOnly)

		tool2 := NewInvokeFunctionTool(nil, nil, "", "")
		tool2.storage = nil // the constructor wraps the typed nil; clear it
		_, err = tool2.CallIsReadOnly(context.Background(), map[string]any{"name": "x"}, nil)
		require.Error(t, err)
	})

	t.Run("no function name in the args", func(t *testing.T) {
		tool := NewInvokeFunctionTool(nil, nil, "", "")
		_, err := tool.CallIsReadOnly(context.Background(), map[string]any{}, nil)
		require.Error(t, err)
	})
}

// ptr is a small helper for building fixtures with pointer fields.
func ptr[T any](v T) *T { return &v }
