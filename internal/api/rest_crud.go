package api

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"github.com/nimbleflux/fluxbase/internal/database"
	"github.com/nimbleflux/fluxbase/internal/middleware"
)

// isAdminUser checks if the request is from an admin or instance_admin user
func isAdminUser(c fiber.Ctx) bool {
	role, ok := c.Locals("user_role").(string)
	return ok && (role == "admin" || role == "instance_admin" || role == "tenant_service" || role == "service_role")
}

// injectTenantID adds tenant_id from the current tenant context into the
// request data map if the table has a tenant_id column and the caller didn't
// provide one. This is necessary because user-created tables lack the
// auto-populate triggers that internal Fluxbase tables have.
func injectTenantID(data map[string]interface{}, c fiber.Ctx, table database.TableInfo) bool {
	if table.GetColumn("tenant_id") == nil {
		return false
	}
	if _, exists := data["tenant_id"]; exists {
		return false
	}
	tenantID := middleware.GetTenantID(c)
	if tenantID == "" {
		return false
	}
	data["tenant_id"] = tenantID
	return true
}

// isTenantWriteBlocked returns true when tenant context is active but the table
// has no tenant_id column. This prevents writing non-isolated data in multi-tenant mode.
func isTenantWriteBlocked(c fiber.Ctx, table database.TableInfo) bool {
	tenantID := middleware.GetTenantID(c)
	if tenantID == "" {
		return false
	}
	if isDefault, _ := c.Locals("is_default_tenant").(bool); isDefault {
		return false
	}
	return table.GetColumn("tenant_id") == nil
}

// makeGetHandler creates a GET handler for listing records
func (h *RESTHandler) makeGetHandler(table database.TableInfo) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx := c.RequestCtx()

		// Parse raw query string to preserve multiple values for the same key
		// (e.g., recorded_at=gte.2025-01-01&recorded_at=lte.2025-12-31)
		// Note: c.Queries() returns map[string]string which loses duplicate keys
		rawQuery := string(c.Request().URI().QueryString())
		urlValues, err := url.ParseQuery(rawQuery)
		if err != nil {
			return SendBadRequest(c, fmt.Sprintf("Invalid query string: %v", err), ErrCodeInvalidInput)
		}

		// Parse query parameters
		// Admin users bypass max_total_results to allow browsing all data
		opts := ParseOptions{BypassMaxTotalResults: isAdminUser(c)}
		params, err := h.parser.ParseWithOptions(urlValues, opts)
		if err != nil {
			return SendBadRequest(c, fmt.Sprintf("Invalid query parameters: %v", err), ErrCodeInvalidInput)
		}

		// PostgREST compat: honor "Prefer: count=exact" as ?count=exact
		if params.Count == "" && strings.Contains(c.Get("Prefer"), "count=exact") {
			params.Count = CountExact
		}

		// Build SELECT query using fresh metadata
		query, args, err := h.buildSelectQuery(table, params)
		if err != nil {
			return SendBadRequest(c, fmt.Sprintf("Invalid query parameters: %v", err), ErrCodeInvalidInput)
		}

		// Set target schema for tenant-aware pool routing
		middleware.SetTargetSchema(c, table.Schema)

		// Execute query with RLS context
		var results []map[string]interface{}
		err = middleware.WrapWithRLS(ctx, h.db, c, func(tx pgx.Tx) error {
			log.Debug().Str("query", query).Interface("args", args).Msg("Executing SELECT query")
			rows, err := tx.Query(ctx, query, args...)
			if err != nil {
				log.Error().Err(err).Str("query", query).Msg("Failed to execute query")
				return err
			}
			defer rows.Close()

			// Convert rows to JSON
			results, err = pgxRowsToJSON(rows)
			log.Debug().Int("count", len(results)).Msg("Query results")
			return err
		})
		if err != nil {
			log.Error().Err(err).Str("table", fmt.Sprintf("%s.%s", table.Schema, table.Name)).Msg("Failed to fetch records")
			return SendInternalError(c, "Failed to fetch records")
		}

		// Handle count if requested
		if params.Count != CountNone && params.Count != "" {
			count, err := h.getCount(ctx, c, table, params)
			if err != nil {
				log.Warn().Err(err).Msg("Failed to get count")
			} else if len(results) == 0 {
				// PostgREST compat: an empty result set has no range
				c.Set("Content-Range", "*/0")
			} else {
				c.Set("Content-Range", fmt.Sprintf("0-%d/%d", len(results)-1, count))
			}
		}

		return c.JSON(results)
	}
}

