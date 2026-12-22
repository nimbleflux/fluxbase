package runtime

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An execution that cannot even start (here: no tenant, so no SDK service
// token) fails before Deno runs. Callers read the result on the error path -
// the HTTP handler answers with its status and logs, the job worker reports
// its message - so a nil result used to panic them.
func TestExecute_ExecutionThatCannotStartStillReturnsAResult(t *testing.T) {
	code := `export function handler(req) { return new Response("ok") }`

	for _, runtimeType := range []RuntimeType{RuntimeTypeFunction, RuntimeTypeJob} {
		r := NewRuntime(runtimeType, "secret", "http://localhost:8080")

		result, err := r.Execute(context.Background(), code,
			ExecutionRequest{ID: uuid.New(), Name: "without-tenant"},
			DefaultPermissions(), nil, nil, nil)

		require.Error(t, err)
		require.NotNil(t, result, "%s: the result must be usable on the error path", runtimeType)
		assert.False(t, result.Success)
		assert.Contains(t, result.Error, "cannot execute without tenant context")
		if runtimeType == RuntimeTypeFunction {
			assert.Equal(t, http.StatusInternalServerError, result.Status, "the handler sends this status")
		}
	}
}
