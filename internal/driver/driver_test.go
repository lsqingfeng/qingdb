package driver

import (
	"context"
	"database/sql"
	"net/url"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/go-sql-driver/mysql"

	"qingdb/internal/model"
)

func TestDialectSQL(t *testing.T) {
	const schema, table = `业务"`, "table'1"
	tests := []struct {
		kind                  model.DBType
		quote, quoted         string
		driver                string
		port                  int
		schemaSQL, defaultSQL string
		useSchema             string
		tableSQL, columnSQL   []string
		indexSQL              []string
		tableArgs, columnArgs []any
		indexArgs             []any
		source, sort, pageSQL string
		pageArgs              []any
	}{
		{
			kind: model.DM, quote: `a"b`, quoted: `"a""b"`, driver: "dm", port: 5236,
			schemaSQL: "FROM SYS.SYSOBJECTS WHERE TYPE$ = 'SCH'", defaultSQL: "CURRENT_SCHEMA", useSchema: `SET SCHEMA "业务"""`,
			tableSQL:  []string{"FROM ALL_TABLES", "FROM ALL_VIEWS", "t.OWNER = ?", "v.OWNER = ?", "c.TABLE_TYPE = 'TABLE'", "c.TABLE_TYPE = 'VIEW'"},
			columnSQL: []string{"FROM ALL_TAB_COLUMNS", "ALL_CONS_COLUMNS", "c.OWNER = ? AND c.TABLE_NAME = ?"},
			indexSQL:  []string{"FROM ALL_INDEXES", "JOIN ALL_IND_COLUMNS", "i.TABLE_OWNER = ? AND i.TABLE_NAME = ?"},
			tableArgs: []any{schema, schema}, columnArgs: []any{schema, table}, indexArgs: []any{schema, table},
			source: `"业务"""."table'1"`, sort: `"rank"`, pageSQL: " OFFSET ? ROWS FETCH NEXT ? ROWS ONLY",
			pageArgs: []any{int64(10), 5},
		},
		{
			kind: model.MySQL, quote: "a`b", quoted: "`a``b`", driver: "mysql", port: 3306,
			schemaSQL: "FROM information_schema.SCHEMATA", defaultSQL: "DATABASE()", useSchema: "USE `业务\"`",
			tableSQL:  []string{"FROM information_schema.TABLES", "TABLE_SCHEMA = ?"},
			columnSQL: []string{"FROM information_schema.COLUMNS", "TABLE_SCHEMA = ? AND TABLE_NAME = ?"},
			indexSQL:  []string{"FROM information_schema.STATISTICS", "TABLE_SCHEMA = ? AND TABLE_NAME = ?"},
			tableArgs: []any{schema}, columnArgs: []any{schema, table}, indexArgs: []any{schema, table},
			source: "`业务\"`.`table'1`", sort: "`rank`", pageSQL: " LIMIT ? OFFSET ?",
			pageArgs: []any{5, int64(10)},
		},
		{
			kind: model.Postgres, quote: `a"b`, quoted: `"a""b"`, driver: "pgx", port: 5432,
			schemaSQL: "FROM information_schema.schemata", defaultSQL: "current_schema()", useSchema: `SET search_path TO "业务"""`,
			tableSQL:  []string{"FROM information_schema.tables", "t.table_schema = $1"},
			columnSQL: []string{"FROM information_schema.columns", "c.table_schema = $1 AND c.table_name = $2"},
			indexSQL:  []string{"FROM pg_catalog.pg_indexes", "p.schemaname = $1 AND p.tablename = $2"},
			tableArgs: []any{schema}, columnArgs: []any{schema, table}, indexArgs: []any{schema, table},
			source: `"业务"""."table'1"`, sort: `"rank"`, pageSQL: " LIMIT $1 OFFSET $2",
			pageArgs: []any{5, int64(10)},
		},
		{
			kind: model.SQLite, quote: `a"b`, quoted: `"a""b"`, driver: "sqlite",
			schemaSQL: "FROM pragma_database_list", defaultSQL: "SELECT 'main'",
			tableSQL:  []string{`FROM "业务"""."sqlite_master"`, "type IN ('table', 'view')"},
			columnSQL: []string{"FROM pragma_table_info(?, ?)", "ORDER BY cid"},
			indexSQL:  []string{"FROM pragma_index_list(?, ?)", "pragma_index_info(i.name, ?)"},
			tableArgs: []any{schema}, columnArgs: []any{table, schema}, indexArgs: []any{table, schema, schema},
			source: `"业务"""."table'1"`, sort: `"rank"`, pageSQL: " LIMIT ? OFFSET ?",
			pageArgs: []any{5, int64(10)},
		},
	}
	tidb := tests[1]
	tidb.kind, tidb.port = model.TiDB, 4000
	tests = append(tests, tidb)
	for _, tt := range tests {
		t.Run(string(tt.kind), func(t *testing.T) {
			d := getDialect(t, tt.kind)
			if d.DriverName() != tt.driver || d.DefaultPort() != tt.port {
				t.Fatalf("driver/default port = %s/%d, want %s/%d", d.DriverName(), d.DefaultPort(), tt.driver, tt.port)
			}
			if got := d.QuoteIdent(tt.quote); got != tt.quoted {
				t.Errorf("QuoteIdent = %q, want %q", got, tt.quoted)
			}
			if got := d.UseSchemaSQL(schema); got != tt.useSchema {
				t.Errorf("UseSchemaSQL = %q, want %q", got, tt.useSchema)
			}
			checkSQL(t, d.DefaultSchemaSQL(), nil, []string{tt.defaultSQL}, nil)
			checkSQL(t, d.SchemasSQL(), nil, []string{tt.schemaSQL}, nil)
			query, args := d.TablesSQL(schema)
			checkSQL(t, query, args, tt.tableSQL, tt.tableArgs)
			query, args = d.ColumnsSQL(schema, table)
			checkSQL(t, query, args, tt.columnSQL, tt.columnArgs)
			query, args = d.IndexesSQL(schema, table)
			checkSQL(t, query, args, tt.indexSQL, tt.indexArgs)

			req := model.TableDataRequest{
				Schema: schema, Table: table, SortColumn: "rank", SortDir: "desc",
				WhereClause: " rank > 2 ", Page: 3, PageSize: 5,
			}
			source := tt.source + " WHERE (rank > 2\n)"
			wantSelect := "SELECT * FROM " + source + " ORDER BY " + tt.sort + " DESC"
			query, args, err := d.BuildPageQuery(req)
			if err != nil || query != wantSelect+tt.pageSQL || !reflect.DeepEqual(args, tt.pageArgs) {
				t.Errorf("BuildPageQuery = %q, %v, %v, want %q, %v", query, args, err, wantSelect+tt.pageSQL, tt.pageArgs)
			}
			if query, args, err := d.BuildSelectQuery(req); err != nil || query != wantSelect || len(args) != 0 {
				t.Errorf("BuildSelectQuery = %q, %v, want %q", query, err, wantSelect)
			}
			if count, args, err := d.BuildCountQuery(req); err != nil || count != "SELECT COUNT(*) FROM "+source || len(args) != 0 {
				t.Errorf("BuildCountQuery = %q, %v, %v", count, args, err)
			}
			req.SortColumn = ""
			query, _, err = d.BuildPageQuery(req)
			wantPage := "SELECT * FROM " + source
			if tt.kind == model.DM {
				wantPage += " ORDER BY 1"
			}
			if err != nil || query != wantPage+tt.pageSQL {
				t.Errorf("unsorted BuildPageQuery = %q, %v, want %q", query, err, wantPage+tt.pageSQL)
			}
			req.Page = 0
			if _, _, err := d.BuildPageQuery(req); err == nil {
				t.Error("BuildPageQuery accepted page zero")
			}
			req.Page, req.SortColumn, req.SortDir = 1, "rank", "sideways"
			if _, _, err := d.BuildPageQuery(req); err == nil {
				t.Error("BuildPageQuery accepted an invalid sort direction")
			}
		})
	}
}