// makeGetByIdHandler creates a GET handler for fetching a single record
func (h *RESTHandler) makeGetByIdHandler(table database.TableInfo) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx := c.RequestCtx()
		id := c.Params("id")

		// Determine primary key column
		pkColumn := "id"
		if len(table.PrimaryKey) > 0 {
			pkColumn = table.PrimaryKey[0]
		}

		// Build query - quote identifiers to prevent SQL injection
		query := fmt.Sprintf(
			`SELECT * FROM "%s"."%s" WHERE "%s" = $1`,
			table.Schema, table.Name, pkColumn,
		)

		// Set target schema for tenant-aware pool routing
		middleware.SetTargetSchema(c, table.Schema)

		// Execute query with RLS context
		var results []map[string]interface{}
		err := middleware.WrapWithRLS(ctx, h.db, c, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, query, id)
			if err != nil {
				return err
			}
			defer rows.Close()

			// Convert to JSON
			results, err = pgxRowsToJSON(rows)
			return err
		})
		if err != nil {
			return SendInternalError(c, "Failed to fetch record")
		}

		if len(results) == 0 {
			return SendNotFound(c, "Record not found")
		}

		return c.JSON(results[0])
	}
}

// makePostHandler creates a POST handler for creating records (single or batch)
func (h *RESTHandler) makePostHandler(table database.TableInfo) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx := c.RequestCtx()

		if isTenantWriteBlocked(c, table) {
			return SendForbidden(c, "Cannot write to tables without tenant_id column when tenant context is active", ErrCodeAccessDenied)
		}

		// Check for upsert preferences. PostgREST semantics: a merge-duplicates
		// upsert sets every non-conflict column to NULL for fields the payload
		// omits; `Prefer: missing=default` keeps the existing values instead
		// (what Supabase's defaultToNull:false requests).
		preferHeader := c.Get("Prefer", "")
		isUpsert := strings.Contains(preferHeader, "resolution=merge-duplicates") || strings.Contains(preferHeader, "resolution=ignore-duplicates")
		ignoreDuplicates := strings.Contains(preferHeader, "resolution=ignore-duplicates")
		keepMissingValues := strings.Contains(preferHeader, "missing=default")

		// Get custom conflict target from query parameter
		onConflict := c.Query("on_conflict", "")

		// Try to parse as array first (batch insert)
		var dataArray []map[string]interface{}
		if err := c.Bind().Body(&dataArray); err == nil && len(dataArray) > 0 {
			// Batch insert
			return h.batchInsert(ctx, c, table, dataArray, isUpsert, ignoreDuplicates, keepMissingValues, onConflict)
		}

		// Otherwise parse as single object
		var data map[string]interface{}
		if err := ParseBody(c, &data); err != nil {
			return err
		}

		injectTenantID(data, c, table)

		// Build INSERT query
		columns := make([]string, 0, len(data))     // Quoted column names for SQL
		columnNames := make([]string, 0, len(data)) // Unquoted column names for conflict checking
		values := make([]interface{}, 0, len(data))
		placeholders := make([]string, 0, len(data))

		i := 1
		for col, val := range data {
			// Validate column exists
			if !h.columnExists(table, col) {
				return SendBadRequest(c, fmt.Sprintf("Unknown column: %s", col), ErrCodeInvalidInput)
			}

			columns = append(columns, quoteIdentifier(col))
			columnNames = append(columnNames, col)

			// Check if value is GeoJSON and needs PostGIS conversion
			//nolint:gocritic // Error handling flow, not switch-compatible
			if isGeoJSON(val) {
				// Convert GeoJSON to JSON string and use ST_GeomFromGeoJSON
				geoJSON, err := json.Marshal(val)
				if err != nil {
					return SendBadRequest(c, fmt.Sprintf("Invalid GeoJSON for column %s: %v", col, err), ErrCodeInvalidInput)
				}
				values = append(values, string(geoJSON))
				placeholders = append(placeholders, fmt.Sprintf("ST_GeomFromGeoJSON($%d)", i))
			} else if isPartialGeoJSON(val) {
				// Value looks like GeoJSON but is incomplete - return validation error
				return SendBadRequest(c, fmt.Sprintf("Invalid GeoJSON for column %s: missing required 'coordinates' field", col), ErrCodeInvalidInput)
			} else {
				values = append(values, val)
				placeholders = append(placeholders, fmt.Sprintf("$%d", i))
			}
			i++
		}

		query := fmt.Sprintf(
			`INSERT INTO "%s"."%s" (%s) VALUES (%s)`,
			table.Schema, table.Name,
			strings.Join(columns, ", "),
			strings.Join(placeholders, ", "),
		)

		// Add ON CONFLICT clause for upsert
		if isUpsert {
			// Use custom conflict target if provided, otherwise auto-detect
			var conflictTarget string
			var conflictTargetColumns []string

			if onConflict != "" {
				// Validate and quote custom conflict target columns
				conflictCols := strings.Split(onConflict, ",")
				quotedConflictCols := make([]string, 0, len(conflictCols))
				for _, col := range conflictCols {
					col = strings.TrimSpace(col)
					if !h.columnExists(table, col) {
						return SendBadRequest(c, fmt.Sprintf("Unknown column in on_conflict: %s", col), ErrCodeInvalidInput)
					}
					quotedConflictCols = append(quotedConflictCols, quoteIdentifier(col))
					conflictTargetColumns = append(conflictTargetColumns, col)
				}
				conflictTarget = strings.Join(quotedConflictCols, ", ")
			} else {
				conflictTarget = h.getConflictTarget(table)
				conflictTargetColumns = h.getConflictTargetUnquoted(table)
			}

			if conflictTarget == "" {
				return SendBadRequest(c, "Cannot perform upsert: table has no primary key or unique constraint", ErrCodeInvalidInput)
			}

			// Handle ignore duplicates (DO NOTHING)
			if ignoreDuplicates {
				query += fmt.Sprintf(
					" ON CONFLICT (%s) DO NOTHING",
					conflictTarget,
				)
			} else {
				// Build UPDATE SET clause (all columns except conflict target)
				updateClauses := make([]string, 0)

				if keepMissingValues {
					// missing=default: update only the columns the payload provided
					for i, col := range columns {
						// Skip columns that are part of the conflict target (use unquoted name for comparison)
						if !h.isInConflictTarget(columnNames[i], conflictTargetColumns) {
							// col is already quoted
							updateClauses = append(updateClauses, fmt.Sprintf("%s = EXCLUDED.%s", col, col))
						}
					}
				} else {
					// PostgREST default: missing columns are set to NULL
					for _, tableCol := range table.Columns {
						if h.isInConflictTarget(tableCol.Name, conflictTargetColumns) {
							continue
						}
						quotedCol := quoteIdentifier(tableCol.Name)
						provided := false
						for _, providedCol := range columnNames {
							if providedCol == tableCol.Name {
								provided = true
								break
							}
						}
						if provided {
							updateClauses = append(updateClauses, fmt.Sprintf("%s = EXCLUDED.%s", quotedCol, quotedCol))
						} else {
							updateClauses = append(updateClauses, fmt.Sprintf("%s = NULL", quotedCol))
						}
					}
				}

				if len(updateClauses) > 0 {
					query += fmt.Sprintf(
						" ON CONFLICT (%s) DO UPDATE SET %s",
						conflictTarget,
						strings.Join(updateClauses, ", "),
					)
				} else {
					query += fmt.Sprintf(
						" ON CONFLICT (%s) DO NOTHING",
						conflictTarget,
					)
				}
			}
		}

		query += buildReturningClause(table)

		// Set target schema for tenant-aware pool routing
		middleware.SetTargetSchema(c, table.Schema)

		// Execute query with RLS context
		var results []map[string]interface{}
		if err := middleware.WrapWithRLS(ctx, h.db, c, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, query, values...)
			if err != nil {
				log.Error().Err(err).Str("query", query).Msg("Failed to insert record")
				return err
			}
			defer rows.Close()

			// Convert to JSON
			results, err = pgxRowsToJSON(rows)
			return err
		}); err != nil {
			return handleDatabaseError(c, err, "create record")
		}

		if len(results) == 0 {
			// INSERT with RETURNING 0 rows typically indicates RLS policy blocked the operation
			return h.handleRLSViolation(c, "INSERT", fmt.Sprintf("%s.%s", table.Schema, table.Name))
		}

		return c.Status(201).JSON(results[0])
	}
}

