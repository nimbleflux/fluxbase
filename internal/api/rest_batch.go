package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"github.com/nimbleflux/fluxbase/internal/database"
	apperrors "github.com/nimbleflux/fluxbase/internal/errors"
	"github.com/nimbleflux/fluxbase/internal/middleware"
)

// batchInsert handles batch insert operations
func (h *RESTHandler) batchInsert(ctx context.Context, c fiber.Ctx, table database.TableInfo, dataArray []map[string]interface{}, isUpsert bool, ignoreDuplicates bool, keepMissingValues bool, onConflict string) error {
	if len(dataArray) == 0 {
		return SendBadRequest(c, "Empty array provided", ErrCodeInvalidInput)
	}

	// Validate batch size limit (H-4)
	if h.config.API.MaxBatchSize > 0 && len(dataArray) > h.config.API.MaxBatchSize {
		return SendBadRequest(c, fmt.Sprintf("Batch size %d exceeds maximum allowed batch size of %d", len(dataArray), h.config.API.MaxBatchSize), ErrCodeInvalidInput)
	}

	// Auto-inject tenant_id into all records if the table has the column
	if table.GetColumn("tenant_id") != nil {
		tenantID := middleware.GetTenantID(c)
		if tenantID != "" {
			for _, record := range dataArray {
				if _, exists := record["tenant_id"]; !exists {
					record["tenant_id"] = tenantID
				}
			}
		}
	}

	// Get all unique columns from the first record
	firstRecord := dataArray[0]
	columns := make([]string, 0, len(firstRecord))     // Quoted column names for SQL
	columnNames := make([]string, 0, len(firstRecord)) // Unquoted column names for conflict checking
	for col := range firstRecord {
		if !h.columnExists(table, col) {
			return SendBadRequest(c, fmt.Sprintf("Unknown column: %s", col), ErrCodeInvalidInput)
		}
		columns = append(columns, quoteIdentifier(col))
		columnNames = append(columnNames, col)
	}

	// Build VALUES clauses
	var valueClauses []string
	var values []interface{}
	argCounter := 1

	for _, record := range dataArray {
		placeholders := make([]string, len(columnNames))
		for i, col := range columnNames {
			val, exists := record[col]
			if !exists {
				val = nil // Use NULL for missing columns
			}

			// Check if value is GeoJSON and needs PostGIS conversion
			if isGeoJSON(val) {
				// Convert GeoJSON to JSON string and use ST_GeomFromGeoJSON
				geoJSON, err := json.Marshal(val)
				if err != nil {
					return SendBadRequest(c, fmt.Sprintf("Invalid GeoJSON for column %s: %v", col, err), ErrCodeInvalidInput)
				}
				values = append(values, string(geoJSON))
				placeholders[i] = fmt.Sprintf("ST_GeomFromGeoJSON($%d)", argCounter)
			} else {
				values = append(values, val)
				placeholders[i] = fmt.Sprintf("$%d", argCounter)
			}
			argCounter++
		}
		valueClauses = append(valueClauses, fmt.Sprintf("(%s)", strings.Join(placeholders, ", ")))
	}

	query := fmt.Sprintf(
		`INSERT INTO "%s"."%s" (%s) VALUES %s`,
		table.Schema, table.Name,
		strings.Join(columns, ", "),
		strings.Join(valueClauses, ", "),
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

			// PostgREST default: set missing columns to NULL, unless the caller
			// asked for column defaults via `missing=default` (Supabase's
			// defaultToNull:false) — then update only the provided columns.
			if !keepMissingValues {
				// Get all columns from table and set them either to EXCLUDED.column or NULL
				for _, tableCol := range table.Columns {
					colName := tableCol.Name
					// Skip columns that are part of the conflict target
					if h.isInConflictTarget(colName, conflictTargetColumns) {
						continue
					}

					quotedColName := quoteIdentifier(colName)

					// Check if column was provided in the data
					columnProvided := false
					for _, providedCol := range columnNames {
						if providedCol == colName {
							columnProvided = true
							break
						}
					}

					if columnProvided {
						// Use the provided value
						updateClauses = append(updateClauses, fmt.Sprintf("%s = EXCLUDED.%s", quotedColName, quotedColName))
					} else {
						// Set to NULL (missing column)
						updateClauses = append(updateClauses, fmt.Sprintf("%s = NULL", quotedColName))
					}
				}
			} else {
				// Only update columns that were provided
				for i, col := range columns {
					// Skip columns that are part of the conflict target (use unquoted name for comparison)
					if !h.isInConflictTarget(columnNames[i], conflictTargetColumns) {
						// col is already quoted
						updateClauses = append(updateClauses, fmt.Sprintf("%s = EXCLUDED.%s", col, col))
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
	err := middleware.WrapWithRLS(ctx, h.db, c, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, query, values...)
		if err != nil {
			log.Error().Err(err).Str("query", query).Msg("Failed to batch insert records")
			return err
		}
		defer rows.Close()

		// Convert to JSON
		results, err = pgxRowsToJSON(rows)
		return err
	})
	if err != nil {
		return handleDatabaseError(c, err, "create records")
	}

	// Set affected count headers
	affectedCount := len(results)
	c.Set("Content-Range", fmt.Sprintf("*/%d", affectedCount))
	c.Set("X-Affected-Count", fmt.Sprintf("%d", affectedCount))

	// Check Prefer header for response format
	prefer := c.Get("Prefer")
	switch {
	case strings.Contains(prefer, "return=minimal"):
		return c.Status(201).Send(nil)
	case strings.Contains(prefer, "return=headers-only"):
		return c.Status(201).JSON(fiber.Map{"affected": affectedCount})
	default:
		// return=representation or no preference - return full records
		return c.Status(201).JSON(results)
	}
}

// makeBatchPatchHandler creates a PATCH handler for batch updates with filters
func (h *RESTHandler) makeBatchPatchHandler(table database.TableInfo) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx := c.RequestCtx()

		// Parse request body
		var data map[string]interface{}
		if err := ParseBody(c, &data); err != nil {
			return err
		}

		if len(data) == 0 {
			return SendBadRequest(c, "No fields to update", ErrCodeInvalidInput)
		}

		// Parse raw query string to preserve multiple values for the same key
		rawQuery := string(c.Request().URI().QueryString())
		urlValues, err := url.ParseQuery(rawQuery)
		if err != nil {
			return SendBadRequest(c, fmt.Sprintf("Invalid query string: %v", err), ErrCodeInvalidInput)
		}

		params, err := h.parser.Parse(urlValues)
		if err != nil {
			return SendBadRequest(c, fmt.Sprintf("Invalid query parameters: %v", err), ErrCodeInvalidInput)
		}

		// Build SET clause
		setClauses := make([]string, 0, len(data))
		values := make([]interface{}, 0, len(data))
		argCounter := 1

		for col, val := range data {
			if !h.columnExists(table, col) {
				return SendBadRequest(c, fmt.Sprintf("Unknown column: %s", col), ErrCodeInvalidInput)
			}

			quotedCol := quoteIdentifier(col)
			// Check if value is GeoJSON and needs PostGIS conversion
			if isGeoJSON(val) {
				// Convert GeoJSON to JSON string and use ST_GeomFromGeoJSON
				geoJSON, err := json.Marshal(val)
				if err != nil {
					return SendBadRequest(c, fmt.Sprintf("Invalid GeoJSON for column %s: %v", col, err), ErrCodeInvalidInput)
				}
				setClauses = append(setClauses, fmt.Sprintf("%s = ST_GeomFromGeoJSON($%d)", quotedCol, argCounter))
				values = append(values, string(geoJSON))
			} else {
				setClauses = append(setClauses, fmt.Sprintf("%s = $%d", quotedCol, argCounter))
				values = append(values, val)
			}
			argCounter++
		}

		// Require at least one filter for safety, consistent with batch delete;
		// an unfiltered PATCH would update every row in the table
		if len(params.Filters) == 0 {
			return SendBadRequest(c, "Batch update requires at least one filter. Use PATCH /:id for single record updates", ErrCodeInvalidInput)
		}

		// Build WHERE clause from filters
		whereSQL, whereArgs, err := params.buildWhereClause(&argCounter)
		if err != nil {
			return SendBadRequest(c, fmt.Sprintf("Invalid query parameters: %v", err), ErrCodeInvalidInput)
		}
		values = append(values, whereArgs...)

		// Build UPDATE query
		query := fmt.Sprintf(
			`UPDATE "%s"."%s" SET %s`,
			table.Schema, table.Name,
			strings.Join(setClauses, ", "),
		)

		if whereSQL != "" {
			query += " WHERE " + whereSQL
		}

		query += buildReturningClause(table)

		// Set target schema for tenant-aware pool routing
		middleware.SetTargetSchema(c, table.Schema)

		// Execute query with RLS context
		var results []map[string]interface{}
		err = middleware.WrapWithRLS(ctx, h.db, c, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, query, values...)
			if err != nil {
				log.Error().Err(err).Str("query", query).Msg("Failed to batch update records")
				return err
			}
			defer rows.Close()

			// Convert to JSON
			results, err = pgxRowsToJSON(rows)
			return err
		})
		if err != nil {
			return handleDatabaseError(c, err, "update records")
		}

		// Set affected count headers
		affectedCount := len(results)
		c.Set("Content-Range", fmt.Sprintf("*/%d", affectedCount))
		c.Set("X-Affected-Count", fmt.Sprintf("%d", affectedCount))

		// Check Prefer header for response format
		prefer := c.Get("Prefer")
		switch {
		case strings.Contains(prefer, "return=minimal"):
			return c.Status(200).Send(nil)
		case strings.Contains(prefer, "return=headers-only"):
			return apperrors.SendAffected(c, affectedCount)
		default:
			// return=representation or no preference - return full records
			return c.JSON(results)
		}
	}
}

