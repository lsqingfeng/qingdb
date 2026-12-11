package service

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"qingdb/internal/driver"
	"qingdb/internal/model"
)

func (s *Service) ListSchemas(id string) ([]model.SchemaInfo, error) {
	return s.ListSchemasContext(s.ctx, id)
}

func (s *Service) ListSchemasContext(parent context.Context, id string) ([]model.SchemaInfo, error) {
	p, err := s.connectedPool(id)
	if err != nil {
		return nil, err
	}
	if p.redis != nil {
		return redisSchemas(parent, p)
	}
	return withConnectionContext(parent, s, id, func(ctx context.Context, p *pool, conn *sql.Conn) ([]model.SchemaInfo, error) {
		scan := func(rows *sql.Rows) (model.SchemaInfo, error) {
			var item model.SchemaInfo
			err := rows.Scan(&item.Name, &item.IsDefault)
			return item, err
		}
		items, err := collect(ctx, conn, p.dialect.SchemasSQL(), nil, scan)
		if err != nil && ctx.Err() == nil {
			if fallback, ok := p.dialect.(driver.SchemasFallbackDialect); ok {
				return collect(ctx, conn, fallback.SchemasFallbackSQL(), nil, scan)
			}
		}
		return items, err
	})
}

func (s *Service) ListTables(id, schema string) ([]model.TableItem, error) {
	items, _, err := s.ListTablesContext(s.ctx, id, schema)
	return items, err
}

func (s *Service) ListTablesContext(parent context.Context, id, schema string) ([]model.TableItem, string, error) {
	p, err := s.connectedPool(id)
	if err != nil {
		return nil, "", err
	}
	if p.redis != nil {
		return []model.TableItem{}, schema, nil
	}
	items, err := withConnectionContext(parent, s, id, func(ctx context.Context, p *pool, conn *sql.Conn) ([]model.TableItem, error) {
		resolved, err := schemaName(ctx, p.dialect, conn, schema)
		if err != nil {
			return nil, err
		}
		schema = resolved
		query, args := p.dialect.TablesSQL(schema)
		return collect(ctx, conn, query, args, func(rows *sql.Rows) (model.TableItem, error) {
			var item model.TableItem
			err := rows.Scan(&item.Schema, &item.Name, &item.Type, &item.Comment, &item.RowsEst)
			return item, err
		})
	})
	return items, schema, err
}

func (s *Service) GetTableMeta(id, schema, table string) (model.TableMeta, error) {
	return s.GetTableMetaContext(s.ctx, id, schema, table)
}

func (s *Service) GetTableMetaContext(parent context.Context, id, schema, table string) (model.TableMeta, error) {
	return withConnectionContext(parent, s, id, func(ctx context.Context, p *pool, conn *sql.Conn) (model.TableMeta, error) {
		d := p.dialect
		schema, err := schemaName(ctx, d, conn, schema)
		if err != nil {
			return model.TableMeta{}, err
		}
		cols, err := listColumns(ctx, d, conn, schema, table)
		if err != nil {
			return model.TableMeta{}, err
		}
		if len(cols) == 0 {
			return model.TableMeta{}, fmt.Errorf("table or view %q not found in schema %q", table, schema)
		}
		indexes, err := listIndexes(ctx, d, conn, schema, table)
		if err != nil {
			return model.TableMeta{}, err
		}
		ddl, err := d.DDL(ctx, conn, schema, table, cols)
		if err != nil {
			return model.TableMeta{}, err
		}
		return model.TableMeta{Schema: schema, Table: table, Columns: cols, Indexes: indexes, DDL: ddl}, nil
	})
}

func listColumns(ctx context.Context, d driver.Dialect, db driver.Queryer, schema, table string) ([]model.ColumnInfo, error) {
	query, args := d.ColumnsSQL(schema, table)
	return collect(ctx, db, query, args, func(rows *sql.Rows) (model.ColumnInfo, error) {
		var col model.ColumnInfo
		var defaultVal, comment sql.NullString
		err := rows.Scan(&col.Name, &col.DataType, &col.Nullable, &defaultVal, &col.IsPrimaryKey, &comment, &col.Ordinal)
		col.DefaultVal, col.Comment = defaultVal.String, comment.String
		return col, err
	})
}

func listIndexes(ctx context.Context, d driver.Dialect, db driver.Queryer, schema, table string) ([]model.IndexInfo, error) {
	query, args := d.IndexesSQL(schema, table)
	type indexColumn struct {
		name, kind string
		column     sql.NullString
		unique     bool
	}
	parts, err := collect(ctx, db, query, args, func(rows *sql.Rows) (indexColumn, error) {
		var part indexColumn
		err := rows.Scan(&part.name, &part.column, &part.unique, &part.kind)
		return part, err
	})
	if err != nil {
		return nil, err
	}
	indexes := []model.IndexInfo{}
	for _, part := range parts {
		last := len(indexes) - 1
		if last < 0 || indexes[last].Name != part.name {
			indexes = append(indexes, model.IndexInfo{Name: part.name, Unique: part.unique, Type: part.kind, Columns: []string{}})
			last++
		}
		if part.column.Valid {
			indexes[last].Columns = append(indexes[last].Columns, part.column.String)
		}
	}
	return indexes, nil
}