// makePutHandler creates a PUT handler for replacing records
func (h *RESTHandler) makePutHandler(table database.TableInfo) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx := c.RequestCtx()
		id := c.Params("id")

		if isTenantWriteBlocked(c, table) {
			return SendForbidden(c, "Cannot write to tables without tenant_id column when tenant context is active", ErrCodeAccessDenied)
		}

		// Parse request body
		var data map[string]interface{}
		if err := ParseBody(c, &data); err != nil {
			return err
		}

		// Determine primary key column
		pkColumn := "id"
		if len(table.PrimaryKey) > 0 {
			pkColumn = table.PrimaryKey[0]
		}

		// Build UPDATE query
		setClauses := make([]string, 0, len(data))
		values := make([]interface{}, 0, len(data)+1)

		i := 1
		for col, val := range data {
			// Skip primary key in update
			if col == pkColumn {
				continue
			}

			// Validate column exists
			if !h.columnExists(table, col) {
				return SendBadRequest(c, fmt.Sprintf("Unknown column: %s", col), ErrCodeInvalidInput)
			}

			// Check if value is GeoJSON and needs PostGIS conversion
			quotedCol := quoteIdentifier(col)
			if isGeoJSON(val) {
				// Convert GeoJSON to JSON string and use ST_GeomFromGeoJSON
				geoJSON, err := json.Marshal(val)
				if err != nil {
					return SendBadRequest(c, fmt.Sprintf("Invalid GeoJSON for column %s: %v", col, err), ErrCodeInvalidInput)
				}
				setClauses = append(setClauses, fmt.Sprintf("%s = ST_GeomFromGeoJSON($%d)", quotedCol, i))
				values = append(values, string(geoJSON))
			} else {
				setClauses = append(setClauses, fmt.Sprintf("%s = $%d", quotedCol, i))
				values = append(values, val)
			}
			i++
		}

		values = append(values, id)

		query := fmt.Sprintf(
			`UPDATE "%s"."%s" SET %s WHERE %s = $%d`,
			table.Schema, table.Name,
			strings.Join(setClauses, ", "),
			quoteIdentifier(pkColumn), i,
		) + buildReturningClause(table)

		// Set target schema for tenant-aware pool routing
		middleware.SetTargetSchema(c, table.Schema)

		// Execute query with RLS context
		var results []map[string]interface{}
		err := middleware.WrapWithRLS(ctx, h.db, c, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, query, values...)
			if err != nil {
				log.Error().Err(err).Str("query", query).Msg("Failed to update record")
				return err
			}
			defer rows.Close()

			// Convert to JSON
			results, err = pgxRowsToJSON(rows)
			return err
		})
		if err != nil {
			return handleDatabaseError(c, err, "update record")
		}

		if len(results) == 0 {
			// UPDATE with RETURNING 0 rows could be either RLS blocking or record doesn't exist
			// For authenticated users, assume RLS issue for better debugging (403 vs 404)
			return h.handleRLSViolation(c, "UPDATE", fmt.Sprintf("%s.%s", table.Schema, table.Name))
		}

		return c.JSON(results[0])
	}
}

