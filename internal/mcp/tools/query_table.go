package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rs/zerolog/log"

	"github.com/nimbleflux/fluxbase/internal/database"
	"github.com/nimbleflux/fluxbase/internal/mcp"
	"github.com/nimbleflux/fluxbase/internal/middleware"
	"github.com/nimbleflux/fluxbase/internal/query"
)

// executeWithRLS wraps a database operation with RLS context from MCP AuthContext
// This is similar to middleware.WrapWithRLS but works without a Fiber context
func executeWithRLS(ctx context.Context, db *database.Connection, authCtx *mcp.AuthContext, fn func(tx pgx.Tx) error) error {
	// Start transaction
	tx, err := db.Pool().Begin(ctx)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Set RLS context from MCP AuthContext
	userID := ""
	if authCtx.UserID != nil {
		userID = *authCtx.UserID
	}
	role := authCtx.UserRole
	if role == "" {
		role = "anon"
	}

	log.Debug().
		Str("user_id", userID).
		Str("role", role).
		Str("auth_type", authCtx.AuthType).
		Msg("MCP executeWithRLS: Setting RLS context")

	// Use the existing SetRLSContext from middleware
	// Pass nil for claims since MCP doesn't have full JWT claims
	if err := middleware.SetRLSContext(ctx, tx, userID, role, nil); err != nil {
		return err
	}

	// Execute the wrapped function
	if err := fn(tx); err != nil {
		return err
	}

	// Commit transaction
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// EmbeddingGenerator generates embeddings for text
type EmbeddingGenerator interface {
	GenerateEmbedding(ctx context.Context, text string) ([]float32, error)
}

// QueryTableTool implements the query_table MCP tool
type QueryTableTool struct {
	db                 *database.Connection
	schemaCache        *database.SchemaCache
	embeddingGenerator EmbeddingGenerator
}

// NewQueryTableTool creates a new query_table tool
func NewQueryTableTool(db *database.Connection, schemaCache *database.SchemaCache) *QueryTableTool {
	return &QueryTableTool{
		db:          db,
		schemaCache: schemaCache,
	}
}

// SetEmbeddingGenerator sets the embedding generator for vector search support
func (t *QueryTableTool) SetEmbeddingGenerator(eg EmbeddingGenerator) {
	t.embeddingGenerator = eg
}

func (t *QueryTableTool) Name() string {
	return "query_table"
}

func (t *QueryTableTool) Description() string {
	return "Query a database table with filters, ordering, and pagination. Respects Row Level Security (RLS) policies."
}

func (t *QueryTableTool) InputSchema() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"table": map[string]any{
				"type":        "string",
				"description": "The table name to query (can include schema prefix like 'public.users')",
			},
			"select": map[string]any{
				"type":        "string",
				"description": "Comma-separated list of columns to select, or '*' for all columns",
				"default":     "*",
			},
			"filter": map[string]any{
				"type":        "object",
				"description": "Filter conditions as key-value pairs where key is 'column' and value is 'operator.value' (e.g., {\"is_active\": \"eq.true\", \"age\": \"gt.18\"})",
				"additionalProperties": map[string]any{
					"type": "string",
				},
			},
			"order": map[string]any{
				"type":        "string",
				"description": "Order by clause (e.g., 'created_at.desc', 'name.asc'). Ignored when vector_search is used.",
			},
			"limit": map[string]any{
				"type":        "integer",
				"description": "Maximum number of rows to return",
				"default":     100,
				"maximum":     1000,
			},
			"offset": map[string]any{
				"type":        "integer",
				"description": "Number of rows to skip (for pagination). Ignored when vector_search is used.",
				"default":     0,
			},
			"vector_search": map[string]any{
				"type":        "object",
				"description": "Optional vector/semantic search parameters. When provided, performs similarity search on a vector column.",
				"properties": map[string]any{
					"query": map[string]any{
						"type":        "string",
						"description": "The search query text to find semantically similar rows",
					},
					"column": map[string]any{
						"type":        "string",
						"description": "The vector column name containing embeddings (e.g., 'embedding')",
					},
					"threshold": map[string]any{
						"type":        "number",
						"description": "Minimum similarity threshold 0-1 (default: 0.7)",
						"default":     0.7,
					},
				},
				"required": []string{"query", "column"},
			},
		},
		"required": []string{"table"},
	}
}

