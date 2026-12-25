package ai

import (
	pg_query "github.com/pganalyze/pg_query_go/v6"

	"github.com/nimbleflux/fluxbase/internal/rpc"
)

// StatementIsReadOnly reports whether sqlText is exactly one statement that
// only reads: one SELECT that creates no table and writes nothing through a
// CTE. It is the same rule RPC procedures and the execute_sql MCP tool are
// judged by (rpc.IsStatementReadOnly), so the confirmation gate cannot answer
// differently for the same SQL depending on which path ran it. Unparseable or
// multi-statement input is not read-only: execution would refuse it anyway,
// and the gate's safe default is to ask.
func StatementIsReadOnly(sqlText string) bool {
	parsed, err := pg_query.Parse(sqlText)
	if err != nil || len(parsed.Stmts) != 1 {
		return false
	}
	return rpc.IsStatementReadOnly(parsed.Stmts[0].Stmt)
}
