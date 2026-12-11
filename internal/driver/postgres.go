package driver

import (
	"context"
	"database/sql"
	"net/url"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"

	"qingdb/internal/model"
)

type postgresDialect struct{ baseDialect }

func (d postgresDialect) BuildDSN(c model.ConnectionConfig) (string, error) {
	address, err := d.address(c)
	if err != nil {
		return "", err
	}
	params := make(url.Values, len(c.Params)+3)
	for key, value := range c.Params {
		switch strings.ToLower(key) {
		case "host", "hostaddr", "port", "user", "password", "dbname", "database", "service", "servicefile", "passfile":
			continue
		case "sslmode", "connect_timeout", "search_path":
			params.Set(strings.ToLower(key), value)
		default:
			params.Set(key, value)
		}
	}
	if !params.Has("sslmode") {
		params.Set("sslmode", "prefer")
	}
	if !params.Has("connect_timeout") {
		params.Set("connect_timeout", "8")
	}
	if c.Schema != "" {
		params.Set("search_path", d.QuoteIdent(c.Schema))
	}
	u := url.URL{
		Scheme: "postgres", User: url.UserPassword(c.User, c.Password), Host: address,
		Path: "/" + c.Database, RawPath: "/" + url.PathEscape(c.Database), RawQuery: params.Encode(),
	}
	return u.String(), nil
}

func (d postgresDialect) Open(c model.ConnectionConfig) (*sql.DB, error) { return openDSN(d, c) }
func (postgresDialect) VersionSQL() string                               { return "SELECT version()" }
func (postgresDialect) DefaultSchemaSQL() string                         { return "SELECT current_schema()" }
func (d postgresDialect) UseSchemaSQL(schema string) string {
	return "SET search_path TO " + d.QuoteIdent(schema)
}

func (postgresDialect) SchemasSQL() string {
	return `SELECT schema_name, CASE WHEN schema_name = current_schema() THEN 1 ELSE 0 END
		FROM information_schema.schemata ORDER BY schema_name`
}

func (postgresDialect) TablesSQL(schema string) (string, []any) {
	return `SELECT t.table_schema, t.table_name, CASE WHEN t.table_type = 'VIEW' THEN 'VIEW' ELSE 'TABLE' END,
		COALESCE(d.description, ''), GREATEST(COALESCE(c.reltuples, 0), 0)::bigint
		FROM information_schema.tables t
		JOIN pg_catalog.pg_namespace n ON n.nspname = t.table_schema
		JOIN pg_catalog.pg_class c ON c.relnamespace = n.oid AND c.relname = t.table_name
		LEFT JOIN pg_catalog.pg_description d ON d.objoid = c.oid AND d.classoid = 'pg_class'::regclass AND d.objsubid = 0
		WHERE t.table_schema = $1 ORDER BY t.table_name`, []any{schema}
}

func (postgresDialect) ColumnsSQL(schema, table string) (string, []any) {
	return `SELECT c.column_name, pg_catalog.format_type(a.atttypid, a.atttypmod),
		CASE WHEN c.is_nullable = 'YES' THEN 1 ELSE 0 END, c.column_default,
		CASE WHEN EXISTS (
			SELECT 1 FROM information_schema.table_constraints tc
			JOIN information_schema.key_column_usage ku ON ku.constraint_catalog = tc.constraint_catalog
				AND ku.constraint_schema = tc.constraint_schema AND ku.constraint_name = tc.constraint_name
				AND ku.table_catalog = tc.table_catalog AND ku.table_schema = tc.table_schema AND ku.table_name = tc.table_name
			WHERE tc.constraint_type = 'PRIMARY KEY' AND tc.table_schema = c.table_schema
				AND tc.table_name = c.table_name AND ku.column_name = c.column_name
		) THEN 1 ELSE 0 END, d.description, c.ordinal_position
		FROM information_schema.columns c
		JOIN pg_catalog.pg_namespace n ON n.nspname = c.table_schema
		JOIN pg_catalog.pg_class r ON r.relnamespace = n.oid AND r.relname = c.table_name
		JOIN pg_catalog.pg_attribute a ON a.attrelid = r.oid AND a.attnum = c.ordinal_position
		LEFT JOIN pg_catalog.pg_description d ON d.objoid = r.oid AND d.classoid = 'pg_class'::regclass AND d.objsubid = a.attnum
		WHERE c.table_schema = $1 AND c.table_name = $2 ORDER BY c.ordinal_position`, []any{schema, table}
}

func (postgresDialect) IndexesSQL(schema, table string) (string, []any) {
	return `SELECT p.indexname, COALESCE(a.attname, pg_catalog.pg_get_indexdef(i.indexrelid, k.pos::int, true)),
		CASE WHEN i.indisunique THEN 1 ELSE 0 END, am.amname
		FROM pg_catalog.pg_indexes p
		JOIN pg_catalog.pg_namespace n ON n.nspname = p.schemaname
		JOIN pg_catalog.pg_class ic ON ic.relnamespace = n.oid AND ic.relname = p.indexname
		JOIN pg_catalog.pg_index i ON i.indexrelid = ic.oid
		JOIN pg_catalog.pg_am am ON am.oid = ic.relam
		CROSS JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, pos)
		LEFT JOIN pg_catalog.pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = k.attnum
		WHERE p.schemaname = $1 AND p.tablename = $2 ORDER BY p.indexname, k.pos`, []any{schema, table}
}

func (d postgresDialect) DDL(ctx context.Context, db Queryer, schema, table string, columns []model.ColumnInfo) (string, error) {
	var kind string
	err := db.QueryRowContext(ctx, `SELECT c.relkind::text FROM pg_catalog.pg_class c
		JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = $1 AND c.relname = $2`, schema, table).Scan(&kind)
	if err != nil {
		return "", err
	}
	if kind == "v" || kind == "m" {
		var definition string
		err := db.QueryRowContext(ctx, "SELECT pg_catalog.pg_get_viewdef($1::regclass, true)", d.qualified(schema, table)).Scan(&definition)
		if err != nil {
			return "", err
		}
		prefix := "CREATE VIEW "
		if kind == "m" {
			prefix = "CREATE MATERIALIZED VIEW "
		}
		return prefix + d.qualified(schema, table) + " AS\n" + definition, nil
	}
	return d.createTable(schema, table, columns), nil
}