func (t *QueryTableTool) RequiredScopes() []string {
	return []string{mcp.ScopeReadTables}
}

// CallIsReadOnly answers that every query_table call reads: the tool only
// ever runs SELECT-shaped access over tables the chatbot may read
// (mcp.ReadOnlyCallChecker).
func (t *QueryTableTool) CallIsReadOnly(ctx context.Context, args map[string]any, _ *mcp.AuthContext) (bool, error) {
	return true, nil
}

func (t *QueryTableTool) Execute(ctx context.Context, args map[string]any, authCtx *mcp.AuthContext) (*mcp.ToolResult, error) {
	// Parse arguments
	tableName, ok := args["table"].(string)
	if !ok || tableName == "" {
		return nil, fmt.Errorf("table name is required")
	}

	// Parse schema.table format
	schema := "public"
	table := tableName
	if strings.Contains(tableName, ".") {
		parts := strings.SplitN(tableName, ".", 2)
		schema = parts[0]
		table = parts[1]
	}

	// Validate table exists
	if t.schemaCache != nil {
		_, exists, err := t.schemaCache.GetTable(ctx, schema, table)
		if err != nil {
			return nil, fmt.Errorf("failed to get table metadata: %w", err)
		}
		if !exists {
			return nil, fmt.Errorf("table not found: %s.%s", schema, table)
		}
	}

	// Parse select columns
	columns := []string{}
	if selectStr, ok := args["select"].(string); ok && selectStr != "" && selectStr != "*" {
		for _, col := range strings.Split(selectStr, ",") {
			columns = append(columns, strings.TrimSpace(col))
		}
	}

	// Parse filters
	var filters []query.Filter
	if filterMap, ok := args["filter"].(map[string]any); ok {
		for column, value := range filterMap {
			valueStr, ok := value.(string)
			if !ok {
				continue
			}

			// Parse operator.value format
			filter, err := parseFilterValue(column, valueStr)
			if err != nil {
				return nil, fmt.Errorf("invalid filter for column %s: %w", column, err)
			}
			filters = append(filters, filter)
		}
	}

	// Parse limit
	limit := 100
	if l, ok := args["limit"].(float64); ok {
		limit = int(l)
		if limit > 1000 {
			limit = 1000
		}
	}

	// Check for vector search
	if vectorSearch, ok := args["vector_search"].(map[string]any); ok {
		return t.executeVectorSearch(ctx, schema, table, columns, filters, vectorSearch, limit, authCtx)
	}

	// Parse order for regular queries
	var orderBy []query.OrderBy
	if orderStr, ok := args["order"].(string); ok && orderStr != "" {
		order, err := parseOrder(orderStr)
		if err != nil {
			return nil, fmt.Errorf("invalid order: %w", err)
		}
		orderBy = order
	}

	offset := 0
	if o, ok := args["offset"].(float64); ok {
		offset = int(o)
	}

	// Build query using simple SQL construction
	sqlQuery, queryArgs := buildSelectQuery(schema, table, columns, filters, orderBy, limit, offset)

	log.Debug().
		Str("query", sqlQuery).
		Interface("args", queryArgs).
		Str("schema", schema).
		Str("table", table).
		Msg("MCP: Executing query_table")

	// Execute query with RLS context
	var results []map[string]any
	err := executeWithRLS(ctx, t.db, authCtx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlQuery, queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()

		results, err = scanRowsToMaps(rows)
		return err
	})
	if err != nil {
		log.Error().Err(err).Str("query", sqlQuery).Msg("MCP: query_table execution failed")
		return &mcp.ToolResult{
			Content: []mcp.Content{mcp.ErrorContent(fmt.Sprintf("Query failed: %s", sanitizeDBError(err)))},
			IsError: true,
		}, nil
	}

	// Serialize results to JSON
	resultJSON, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return &mcp.ToolResult{
			Content: []mcp.Content{mcp.ErrorContent(fmt.Sprintf("Failed to serialize results: %v", err))},
			IsError: true,
		}, nil
	}

	return &mcp.ToolResult{
		Content: []mcp.Content{mcp.TextContent(string(resultJSON))},
	}, nil
}

