package e2e

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nimbleflux/fluxbase/test"
)

// SECURITY DEFINER functions bypass RLS, and PostgreSQL grants EXECUTE to
// PUBLIC by default. The ones that read tenant-scoped rows by id and are not
// referenced by any policy or server code must not stay callable by every
// role: an authenticated user could read another tenant's knowledge-base
// chunks or settings by uuid. The schema files revoke PUBLIC and grant to the
// roles the server uses; this test pins that in with a role that has nothing
// but authenticated (the shared RLS test user inherits service roles, so it
// cannot emulate a plain user here).
func TestSecurityDefinerFunctions_NotPubliclyExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping e2e test")
	}
	tc := test.NewTestContext(t)
	defer tc.Close()

	ctx := context.Background()

	roleName := "definer_probe_" + strings.ReplaceAll(uuid.New().String()[:8], "-", "")
	tc.ExecuteSQLAsSuperuser(fmt.Sprintf("CREATE ROLE %s LOGIN PASSWORD 'definer-probe'", roleName))
	tc.ExecuteSQLAsSuperuser(fmt.Sprintf("GRANT authenticated TO %s", roleName))
	t.Cleanup(func() {
		tc.ExecuteSQLAsSuperuser(fmt.Sprintf("DROP ROLE %s", roleName))
	})

	connStr := fmt.Sprintf("host=%s port=%d user=%s password='definer-probe' dbname=%s sslmode=disable",
		tc.Config.Database.Host, tc.Config.Database.Port, roleName, tc.Config.Database.Database)
	probePool, err := pgxpool.New(ctx, connStr)
	require.NoError(t, err, "probe role could not connect: %v", err)
	defer probePool.Close()

	for _, fn := range []struct {
		name string
		sql  string
	}{
		{"ai.can_access_document", `SELECT ai.can_access_document(gen_random_uuid(), gen_random_uuid())`},
		{"ai.search_chatbot_knowledge", `SELECT * FROM ai.search_chatbot_knowledge(gen_random_uuid(), '[1]'::vector)`},
		{"ai.search_chunks", `SELECT * FROM ai.search_chunks(gen_random_uuid(), '[1]'::vector)`},
		{"platform.get_setting", `SELECT platform.get_setting(gen_random_uuid(), 'x', 'null'::jsonb)`},
		{"platform.get_all_settings", `SELECT platform.get_all_settings(gen_random_uuid())`},
	} {
		t.Run(fn.name+" refuses authenticated", func(t *testing.T) {
			_, err := probePool.Exec(ctx, fn.sql)
			require.Error(t, err, "the function stayed publicly executable")
			assert.True(t, strings.Contains(err.Error(), "permission denied"),
				"expected permission denied, got: %v", err)
		})
	}

	// The server's own roles keep access.
	t.Run("tenant_service keeps access", func(t *testing.T) {
		rows := tc.QuerySQLAsTenantService(
			tc.GetDefaultTenantID(),
			`SELECT platform.get_setting($1::uuid, 'nonexistent.setting', 'null'::jsonb) AS v`,
			tc.GetDefaultTenantID(),
		)
		require.Len(t, rows, 1)
	})
}