func checkSQL(t *testing.T, query string, args []any, fragments []string, wantArgs []any) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(query, fragment) {
			t.Errorf("SQL %q lacks %q", query, fragment)
		}
	}
	if !reflect.DeepEqual(args, wantArgs) {
		t.Errorf("arguments for %q = %v, want %v", query, args, wantArgs)
	}
}

func getDialect(t *testing.T, kind model.DBType) Dialect {
	t.Helper()
	d, err := GetDialect(kind)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestBuildDSN(t *testing.T) {
	t.Run("dm", func(t *testing.T) {
		d := getDialect(t, model.DM)
		config := model.ConnectionConfig{
			Host: "::1", User: "达:梦@user", Password: "p@ss:/?#%&=",
			Schema: "业务 & 财务", Params: map[string]string{"appName": "Qing DB&?"},
		}
		u := parseURLDSN(t, d, config)
		if u.Scheme != "dm" || u.Host != "[::1]:5236" || u.User.Username() != config.User {
			t.Fatalf("incorrect DM scheme, address or username: %s", u.Redacted())
		}
		if p, ok := u.User.Password(); !ok || p != config.Password {
			t.Error("DM DSN password did not round-trip")
		}
		q := u.Query()
		if q.Get("schema") != config.Schema || q.Get("appName") != config.Params["appName"] || q.Get("connectTimeout") != "5000" {
			t.Errorf("incorrect DM DSN parameters: %v", q)
		}
		invalid := model.ConnectionConfig{Host: "db.invalid", Schema: "a&b"}
		if _, err := d.Open(invalid); err == nil || !strings.Contains(err.Error(), "cannot represent") {
			t.Fatalf("DM Open accepted an ambiguous native DSN property: %v", err)
		}
	})
	for _, tt := range []struct {
		kind    model.DBType
		address string
	}{{model.MySQL, "[::1]:3306"}, {model.TiDB, "[::1]:4000"}} {
		t.Run(string(tt.kind), func(t *testing.T) {
			d := getDialect(t, tt.kind)
			config := model.ConnectionConfig{
				Host: "::1", User: "测试@user", Password: "pw:@/?#&", Schema: "业务/a?",
				Params: map[string]string{"charset": "utf8mb4", "sql_mode": "A=B & C"},
			}
			dsn, err := d.BuildDSN(config)
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := mysql.ParseDSN(dsn)
			if err != nil {
				t.Fatal(err)
			}
			if parsed.Net != "tcp" || parsed.Addr != tt.address || parsed.User != config.User ||
				parsed.Passwd != config.Password || parsed.DBName != config.Schema || !parsed.ParseTime ||
				parsed.Params["sql_mode"] != config.Params["sql_mode"] || !strings.Contains(dsn, "charset=utf8mb4") {
				t.Fatal("DSN did not preserve the address, credentials, schema or options")
			}
			config.User = "user:name"
			if _, err := d.BuildDSN(config); err == nil {
				t.Error("BuildDSN accepted an unrepresentable MySQL username")
			}
		})
	}
	t.Run("postgres", func(t *testing.T) {
		d := getDialect(t, model.Postgres)
		config := model.ConnectionConfig{
			Host: "localhost", User: "u@ser", Password: "p:/?#%", Database: "库/a?", Schema: `财"务`,
			Params: map[string]string{"application_name": "QingDB & test", "host": "ignored.invalid", "SSLMODE": "disable"},
		}
		u := parseURLDSN(t, d, config)
		if u.Scheme != "postgres" || u.Host != "localhost:5432" || u.Path != "/"+config.Database ||
			u.User.Username() != config.User || !strings.Contains(u.EscapedPath(), "%2F") {
			t.Errorf("incorrect PostgreSQL DSN address, path or user: %s", u.Redacted())
		}
		if p, ok := u.User.Password(); !ok || p != config.Password {
			t.Error("PostgreSQL DSN password did not round-trip")
		}
		q := u.Query()
		if q.Has("host") || q.Get("search_path") != `"财""务"` || q.Get("sslmode") != "disable" ||
			q.Get("connect_timeout") != "8" || q.Get("application_name") != config.Params["application_name"] {
			t.Errorf("incorrect PostgreSQL DSN options: %v", q)
		}
	})
	t.Run("sqlite", func(t *testing.T) {
		d := getDialect(t, model.SQLite)
		plain := filepath.Join(t.TempDir(), "plain.sqlite")
		for _, path := range []string{plain, ":memory:"} {
			if dsn, err := d.BuildDSN(model.ConnectionConfig{FilePath: path}); dsn != path || err != nil {
				t.Errorf("BuildDSN(%q) = %q, %v", path, dsn, err)
			}
		}
		path := filepath.Join(filepath.Dir(plain), "数据 #?.sqlite")
		u := parseURLDSN(t, d, model.ConnectionConfig{FilePath: path, Params: map[string]string{"_pragma": "busy_timeout(250)"}})
		if u.Scheme != "file" || strings.TrimPrefix(u.Path, "/") != strings.TrimPrefix(filepath.ToSlash(path), "/") ||
			u.Fragment != "" || u.Query().Get("_pragma") != "busy_timeout(250)" {
			t.Errorf("incorrect SQLite file URI: %s", u)
		}
		if _, err := d.BuildDSN(model.ConnectionConfig{}); err == nil {
			t.Error("BuildDSN accepted an empty SQLite path")
		}
	})
}

func parseURLDSN(t *testing.T, d Dialect, config model.ConnectionConfig) *url.URL {
	t.Helper()
	dsn, err := d.BuildDSN(config)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil || u.User == nil && d.DriverName() != "sqlite" {
		t.Fatal("invalid DSN URL")
	}
	return u
}

func TestDMDDL(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	d := getDialect(t, model.DM)
	const ddl = `CREATE TABLE "业务"."订单" ("编号" INT)`
	queryer := &dmDDLQueryer{DB: db, ddl: ddl}
	got, err := d.DDL(t.Context(), queryer, "业务", "订单", nil)
	if err != nil || got != ddl {
		t.Fatalf("DM DDL = %q, %v, want %q", got, err, ddl)
	}
	const catalogSQL = "SELECT DBMS_METADATA.GET_DDL('TABLE', ?, ?) FROM DUAL"
	if queryer.query != catalogSQL || !reflect.DeepEqual(queryer.args, []any{"订单", "业务"}) {
		t.Fatalf("DM DDL query = %q, %v, want %q with table then schema", queryer.query, queryer.args, catalogSQL)
	}
	queryer.ddl = ""
	got, err = d.DDL(t.Context(), queryer, "业务", "订单", []model.ColumnInfo{
		{Name: "编号", DataType: "INT", IsPrimaryKey: true},
	})
	want := "CREATE TABLE \"业务\".\"订单\" (\n  \"编号\" INT NOT NULL,\n  PRIMARY KEY (\"编号\")\n);"
	if err != nil || got != want {
		t.Fatalf("DM fallback DDL = %q, %v, want %q", got, err, want)
	}
}

// Capture the DM statement and provide a real sql.Row without connecting to DM.
type dmDDLQueryer struct {
	*sql.DB
	ddl   string
	query string
	args  []any
}

func (q *dmDDLQueryer) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	q.query, q.args = query, args
	return q.DB.QueryRowContext(ctx, "SELECT ?", q.ddl)
}

func TestDMSchemaFallbackSQL(t *testing.T) {
	d := getDialect(t, model.DM)
	checkSQL(t, d.SchemasSQL(), nil, []string{"SYS.SYSOBJECTS", "TYPE$ = 'SCH'", "CURRENT_SCHEMA"}, nil)
	fb, ok := d.(SchemasFallbackDialect)
	if !ok {
		t.Fatal("DM dialect does not implement SchemasFallbackDialect")
	}
	checkSQL(t, fb.SchemasFallbackSQL(), nil, []string{
		"FROM ALL_USERS",
		"FROM ALL_TABLES",
		"FROM ALL_VIEWS",
		"CURRENT_SCHEMA",
		"FROM DUAL",
	}, nil)
}