// buildSelectQuery builds a SELECT SQL query from the given parameters
func buildSelectQuery(schema, table string, columns []string, filters []query.Filter, orderBy []query.OrderBy, limit, offset int) (string, []interface{}) {
	var args []interface{}
	argCounter := 1

	// Build SELECT clause
	selectClause := "*"
	if len(columns) > 0 {
		quotedCols := make([]string, 0, len(columns))
		for _, col := range columns {
			// Only validated identifiers and JSONB paths are accepted;
			// anything else is dropped (never interpolated verbatim).
			if quoted := quoteSelectColumn(col); quoted != "" {
				quotedCols = append(quotedCols, quoted)
			}
		}
		if len(quotedCols) > 0 {
			selectClause = strings.Join(quotedCols, ", ")
		}
	}

	// Build FROM clause
	sqlQuery := fmt.Sprintf("SELECT %s FROM %s.%s",
		selectClause,
		quoteIdentifier(schema),
		quoteIdentifier(table))

	// Build WHERE clause
	if len(filters) > 0 {
		var conditions []string
		for _, filter := range filters {
			quotedCol := quoteIdentifier(filter.Column)
			if quotedCol == "" {
				continue
			}

			condition, arg := filterToSQL(filter, quotedCol, argCounter)
			if condition != "" {
				conditions = append(conditions, condition)
				if arg != nil {
					args = append(args, arg)
					argCounter++
				}
			}
		}
		if len(conditions) > 0 {
			sqlQuery += " WHERE " + strings.Join(conditions, " AND ")
		}
	}

	// Build ORDER BY clause
	if len(orderBy) > 0 {
		var orderParts []string
		for _, order := range orderBy {
			quoted := quoteIdentifier(order.Column)
			if quoted == "" {
				continue
			}
			part := quoted
			if order.Desc {
				part += " DESC"
			} else {
				part += " ASC"
			}
			orderParts = append(orderParts, part)
		}
		if len(orderParts) > 0 {
			sqlQuery += " ORDER BY " + strings.Join(orderParts, ", ")
		}
	}

	// Build LIMIT clause
	sqlQuery += fmt.Sprintf(" LIMIT %d", limit)

	// Build OFFSET clause
	if offset > 0 {
		sqlQuery += fmt.Sprintf(" OFFSET %d", offset)
	}

	return sqlQuery, args
}

// filterToSQL converts a filter to SQL condition and argument
func filterToSQL(filter query.Filter, quotedCol string, argCounter int) (string, interface{}) {
	placeholder := fmt.Sprintf("$%d", argCounter)

	switch filter.Operator {
	case query.OpEqual:
		return fmt.Sprintf("%s = %s", quotedCol, placeholder), filter.Value
	case query.OpNotEqual:
		return fmt.Sprintf("%s <> %s", quotedCol, placeholder), filter.Value
	case query.OpGreaterThan:
		return fmt.Sprintf("%s > %s", quotedCol, placeholder), filter.Value
	case query.OpGreaterOrEqual:
		return fmt.Sprintf("%s >= %s", quotedCol, placeholder), filter.Value
	case query.OpLessThan:
		return fmt.Sprintf("%s < %s", quotedCol, placeholder), filter.Value
	case query.OpLessOrEqual:
		return fmt.Sprintf("%s <= %s", quotedCol, placeholder), filter.Value
	case query.OpLike:
		return fmt.Sprintf("%s LIKE %s", quotedCol, placeholder), filter.Value
	case query.OpILike:
		return fmt.Sprintf("%s ILIKE %s", quotedCol, placeholder), filter.Value
	case query.OpIs:
		// Only NULL/TRUE/FALSE are valid; values are whitelisted, never
		// interpolated verbatim.
		if filter.Value == nil {
			return fmt.Sprintf("%s IS NULL", quotedCol), nil
		}
		if b, ok := filter.Value.(bool); ok {
			if b {
				return fmt.Sprintf("%s IS TRUE", quotedCol), nil
			}
			return fmt.Sprintf("%s IS FALSE", quotedCol), nil
		}
		return "", nil
	case query.OpIsNot:
		if filter.Value == nil {
			return fmt.Sprintf("%s IS NOT NULL", quotedCol), nil
		}
		if b, ok := filter.Value.(bool); ok {
			if b {
				return fmt.Sprintf("%s IS NOT TRUE", quotedCol), nil
			}
			return fmt.Sprintf("%s IS NOT FALSE", quotedCol), nil
		}
		return "", nil
	case query.OpIn:
		return fmt.Sprintf("%s = ANY(%s)", quotedCol, placeholder), filter.Value
	case query.OpNotIn:
		return fmt.Sprintf("%s <> ALL(%s)", quotedCol, placeholder), filter.Value
	case query.OpContains:
		return fmt.Sprintf("%s @> %s", quotedCol, placeholder), filter.Value
	case query.OpContainedBy:
		return fmt.Sprintf("%s <@ %s", quotedCol, placeholder), filter.Value
	case query.OpOverlaps:
		return fmt.Sprintf("%s && %s", quotedCol, placeholder), filter.Value
	default:
		return fmt.Sprintf("%s = %s", quotedCol, placeholder), filter.Value
	}
}