// makeBatchDeleteHandler creates a DELETE handler for batch deletes with filters
func (h *RESTHandler) makeBatchDeleteHandler(table database.TableInfo) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx := c.RequestCtx()

		// Parse raw query string to preserve multiple values for the same key
		rawQuery := string(c.Request().URI().QueryString())
		urlValues, err := url.ParseQuery(rawQuery)
		if err != nil {
			return SendBadRequest(c, fmt.Sprintf("Invalid query string: %v", err), ErrCodeInvalidInput)
		}

		params, err := h.parser.Parse(urlValues)
		if err != nil {
			return SendBadRequest(c, fmt.Sprintf("Invalid query parameters: %v", err), ErrCodeInvalidInput)
		}

		// Require at least one filter for safety
		if len(params.Filters) == 0 {
			return SendBadRequest(c, "Batch delete requires at least one filter. Use DELETE /:id for single deletes", ErrCodeInvalidInput)
		}

		// Build WHERE clause from filters
		argCounter := 1
		whereSQL, whereArgs, err := params.buildWhereClause(&argCounter)
		if err != nil {
			return SendBadRequest(c, fmt.Sprintf("Invalid query parameters: %v", err), ErrCodeInvalidInput)
		}

		// Build DELETE query
		query := fmt.Sprintf(
			`DELETE FROM "%s"."%s" WHERE %s`,
			table.Schema, table.Name, whereSQL,
		) + buildReturningClause(table)

		// Set target schema for tenant-aware pool routing
		middleware.SetTargetSchema(c, table.Schema)

		// Execute query with RLS context
		var results []map[string]interface{}
		err = middleware.WrapWithRLS(ctx, h.db, c, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, query, whereArgs...)
			if err != nil {
				log.Error().Err(err).Str("query", query).Msg("Failed to batch delete records")
				return err
			}
			defer rows.Close()

			// Convert to JSON
			results, err = pgxRowsToJSON(rows)
			return err
		})
		if err != nil {
			return handleDatabaseError(c, err, "delete records")
		}

		// Set affected count headers
		affectedCount := len(results)
		c.Set("Content-Range", fmt.Sprintf("*/%d", affectedCount))
		c.Set("X-Affected-Count", fmt.Sprintf("%d", affectedCount))

		// Check Prefer header for response format
		prefer := c.Get("Prefer")
		switch {
		case strings.Contains(prefer, "return=minimal"):
			return c.Status(200).Send(nil)
		case strings.Contains(prefer, "return=headers-only"):
			return apperrors.SendAffected(c, affectedCount)
		default:
			// return=representation or no preference - return deleted records with count
			return c.Status(200).JSON(fiber.Map{
				"affected": affectedCount,
				"records":  results,
			})
		}
	}
}

// fiber:context-methods migrated