func collect[T any](ctx context.Context, db driver.Queryer, query string, args []any, scan func(*sql.Rows) (T, error)) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []T{}
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return items, rows.Err()
}

func (s *Service) GetTableData(ctx context.Context, req model.TableDataRequest) (model.TableDataResult, error) {
	if req.Page == 0 {
		req.Page = 1
	}
	if req.PageSize == 0 {
		req.PageSize = defaultPageSize
	}
	return withConnectionContext(ctx, s, req.ConnID, func(ctx context.Context, p *pool, conn *sql.Conn) (model.TableDataResult, error) {
		start := time.Now()
		req, cols, err := prepareTableRequest(ctx, p, conn, req)
		if err != nil {
			return model.TableDataResult{}, err
		}
		query, args, err := p.dialect.BuildPageQuery(req)
		if err != nil {
			return model.TableDataResult{}, err
		}
		count, countArgs, err := p.dialect.BuildCountQuery(req)
		if err != nil {
			return model.TableDataResult{}, err
		}
		result := model.TableDataResult{Page: req.Page, PageSize: req.PageSize, QuerySQL: query, ColumnInfo: cols}
		if err := conn.QueryRowContext(ctx, count, queryArgs(p, countArgs)...).Scan(&result.TotalRows); err != nil {
			return model.TableDataResult{}, err
		}
		rows, err := conn.QueryContext(ctx, query, queryArgs(p, args)...)
		if err != nil {
			return model.TableDataResult{}, err
		}
		keyNames := identityColumns(cols)
		result.RowKeys = []map[string]model.CellValue{}
		result.QueryResult, err = readResultWithRaw(rows, req.PageSize, func(columns []string, raw, row []any) {
			keys := make(map[string]model.CellValue, len(keyNames))
			for i, name := range columns {
				if n, ok := raw[i].(int64); ok && (n > 1<<53-1 || n < -(1<<53-1)) {
					row[i] = strconv.FormatInt(n, 10)
				}
				if _, use := keyNames[name]; use {
					keys[name] = model.CellValue{IsNull: raw[i] == nil, Value: encodeKey(raw[i])}
				}
			}
			result.RowKeys = append(result.RowKeys, keys)
		})
		result.DurationMs = time.Since(start).Milliseconds()
		return result, err
	})
}

func prepareTableRequest(ctx context.Context, p *pool, conn *sql.Conn, req model.TableDataRequest) (model.TableDataRequest, []model.ColumnInfo, error) {
	req.WhereClause = strings.TrimSpace(req.WhereClause)
	if err := validateWhere(req.WhereClause, p.config.Type); err != nil {
		return req, nil, err
	}
	schema, cols, err := tableColumns(ctx, p, conn, req.Schema, req.Table)
	if err != nil {
		return req, nil, err
	}
	req.Schema = schema
	allowed := make(map[string]bool, len(cols))
	for _, col := range cols {
		allowed[col.Name] = true
	}
	for _, filter := range req.Filters {
		if filter.Enabled && !allowed[filter.Column] {
			return req, nil, fmt.Errorf("invalid filter column %q for table %q", filter.Column, req.Table)
		}
	}
	if req.SortColumn != "" && !allowed[req.SortColumn] {
		return req, nil, fmt.Errorf("invalid sort column %q for table %q", req.SortColumn, req.Table)
	}
	for _, sort := range req.Sorts {
		if !allowed[sort.Column] {
			return req, nil, fmt.Errorf("invalid sort column %q for table %q", sort.Column, req.Table)
		}
	}
	return req, cols, nil
}

func tableColumns(ctx context.Context, p *pool, conn driver.Queryer, schema, table string) (string, []model.ColumnInfo, error) {
	if table == "" {
		return "", nil, fmt.Errorf("select a table first")
	}
	schema, err := schemaName(ctx, p.dialect, conn, schema)
	if err != nil {
		return "", nil, err
	}
	cols, err := listColumns(ctx, p.dialect, conn, schema, table)
	if err == nil && len(cols) == 0 {
		err = fmt.Errorf("table or view %q not found in schema %q", table, schema)
	}
	return schema, cols, err
}

func queryArgs(p *pool, args []any) []any {
	if p.config.Type == model.Postgres && len(args) > 0 {
		// Structured comparisons and grid edits supply text input. PostgreSQL infers
		// the destination type and parses the bound text using that type's input rules.
		return append([]any{pgx.QueryExecModeExec}, args...)
	}
	return args
}