// parseFilterValue parses a filter value in "operator.value" format
func parseFilterValue(column, valueStr string) (query.Filter, error) {
	parts := strings.SplitN(valueStr, ".", 2)
	if len(parts) != 2 {
		return query.Filter{}, fmt.Errorf("expected format 'operator.value', got '%s'", valueStr)
	}

	operator := query.FilterOperator(parts[0])
	value := parts[1]

	// Validate operator
	validOperators := map[query.FilterOperator]bool{
		query.OpEqual: true, query.OpNotEqual: true,
		query.OpGreaterThan: true, query.OpGreaterOrEqual: true,
		query.OpLessThan: true, query.OpLessOrEqual: true,
		query.OpLike: true, query.OpILike: true,
		query.OpIn: true, query.OpNotIn: true,
		query.OpIs: true, query.OpIsNot: true,
		query.OpContains: true, query.OpContainedBy: true,
		query.OpOverlaps: true,
	}

	if !validOperators[operator] {
		return query.Filter{}, fmt.Errorf("invalid operator: %s", parts[0])
	}

	// Parse value based on operator
	var parsedValue any = value
	switch operator {
	case query.OpIs, query.OpIsNot:
		// Strictly whitelist: is.null, is.true, is.false. Anything else is
		// rejected instead of being interpolated into the query.
		switch strings.ToLower(value) {
		case "null":
			parsedValue = nil
		case "true":
			parsedValue = true
		case "false":
			parsedValue = false
		default:
			return query.Filter{}, fmt.Errorf("invalid value for %s operator: must be null, true, or false", operator)
		}
	case query.OpIn, query.OpNotIn:
		// Parse as array: (val1,val2,val3)
		value = strings.TrimPrefix(value, "(")
		value = strings.TrimSuffix(value, ")")
		parsedValue = strings.Split(value, ",")
	}

	return query.Filter{
		Column:   column,
		Operator: operator,
		Value:    parsedValue,
	}, nil
}

