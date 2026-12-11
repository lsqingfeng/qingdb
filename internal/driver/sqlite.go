package driver

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"

	"qingdb/internal/model"
)

type sqliteDialect struct{ baseDialect }

func (d sqliteDialect) BuildDSN(c model.ConnectionConfig) (string, error) {
	if strings.TrimSpace(c.FilePath) == "" {
		return "", errors.New("SQLite file path is required")
	}
	params := dsnParams(c.Params)
	if c.FilePath == ":memory:" {
		if len(params) == 0 {
			return c.FilePath, nil
		}
		params.Set("mode", "memory")
		return "file::memory:?" + params.Encode(), nil
	}
	if len(params) == 0 && !strings.HasPrefix(c.FilePath, "file:") && !strings.ContainsAny(c.FilePath, "?#") {
		return c.FilePath, nil
	}
	path, err := filepath.Abs(c.FilePath)
	if err != nil {
		return "", err
	}
	path = filepath.ToSlash(path)
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: params.Encode()}
	return u.String(), nil
}

func (d sqliteDialect) Open(c model.ConnectionConfig) (*sql.DB, error) { return openDSN(d, c) }
func (sqliteDialect) VersionSQL() string                               { return "SELECT sqlite_version()" }
func (sqliteDialect) DefaultSchemaSQL() string                         { return "SELECT 'main'" }
func (sqliteDialect) UseSchemaSQL(string) string                       { return "" }
func (sqliteDialect) SchemasSQL() string {
	return `SELECT name, CASE WHEN name = 'main' THEN 1 ELSE 0 END FROM pragma_database_list ORDER BY seq`
}
func (d sqliteDialect) TablesSQL(schema string) (string, []any) {
	return `SELECT ?, name, upper(type), '', 0 FROM ` + d.qualified(schema, "sqlite_master") +
		` WHERE type IN ('table', 'view') AND substr(name, 1, 7) <> 'sqlite_' ORDER BY name`, []any{schema}
}
func (sqliteDialect) ColumnsSQL(schema, table string) (string, []any) {
	return `SELECT name, type, CASE WHEN "notnull" = 0 AND pk = 0 THEN 1 ELSE 0 END,
		dflt_value, CASE WHEN pk > 0 THEN 1 ELSE 0 END, '', cid + 1
		FROM pragma_table_info(?, ?) ORDER BY cid`, []any{table, schema}
}
func (sqliteDialect) IndexesSQL(schema, table string) (string, []any) {
	return `SELECT i.name, x.name, i."unique", i.origin
		FROM pragma_index_list(?, ?) i CROSS JOIN pragma_index_info(i.name, ?) x
		ORDER BY i.name, x.seqno`, []any{table, schema, schema}
}
func (d sqliteDialect) DDL(ctx context.Context, db Queryer, schema, table string, _ []model.ColumnInfo) (string, error) {
	query := "SELECT sql FROM " + d.qualified(schema, "sqlite_master") + " WHERE name = ? AND type IN ('table', 'view')"
	var ddl sql.NullString
	if err := db.QueryRowContext(ctx, query, table).Scan(&ddl); err != nil {
		return "", err
	}
	return ddl.String, nil
}
