package driver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"

	"qingdb/internal/model"
)

type mysqlDialect struct{ baseDialect }

func (d mysqlDialect) config(c model.ConnectionConfig) (*mysql.Config, error) {
	address, err := d.address(c)
	if err != nil {
		return nil, err
	}
	m := mysql.NewConfig()
	m.Net, m.Addr, m.DBName = "tcp", address, c.Database
	if m.DBName == "" {
		m.DBName = c.Schema
	}
	m.ParseTime = true
	m.Timeout = 8 * time.Second
	m.Params = make(map[string]string, len(c.Params))
	for key, value := range c.Params {
		if key == "" || strings.ContainsAny(key, "&=?") {
			return nil, fmt.Errorf("invalid MySQL DSN parameter %q", key)
		}
		if key != "parseTime" && key != "timeout" {
			m.Params[key] = value
		}
	}
	// Parse the options so driver flags (such as tls) are not sent as server variables.
	m, err = mysql.ParseDSN(m.FormatDSN())
	if err != nil {
		return nil, err
	}
	m.User, m.Passwd = c.User, c.Password
	return m, nil
}

func (d mysqlDialect) BuildDSN(c model.ConnectionConfig) (string, error) {
	cfg, err := d.config(c)
	if err != nil {
		return "", err
	}
	if strings.Contains(c.User, ":") || (c.User == "" && c.Password != "") {
		return "", errors.New("MySQL DSN cannot serialize these credentials; use the native connector")
	}
	return cfg.FormatDSN(), nil
}

func (d mysqlDialect) Open(c model.ConnectionConfig) (*sql.DB, error) {
	cfg, err := d.config(c)
	if err != nil {
		return nil, err
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	return sql.OpenDB(connector), nil
}

func (mysqlDialect) VersionSQL() string                  { return "SELECT VERSION()" }
func (mysqlDialect) DefaultSchemaSQL() string            { return "SELECT DATABASE()" }
func (d mysqlDialect) UseSchemaSQL(schema string) string { return "USE " + d.QuoteIdent(schema) }
func (mysqlDialect) SchemasSQL() string {
	return `SELECT SCHEMA_NAME, CASE WHEN SCHEMA_NAME = DATABASE() THEN 1 ELSE 0 END
		FROM information_schema.SCHEMATA ORDER BY SCHEMA_NAME`
}
func (mysqlDialect) TablesSQL(schema string) (string, []any) {
	return `SELECT TABLE_SCHEMA, TABLE_NAME,
		CASE WHEN TABLE_TYPE = 'VIEW' THEN 'VIEW' ELSE 'TABLE' END,
		COALESCE(TABLE_COMMENT, ''), COALESCE(TABLE_ROWS, 0)
		FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? ORDER BY TABLE_NAME`, []any{schema}
}
func (mysqlDialect) ColumnsSQL(schema, table string) (string, []any) {
	return `SELECT COLUMN_NAME, COLUMN_TYPE, CASE WHEN IS_NULLABLE = 'YES' THEN 1 ELSE 0 END,
		COLUMN_DEFAULT, CASE WHEN COLUMN_KEY = 'PRI' THEN 1 ELSE 0 END, COLUMN_COMMENT, ORDINAL_POSITION
		FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY ORDINAL_POSITION`, []any{schema, table}
}
func (mysqlDialect) IndexesSQL(schema, table string) (string, []any) {
	return `SELECT INDEX_NAME, COLUMN_NAME, CASE WHEN NON_UNIQUE = 0 THEN 1 ELSE 0 END, INDEX_TYPE
		FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? ORDER BY INDEX_NAME, SEQ_IN_INDEX`, []any{schema, table}
}
func (d mysqlDialect) DDL(ctx context.Context, db Queryer, schema, table string, _ []model.ColumnInfo) (string, error) {
	rows, err := db.QueryContext(ctx, "SHOW CREATE TABLE "+d.qualified(schema, table))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", err
		}
		return "", sql.ErrNoRows
	}
	names, err := rows.Columns()
	if err != nil {
		return "", err
	}
	if len(names) < 2 {
		return "", errors.New("SHOW CREATE returned no DDL column")
	}
	var ddl string
	targets := make([]any, len(names))
	for i := range targets {
		targets[i] = new(sql.RawBytes)
	}
	targets[1] = &ddl
	if err := rows.Scan(targets...); err != nil {
		return "", err
	}
	return ddl, nil
}