// parseOrder parses an order string in various formats:
// - Dot-separated: "column.desc", "column.asc"
// - Space-separated (SQL-style): "column desc", "column asc", "column DESC"
// - Multiple columns: "col1.desc,col2.asc" or "col1 desc, col2 asc"
func parseOrder(orderStr string) ([]query.OrderBy, error) {
	var result []query.OrderBy

	for _, part := range strings.Split(orderStr, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		// Default to ascending
		column := part
		desc := false

		// Try dot-separated format first (e.g., "column.desc")

		// Try dot-separated format first (e.g., "column.desc")
		switch {
		case strings.HasSuffix(part, ".desc"):
			column = strings.TrimSuffix(part, ".desc")
			desc = true
		case strings.HasSuffix(part, ".asc"):
			column = strings.TrimSuffix(part, ".asc")
		default:
			// Try space-separated format (e.g., "column desc" or "column DESC")
			parts := strings.Fields(part)
			if len(parts) == 2 {
				column = parts[0]
				direction := strings.ToLower(parts[1])
				if direction == "desc" {
					desc = true
				}
				// "asc" or anything else defaults to ascending
			} else if len(parts) == 1 {
				column = parts[0]
			}
			// If more than 2 parts, use the whole thing as column name (will likely fail, but let DB report error)
		}

		// Skip parts that reduce to an empty column (e.g. ".desc") rather
		// than emitting a degenerate OrderBy.
		if column == "" {
			continue
		}

		result = append(result, query.OrderBy{
			Column: column,
			Desc:   desc,
		})
	}

	return result, nil
}

// quoteSelectColumn validates a select column and renders it safely.
// Accepted forms are plain identifiers ("name") and JSONB access paths
// ("metadata.author.name" -> "metadata"->'author'->>'name'). Anything else
// (SQL expressions, casts, arithmetic) is rejected and simply omitted —
// expressions are never passed through verbatim.
func quoteSelectColumn(col string) string {
	col = strings.TrimSpace(col)
	if col == "" {
		return ""
	}
	parts := strings.Split(col, ".")
	for _, part := range parts {
		if !isValidIdentifier(part) {
			return ""
		}
	}
	if len(parts) == 1 {
		return quoteIdentifier(col)
	}

	// JSONB path: the first segment is the column, the rest are object keys.
	// The final extraction uses ->> so the value comes back as text.
	var sb strings.Builder
	sb.WriteString(quoteIdentifier(parts[0]))
	last := len(parts) - 1
	for i, key := range parts[1:] {
		op := "->"
		if i == last-1 {
			op = "->>"
		}
		fmt.Fprintf(&sb, " %s '%s'", op, strings.ReplaceAll(key, "'", "''"))
	}
	return sb.String()
}

// scanRowsToMaps scans pgx rows into a slice of maps
func scanRowsToMaps(rows pgx.Rows) ([]map[string]any, error) {
	var results []map[string]any

	fieldDescs := rows.FieldDescriptions()
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return nil, err
		}

		row := make(map[string]any)
		for i, fd := range fieldDescs {
			row[string(fd.Name)] = values[i]
		}
		results = append(results, row)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	return results, nil
}

// executeVectorSearch performs a semantic similarity search on a table with a vector column
func (t *QueryTableTool) executeVectorSearch(
	ctx context.Context,
	schema, table string,
	columns []string,
	filters []query.Filter,
	vectorSearch map[string]any,
	limit int,
	authCtx *mcp.AuthContext,
) (*mcp.ToolResult, error) {
	// Parse vector search parameters
	searchQuery, ok := vectorSearch["query"].(string)
	if !ok || searchQuery == "" {
		return nil, fmt.Errorf("vector_search.query is required")
	}

	vectorColumn, ok := vectorSearch["column"].(string)
	if !ok || vectorColumn == "" {
		return nil, fmt.Errorf("vector_search.column is required")
	}

	threshold := 0.7
	if th, ok := vectorSearch["threshold"].(float64); ok {
		threshold = th
	}

	// Check if embedding generator is configured
	if t.embeddingGenerator == nil {
		return &mcp.ToolResult{
			Content: []mcp.Content{mcp.ErrorContent("Vector search is not available: embedding generator not configured")},
			IsError: true,
		}, nil
	}

	// Generate embedding for the search query
	embedding, err := t.embeddingGenerator.GenerateEmbedding(ctx, searchQuery)
	if err != nil {
		return &mcp.ToolResult{
			Content: []mcp.Content{mcp.ErrorContent(fmt.Sprintf("Failed to generate embedding: %v", err))},
			IsError: true,
		}, nil
	}

	// Build vector search query
	sqlQuery, queryArgs := buildVectorSearchQuery(schema, table, columns, vectorColumn, embedding, filters, threshold, limit)

	log.Debug().
		Str("query", sqlQuery).
		Str("schema", schema).
		Str("table", table).
		Str("vector_column", vectorColumn).
		Float64("threshold", threshold).
		Msg("MCP: Executing query_table with vector search")

	// Execute query with RLS context
	var results []map[string]any
	err = executeWithRLS(ctx, t.db, authCtx, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlQuery, queryArgs...)
		if err != nil {
			return err
		}
		defer rows.Close()

		results, err = scanRowsToMaps(rows)
		return err
	})
	if err != nil {
		log.Error().Err(err).Str("query", sqlQuery).Msg("MCP: query_table vector search failed")
		return &mcp.ToolResult{
			Content: []mcp.Content{mcp.ErrorContent(fmt.Sprintf("Vector search failed: %s", sanitizeDBError(err)))},
			IsError: true,
		}, nil
	}

	// Serialize results to JSON
	resultJSON, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return &mcp.ToolResult{
			Content: []mcp.Content{mcp.ErrorContent(fmt.Sprintf("Failed to serialize results: %v", err))},
			IsError: true,
		}, nil
	}

	return &mcp.ToolResult{
		Content: []mcp.Content{mcp.TextContent(string(resultJSON))},
	}, nil
}