// makePatchHandler creates a PATCH handler for partial updates
func (h *RESTHandler) makePatchHandler(table database.TableInfo) fiber.Handler {
	// PATCH is the same as PUT but allows partial updates
	return h.makePutHandler(table)
}

// makeDeleteHandler creates a DELETE handler for removing records
func (h *RESTHandler) makeDeleteHandler(table database.TableInfo) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx := c.RequestCtx()
		id := c.Params("id")

		if isTenantWriteBlocked(c, table) {
			return SendForbidden(c, "Cannot write to tables without tenant_id column when tenant context is active", ErrCodeAccessDenied)
		}

		// Determine primary key column
		pkColumn := "id"
		if len(table.PrimaryKey) > 0 {
			pkColumn = table.PrimaryKey[0]
		}

		// Build DELETE query - quote identifiers to prevent SQL injection
		query := fmt.Sprintf(
			`DELETE FROM "%s"."%s" WHERE "%s" = $1`,
			table.Schema, table.Name, pkColumn,
		) + buildReturningClause(table)

		// Set target schema for tenant-aware pool routing
		middleware.SetTargetSchema(c, table.Schema)

		// Execute query with RLS context
		var results []map[string]interface{}
		err := middleware.WrapWithRLS(ctx, h.db, c, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, query, id)
			if err != nil {
				return err
			}
			defer rows.Close()

			// Convert to JSON to check if record existed
			results, err = pgxRowsToJSON(rows)
			return err
		})
		if err != nil {
			return handleDatabaseError(c, err, "delete record")
		}

		if len(results) == 0 {
			// DELETE with RETURNING 0 rows could be either RLS blocking or record doesn't exist
			// For authenticated users, assume RLS issue for better debugging (403 vs 404)
			return h.handleRLSViolation(c, "DELETE", fmt.Sprintf("%s.%s", table.Schema, table.Name))
		}

		return c.Status(204).Send(nil)
	}
}

// fiber:context-methods migrated
