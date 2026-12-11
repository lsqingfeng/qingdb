package driver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"qingdb/internal/model"
)

type Dialect interface {
	DriverName() string
	DefaultPort() int
	QuoteIdent(string) string
	BuildDSN(model.ConnectionConfig) (string, error)
	Open(model.ConnectionConfig) (*sql.DB, error)
	PingSQL() string
	VersionSQL() string
	DefaultSchemaSQL() string
	UseSchemaSQL(schema string) string
	SchemasSQL() string
	TablesSQL(schema string) (string, []any)
	ColumnsSQL(schema, table string) (string, []any)
	IndexesSQL(schema, table string) (string, []any)
	DDL(ctx context.Context, db Queryer, schema, table string, columns []model.ColumnInfo) (string, error)
	Placeholder(index int) string
	BuildInsertSQL(schema, table string, values map[string]model.CellValue, colOrder []string) (string, []any, error)
	BuildUpdateSQL(schema, table string, keys, changes map[string]model.CellValue) (string, []any, error)
	BuildDeleteSQL(schema, table string, keys map[string]model.CellValue) (string, []any, error)
	BuildPageQuery(req model.TableDataRequest) (string, []any, error)
	BuildCountQuery(req model.TableDataRequest) (string, []any, error)
	BuildSelectQuery(req model.TableDataRequest) (string, []any, error)
}

// SchemasFallbackDialect is an optional interface for dialects whose primary
// schema query may fail under restricted account privileges.
type SchemasFallbackDialect interface {
	SchemasFallbackSQL() string
}

// Queryer is implemented by both a pool and a reserved database/sql connection.
type Queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func GetDialect(kind model.DBType) (Dialect, error) {
	switch kind {
	case model.DM:
		return dmDialect{baseDialect{"dm", 5236, '"'}}, nil
	case model.MySQL:
		return mysqlDialect{baseDialect{"mysql", 3306, '`'}}, nil
	case model.TiDB:
		return mysqlDialect{baseDialect{"mysql", 4000, '`'}}, nil
	case model.Postgres:
		return postgresDialect{baseDialect{"pgx", 5432, '"'}}, nil
	case model.SQLite:
		return sqliteDialect{baseDialect{"sqlite", 0, '"'}}, nil
	default:
		return nil, fmt.Errorf("unsupported database type %q", kind)
	}
}

type baseDialect struct {
	driver string
	port   int
	quote  byte
}

func (d baseDialect) DriverName() string { return d.driver }
func (d baseDialect) DefaultPort() int   { return d.port }
func (d baseDialect) PingSQL() string    { return "SELECT 1" }

func (d baseDialect) QuoteIdent(s string) string {
	quote := string(d.quote)
	return quote + strings.ReplaceAll(s, quote, quote+quote) + quote
}

func (d baseDialect) qualified(schema, table string) string {
	if schema == "" {
		return d.QuoteIdent(table)
	}
	return d.QuoteIdent(schema) + "." + d.QuoteIdent(table)
}

func (d baseDialect) address(c model.ConnectionConfig) (string, error) {
	host := strings.TrimSuffix(strings.TrimPrefix(c.Host, "["), "]")
	port := c.Port
	if port == 0 {
		port = d.port
	}
	if host == "" || strings.ContainsAny(host, " /?#@&=()\x00\r\n\t") || port < 1 || port > 65535 ||
		(strings.Contains(host, ":") && net.ParseIP(strings.SplitN(host, "%", 2)[0]) == nil) {
		return "", errors.New("invalid database host or port")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

func dsnParams(params map[string]string) url.Values {
	values := make(url.Values, len(params))
	for key, value := range params {
		values.Set(key, value)
	}
	return values
}

func openDSN(d Dialect, c model.ConnectionConfig) (*sql.DB, error) {
	dsn, err := d.BuildDSN(c)
	if err != nil {
		return nil, err
	}
	return sql.Open(d.DriverName(), dsn)
}

func (d baseDialect) createTable(schema, table string, columns []model.ColumnInfo) string {
	lines := make([]string, 0, len(columns)+1)
	var pk []string
	for _, col := range columns {
		name := d.QuoteIdent(col.Name)
		line := "  " + name + " " + col.DataType
		if !col.Nullable {
			line += " NOT NULL"
		}
		if col.DefaultVal != "" {
			line += " DEFAULT " + col.DefaultVal
		}
		lines = append(lines, line)
		if col.IsPrimaryKey {
			pk = append(pk, name)
		}
	}
	if len(pk) > 0 {
		lines = append(lines, "  PRIMARY KEY ("+strings.Join(pk, ", ")+")")
	}
	return "CREATE TABLE " + d.qualified(schema, table) + " (\n" + strings.Join(lines, ",\n") + "\n);"
}