// buildVectorSearchQuery builds a SELECT query with vector similarity ordering
func buildVectorSearchQuery(
	schema, table string,
	columns []string,
	vectorColumn string,
	embedding []float32,
	filters []query.Filter,
	threshold float64,
	limit int,
) (string, []interface{}) {
	var args []interface{}
	argCounter := 1

	// Build SELECT clause with similarity score
	selectClause := "*"
	if len(columns) > 0 {
		quotedCols := make([]string, 0, len(columns))
		for _, col := range columns {
			if quoted := quoteIdentifier(col); quoted != "" {
				quotedCols = append(quotedCols, quoted)
			}
		}
		if len(quotedCols) > 0 {
			selectClause = strings.Join(quotedCols, ", ")
		}
	}

	// Add similarity score to select
	quotedVectorCol := quoteIdentifier(vectorColumn)
	similarityExpr := fmt.Sprintf("1 - (%s <=> $%d::vector) AS similarity", quotedVectorCol, argCounter)
	args = append(args, embeddingToString(embedding))
	argCounter++

	// Build query with similarity
	sqlQuery := fmt.Sprintf("SELECT %s, %s FROM %s.%s",
		selectClause,
		similarityExpr,
		quoteIdentifier(schema),
		quoteIdentifier(table))

	// Build WHERE clause (including threshold filter)
	var conditions []string

	// Add similarity threshold condition
	conditions = append(conditions, fmt.Sprintf("1 - (%s <=> $1::vector) >= %f", quotedVectorCol, threshold))

	// Add other filters
	for _, filter := range filters {
		quotedCol := quoteIdentifier(filter.Column)
		if quotedCol == "" {
			continue
		}

		condition, arg := filterToSQL(filter, quotedCol, argCounter)
		if condition != "" {
			conditions = append(conditions, condition)
			if arg != nil {
				args = append(args, arg)
				argCounter++
			}
		}
	}

	if len(conditions) > 0 {
		sqlQuery += " WHERE " + strings.Join(conditions, " AND ")
	}

	// Order by similarity (most similar first)
	sqlQuery += fmt.Sprintf(" ORDER BY %s <=> $1::vector", quotedVectorCol)

	// Add limit
	sqlQuery += fmt.Sprintf(" LIMIT %d", limit)

	return sqlQuery, args
}

// sanitizeDBError keeps application error messages intact but routes
// PostgreSQL errors through the shared sanitizer so raw server messages
// (which can embed SQL fragments or internal details) are never returned
// to MCP clients.
func sanitizeDBError(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return database.SanitizeErrorMessage(err)
	}
	return err.Error()
}

// embeddingToString converts a float32 embedding slice to a PostgreSQL vector string
func embeddingToString(embedding []float32) string {
	parts := make([]string, len(embedding))
	for i, v := range embedding {
		parts[i] = fmt.Sprintf("%f", v)
	}
	return "[" + strings.Join(parts, ",") + "]"
}
