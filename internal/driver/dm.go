package driver

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	_ "gitee.com/chunanyong/dm"

	"qingdb/internal/model"
)

type dmDialect struct{ baseDialect }

func (d dmDialect) BuildDSN(c model.ConnectionConfig) (string, error) {
	address, err := d.address(c)
	if err != nil {
		return "", err
	}
	params := dmParams(c)
	u := url.URL{Scheme: "dm", User: url.UserPassword(c.User, c.Password), Host: address, RawQuery: params.Encode()}
	return u.String(), nil
}

func dmParams(c model.ConnectionConfig) url.Values {
	params := make(url.Values, len(c.Params)+2)
	for key, value := range c.Params {
		switch strings.ToLower(key) {
		case "schema", "user", "password":
			continue
		case "connecttimeout":
			params.Set("connectTimeout", value)
		default:
			params.Set(key, value)
		}
	}
	if !params.Has("connectTimeout") {
		params.Set("connectTimeout", "5000")
	}
	if c.Schema != "" {
		params.Set("schema", c.Schema)
	}
	return params
}

func (d dmDialect) Open(c model.ConnectionConfig) (*sql.DB, error) {
	address, err := d.address(c)
	if err != nil {
		return nil, err
	}
	params := dmParams(c)
	// DM v1.8.23 splits at the last '?' and '@', then reads raw
	// properties. Adapt the URL representation before handing it to sql.Open.
	user := c.User
	if strings.Contains(user, ":") {
		params.Set("user", user)
		user = ""
	}
	pairs := make([]string, 0, len(params))
	for _, name := range slices.Sorted(maps.Keys(params)) {
		value := params.Get(name)
		if strings.ContainsAny(name, "?&=") || strings.ContainsAny(value, "?&") {
			return nil, fmt.Errorf("DM driver cannot represent this value for %q", name)
		}
		pairs = append(pairs, name+"="+value)
	}
	return sql.Open(d.DriverName(), "dm://"+user+":"+c.Password+"@"+address+"?"+strings.Join(pairs, "&"))
}

func (dmDialect) PingSQL() string { return "SELECT 1 FROM DUAL" }
func (dmDialect) VersionSQL() string {
	return "SELECT BANNER FROM V$VERSION WHERE ROWNUM = 1"
}
func (dmDialect) DefaultSchemaSQL() string {
	return "SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM DUAL"
}
func (d dmDialect) UseSchemaSQL(schema string) string {
	return "SET SCHEMA " + d.QuoteIdent(schema)
}
func (dmDialect) SchemasSQL() string {
	return `SELECT DISTINCT NAME, CASE WHEN NAME = SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')
		THEN 1 ELSE 0 END FROM SYS.SYSOBJECTS WHERE TYPE$ = 'SCH' ORDER BY NAME`
}
func (dmDialect) SchemasFallbackSQL() string {
	return `SELECT DISTINCT OWNER, CASE WHEN OWNER = SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')
		THEN 1 ELSE 0 END FROM (
		SELECT USERNAME AS OWNER FROM ALL_USERS
		UNION
		SELECT OWNER FROM ALL_TABLES
		UNION
		SELECT OWNER FROM ALL_VIEWS
		UNION
		SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') AS OWNER FROM DUAL
	) t WHERE OWNER IS NOT NULL ORDER BY OWNER`
}
func (dmDialect) TablesSQL(schema string) (string, []any) {
	return `SELECT t.OWNER, t.TABLE_NAME, 'TABLE', COALESCE(c.COMMENTS, ''), COALESCE(t.NUM_ROWS, 0)
		FROM ALL_TABLES t LEFT JOIN ALL_TAB_COMMENTS c ON c.OWNER = t.OWNER AND c.TABLE_NAME = t.TABLE_NAME AND c.TABLE_TYPE = 'TABLE'
		WHERE t.OWNER = ?
		UNION ALL
		SELECT v.OWNER, v.VIEW_NAME, 'VIEW', COALESCE(c.COMMENTS, ''), 0
		FROM ALL_VIEWS v LEFT JOIN ALL_TAB_COMMENTS c ON c.OWNER = v.OWNER AND c.TABLE_NAME = v.VIEW_NAME AND c.TABLE_TYPE = 'VIEW'
		WHERE v.OWNER = ? ORDER BY 2`, []any{schema, schema}
}
func (dmDialect) ColumnsSQL(schema, table string) (string, []any) {
	return `SELECT c.COLUMN_NAME,
		CASE WHEN c.DATA_TYPE IN ('CHAR','VARCHAR','VARCHAR2','NCHAR','NVARCHAR','NVARCHAR2','BINARY','VARBINARY') AND c.DATA_LENGTH > 0
			THEN c.DATA_TYPE || '(' || CAST(c.DATA_LENGTH AS VARCHAR(20)) || ')'
		WHEN c.DATA_TYPE IN ('DECIMAL','NUMERIC','NUMBER') AND c.DATA_PRECISION > 0
			THEN c.DATA_TYPE || '(' || CAST(c.DATA_PRECISION AS VARCHAR(20)) || ',' || CAST(COALESCE(c.DATA_SCALE, 0) AS VARCHAR(20)) || ')'
		ELSE c.DATA_TYPE END,
		CASE WHEN c.NULLABLE = 'Y' THEN 1 ELSE 0 END, c.DATA_DEFAULT,
		CASE WHEN EXISTS (
			SELECT 1 FROM ALL_CONSTRAINTS k JOIN ALL_CONS_COLUMNS kc
			ON k.OWNER = kc.OWNER AND k.CONSTRAINT_NAME = kc.CONSTRAINT_NAME AND k.TABLE_NAME = kc.TABLE_NAME
			WHERE k.CONSTRAINT_TYPE = 'P' AND k.OWNER = c.OWNER AND k.TABLE_NAME = c.TABLE_NAME AND kc.COLUMN_NAME = c.COLUMN_NAME
		) THEN 1 ELSE 0 END, cm.COMMENTS, c.COLUMN_ID
		FROM ALL_TAB_COLUMNS c LEFT JOIN ALL_COL_COMMENTS cm
		ON cm.OWNER = c.OWNER AND cm.TABLE_NAME = c.TABLE_NAME AND cm.COLUMN_NAME = c.COLUMN_NAME
		WHERE c.OWNER = ? AND c.TABLE_NAME = ? ORDER BY c.COLUMN_ID`, []any{schema, table}
}
func (dmDialect) IndexesSQL(schema, table string) (string, []any) {
	return `SELECT i.INDEX_NAME, c.COLUMN_NAME, CASE WHEN i.UNIQUENESS = 'UNIQUE' THEN 1 ELSE 0 END, i.INDEX_TYPE
		FROM ALL_INDEXES i JOIN ALL_IND_COLUMNS c ON i.OWNER = c.INDEX_OWNER AND i.INDEX_NAME = c.INDEX_NAME
		WHERE i.TABLE_OWNER = ? AND i.TABLE_NAME = ? ORDER BY i.INDEX_NAME, c.COLUMN_POSITION`, []any{schema, table}
}

const dmDDLSQL = "SELECT DBMS_METADATA.GET_DDL('TABLE', ?, ?) FROM DUAL"

func (d dmDialect) DDL(ctx context.Context, db Queryer, schema, table string, columns []model.ColumnInfo) (string, error) {
	var ddl sql.NullString
	if err := db.QueryRowContext(ctx, dmDDLSQL, table, schema).Scan(&ddl); err == nil && ddl.String != "" {
		return ddl.String, nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(columns) == 0 {
		return "", errors.New("table columns unavailable for DM DDL")
	}
	return d.createTable(schema, table, columns), nil
}
