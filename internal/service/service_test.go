package service

import (
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"qingdb/internal/driver"
	"qingdb/internal/model"
	"qingdb/internal/store"
)

func newSQLiteService(t *testing.T) (*Service, *store.Store, model.ConnectionConfig) {
	t.Helper()
	st, err := store.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := model.ConnectionConfig{
		Name: "SQLite integration test", Type: model.SQLite,
		FilePath: filepath.Join(t.TempDir(), "test.sqlite"),
	}
	saved, err := st.SaveConnection(model.ConnectionDTO{ConnectionConfig: config})
	if err != nil {
		t.Fatal(err)
	}
	config.ID = saved.ID
	s := NewService(st)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s, st, config
}

func TestSQLiteConnectionLifecycle(t *testing.T) {
	s, _, config := newSQLiteService(t)
	id := config.ID
	if s.IsConnected(id) || len(s.ListConnectedIDs()) != 0 {
		t.Fatal("new service unexpectedly has an open connection")
	}
	if result := s.TestConnection(config); !result.Success || result.ServerVersion == "" {
		t.Fatalf("SQLite connection test failed: %+v", result)
	}
	if s.IsConnected(id) || len(s.ListConnectedIDs()) != 0 {
		t.Fatal("connection test left an open session")
	}
	if info, err := os.Stat(config.FilePath); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("expected a real SQLite database file, got %v, %v", info, err)
	}
	invalid := config
	invalid.FilePath = filepath.Join(t.TempDir(), "missing-parent", "invalid.sqlite")
	if result := s.TestConnection(invalid); result.Success || result.Message == "" {
		t.Fatalf("connection test should reject an inaccessible path: %+v", result)
	}

	if err := s.Connect(id); err != nil {
		t.Fatal(err)
	}
	p, err := s.poolFor(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Connect(id); err != nil {
		t.Fatal(err)
	}
	if !s.IsConnected(id) || !slices.Equal(s.ListConnectedIDs(), []string{id}) {
		t.Fatalf("expected one connected ID, got %v", s.ListConnectedIDs())
	}
	if current, err := s.poolFor(id); err != nil || current != p {
		t.Fatalf("repeated Connect replaced the pool: %v", err)
	}
	if err := s.Disconnect(id); err != nil {
		t.Fatal(err)
	}
	if err := p.db.PingContext(t.Context()); err == nil {
		t.Error("Disconnect left the original pool open")
	}
	if s.IsConnected(id) || len(s.ListConnectedIDs()) != 0 {
		t.Fatal("Disconnect left the ID connected")
	}
	if err := s.Connect(id); err != nil {
		t.Fatal(err)
	}
	p, err = s.poolFor(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := p.db.PingContext(t.Context()); err == nil {
		t.Error("Close left the pool open")
	}
	if s.IsConnected(id) || len(s.ListConnectedIDs()) != 0 {
		t.Fatal("Close left the ID connected")
	}
	if err := s.Connect(id); !errors.Is(err, context.Canceled) {
		t.Fatalf("Connect after Close = %v, want context.Canceled", err)
	}
}

func sqliteFixture(t *testing.T) (*Service, *store.Store, string) {
	t.Helper()
	s, st, config := newSQLiteService(t)
	if err := s.Connect(config.ID); err != nil {
		t.Fatal(err)
	}
	const setup = `-- A leading comment with a semicolon;
CREATE TABLE "items" (id INTEGER PRIMARY KEY, label TEXT NOT NULL, note TEXT);
/* ; index and view setup */
CREATE UNIQUE INDEX items_label_note ON items(label, note);
CREATE VIEW item_labels AS SELECT id, label FROM items;
INSERT INTO items VALUES
	(1, '中文;一', NULL),
	(2, 'it''s;two', '第一行' || char(10) || '第二行'),
	(3, '三', ''),
	(4, '四', 'excluded'); -- a trailing comment ;`
	results := runSQLiteQuery(t, s, config.ID, setup, 10)
	if len(results) != 4 || results[3].AffectedRows != 4 {
		t.Fatalf("setup split/insert results = %+v, want 4 statements and 4 inserted rows", results)
	}
	for _, result := range results {
		if result.IsSelect || result.QueryID == "" || result.QueryID != results[0].QueryID {
			t.Fatalf("unexpected setup result: %+v", result)
		}
	}
	return s, st, config.ID
}

func runSQLiteQuery(t *testing.T, s *Service, id, query string, maxRows int) []model.QueryResult {
	t.Helper()
	results, err := s.ExecuteQuery(id, "main", query, maxRows)
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results {
		if result.Error != "" {
			t.Fatalf("SQLite statement failed: %s", result.Error)
		}
	}
	return results
}

func TestSQLiteExecuteQueryAndHistory(t *testing.T) {
	s, st, id := sqliteFixture(t)
	const query = `SELECT id, label AS "label;alias", note FROM items ORDER BY id;
SELECT 'literal;value' AS test;`
	results := runSQLiteQuery(t, s, id, query, 2)
	if len(results) != 2 {
		t.Fatalf("got %d statements, want 2", len(results))
	}
	first, second := results[0], results[1]
	wantRows := [][]any{{int64(1), "中文;一", nil}, {int64(2), "it's;two", "第一行\n第二行"}}
	if !first.IsSelect || !first.Truncated || first.RowCount != 2 ||
		!slices.Equal(first.Columns, []string{"id", "label;alias", "note"}) || !reflect.DeepEqual(first.Rows, wantRows) {
		t.Fatalf("unexpected SELECT result: %+v", first)
	}
	if !second.IsSelect || second.Truncated || second.RowCount != 1 ||
		!reflect.DeepEqual(second.Rows, [][]any{{"literal;value"}}) {
		t.Fatalf("unexpected second SELECT result: %+v", second)
	}
	const badSQL = "SELECT * FROM missing_table;"
	bad, err := s.ExecuteQuery(id, "", badSQL, 10)
	if err != nil || len(bad) != 1 || !strings.Contains(bad[0].Error, "missing_table") {
		t.Fatalf("failed query results = %+v, %v", bad, err)
	}
	history, err := st.ListHistory()
	if err != nil {
		t.Fatal(err)
	}
	if len(history) != 3 || history[0].SQL != badSQL || history[0].Status != "error" ||
		history[0].Error != bad[0].Error || history[0].ConnID != id || history[0].DBType != model.SQLite ||
		history[1].SQL != query || history[1].Status != "success" || history[1].RowCount != 3 {
		t.Fatalf("unexpected query history: %+v", history)
	}
}

func TestSQLiteMetadata(t *testing.T) {
	s, _, id := sqliteFixture(t)
	schemas, err := s.ListSchemas(id)
	if err != nil || !slices.Contains(schemas, model.SchemaInfo{Name: "main", IsDefault: true}) {
		t.Fatalf("schemas = %+v, %v, want main as the default", schemas, err)
	}
	tables, err := s.ListTables(id, "")
	wantTables := []model.TableItem{{Schema: "main", Name: "item_labels", Type: "VIEW"}, {Schema: "main", Name: "items", Type: "TABLE"}}
	if err != nil || !slices.Equal(tables, wantTables) {
		t.Fatalf("tables = %+v, %v, want %+v", tables, err, wantTables)
	}
	meta, err := s.GetTableMeta(id, "main", "items")
	if err != nil {
		t.Fatal(err)
	}
	wantColumns := []model.ColumnInfo{
		{Name: "id", DataType: "INTEGER", IsPrimaryKey: true, Ordinal: 1},
		{Name: "label", DataType: "TEXT", Ordinal: 2},
		{Name: "note", DataType: "TEXT", Nullable: true, Ordinal: 3},
	}
	if meta.Schema != "main" || meta.Table != "items" || !slices.Equal(meta.Columns, wantColumns) {
		t.Fatalf("unexpected table metadata: %+v", meta)
	}
	wantIndexes := []model.IndexInfo{{Name: "items_label_note", Columns: []string{"label", "note"}, Unique: true, Type: "c"}}
	if !reflect.DeepEqual(meta.Indexes, wantIndexes) {
		t.Errorf("indexes = %+v, want %+v", meta.Indexes, wantIndexes)
	}
	if want := `CREATE TABLE "items" (id INTEGER PRIMARY KEY, label TEXT NOT NULL, note TEXT)`; meta.DDL != want {
		t.Errorf("table DDL = %q, want %q", meta.DDL, want)
	}
	view, err := s.GetTableMeta(id, "main", "item_labels")
	if err != nil || !strings.HasPrefix(view.DDL, "CREATE VIEW item_labels AS SELECT") {
		t.Fatalf("view metadata = %+v, %v", view, err)
	}
}

type schemaTestDialect struct {
	driver.Dialect
	primarySQL string
}

func (d schemaTestDialect) SchemasSQL() string { return d.primarySQL }

type schemaFallbackTestDialect struct {
	schemaTestDialect
	fallbackSQL string
}

func (d schemaFallbackTestDialect) SchemasFallbackSQL() string { return d.fallbackSQL }

func TestListSchemasFallback(t *testing.T) {
	s, _, _ := newSQLiteService(t)
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	base, err := driver.GetDialect(model.SQLite)
	if err != nil {
		t.Fatal(err)
	}

	s.mu.Lock()
	s.pools["fallback-used"] = &pool{
		db: db,
		dialect: schemaFallbackTestDialect{
			schemaTestDialect: schemaTestDialect{Dialect: base, primarySQL: "SELECT name, 0 FROM missing_sysobjects"},
			fallbackSQL:       "SELECT 'FINANCE', 0 UNION ALL SELECT 'SYSDBA', 1 ORDER BY 1",
		},
		config: model.ConnectionConfig{Type: model.DM},
	}
	s.pools["primary-ok"] = &pool{
		db: db,
		dialect: schemaFallbackTestDialect{
			schemaTestDialect: schemaTestDialect{Dialect: base, primarySQL: "SELECT 'PRIMARY_SCH', 1"},
			fallbackSQL:       "SELECT name, 0 FROM missing_fallback_table",
		},
		config: model.ConnectionConfig{Type: model.DM},
	}
	s.pools["no-fallback"] = &pool{
		db:      db,
		dialect: schemaTestDialect{Dialect: base, primarySQL: "SELECT name, 0 FROM missing_sysobjects"},
		config:  model.ConnectionConfig{Type: model.SQLite},
	}
	s.mu.Unlock()

	got, err := s.ListSchemas("fallback-used")
	want := []model.SchemaInfo{{Name: "FINANCE", IsDefault: false}, {Name: "SYSDBA", IsDefault: true}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("ListSchemas fallback = %+v, %v, want %+v", got, err, want)
	}

	gotPrimary, err := s.ListSchemas("primary-ok")
	wantPrimary := []model.SchemaInfo{{Name: "PRIMARY_SCH", IsDefault: true}}
	if err != nil || !slices.Equal(gotPrimary, wantPrimary) {
		t.Fatalf("ListSchemas primary = %+v, %v, want %+v", gotPrimary, err, wantPrimary)
	}

	if _, err := s.ListSchemas("no-fallback"); err == nil {
		t.Fatal("ListSchemas unexpectedly succeeded without fallback")
	}
}

func TestSQLiteTableData(t *testing.T) {
	s, _, id := sqliteFixture(t)
	req := model.TableDataRequest{
		ConnID: id, Table: "items", Page: 2, PageSize: 1, SortColumn: "id", SortDir: "desc",
		WhereClause: "id <= 3 AND note IS NOT NULL",
	}
	page, err := s.GetTableData(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	want := [][]any{{int64(2), "it's;two", "第一行\n第二行"}}
	if page.Page != 2 || page.PageSize != 1 || page.TotalRows != 2 || page.RowCount != 1 ||
		page.Truncated || !reflect.DeepEqual(page.Rows, want) {
		t.Fatalf("unexpected filtered page: %+v", page)
	}
	req.Page = 3
	if page, err := s.GetTableData(t.Context(), req); err != nil || page.TotalRows != 2 || page.RowCount != 0 || len(page.Rows) != 0 {
		t.Fatalf("page beyond the last row = %+v, %v", page, err)
	}
	req.SortColumn = `id"; DROP TABLE items; --`
	if _, err = s.GetTableData(t.Context(), req); err == nil || !strings.Contains(err.Error(), "invalid sort column") {
		t.Fatalf("invalid SortColumn was not rejected: %v", err)
	}
	if results := runSQLiteQuery(t, s, id, "SELECT COUNT(*) FROM items", 1); !reflect.DeepEqual(results[0].Rows, [][]any{{int64(4)}}) {
		t.Fatal("the items table changed after rejecting the invalid sort column")
	}
}

func TestSQLiteCancelQuery(t *testing.T) {
	s, st, id := sqliteFixture(t)
	p, err := s.poolFor(id)
	if err != nil {
		t.Fatal(err)
	}
	// Reserve SQLite's sole connection so the query cannot finish before cancellation.
	held, err := p.db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	const queryID = "cancel-blocked-query"
	type outcome struct {
		results []model.QueryResult
		err     error
	}
	done := make(chan outcome, 1)
	go func() {
		results, err := s.ExecuteQueryWithID(queryID, id, "main", "SELECT * FROM items", 10)
		done <- outcome{results, err}
	}()
	t.Cleanup(func() { s.CancelQuery(queryID) })

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for !slices.Contains(s.ListRunningQueryIDs(), queryID) || p.db.Stats().WaitCount == 0 {
		select {
		case <-poll.C:
		case <-deadline.C:
			t.Fatal("query did not block waiting for the SQLite connection")
		case result := <-done:
			t.Fatalf("query returned before it was cancelled: %+v", result)
		}
	}
	if s.CancelQuery("unknown-query") || !s.CancelQuery(queryID) {
		t.Fatal("CancelQuery did not distinguish the blocked query from an unknown ID")
	}
	select {
	case result := <-done:
		if result.err != nil || len(result.results) != 1 || result.results[0].QueryID != queryID ||
			result.results[0].Error != context.Canceled.Error() {
			t.Fatalf("unexpected cancelled query result: %+v", result)
		}
	case <-deadline.C:
		t.Fatal("cancelled query did not return while its connection remained reserved")
	}
	if s.CancelQuery(queryID) || len(s.ListRunningQueryIDs()) != 0 {
		t.Fatal("cancelled query remained registered")
	}
	history, err := st.ListHistory()
	if err != nil || len(history) == 0 || history[0].Status != "cancelled" ||
		history[0].Error != context.Canceled.Error() {
		t.Fatalf("cancellation history = %+v, %v", history, err)
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	runSQLiteQuery(t, s, id, "SELECT 1", 1)
}

func TestSQLiteExports(t *testing.T) {
	s, _, id := sqliteFixture(t)
	result := runSQLiteQuery(t, s, id, "SELECT id, label, note FROM items WHERE id <= 3 ORDER BY id DESC", 10)[0]
	req := model.TableDataRequest{
		ConnID: id, Schema: "main", Table: "items", Page: 2, PageSize: 1,
		WhereClause: "id <= 3", SortColumn: "id", SortDir: "DESC",
	}
	for _, tt := range []struct {
		name   string
		format string
		export func(string) error
	}{
		{"query CSV", "csv", func(path string) error { return s.ExportRowsToCSV(result.Columns, result.Rows, path) }},
		{"query JSON", "json", func(path string) error { return s.ExportRowsToJSON(result.Columns, result.Rows, path) }},
		{"table CSV", "csv", func(path string) error { return s.ExportTableData(req, "csv", path) }},
		{"table JSON", "json", func(path string) error { return s.ExportTableData(req, "json", path) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "结果."+tt.format)
			if err := tt.export(path); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if tt.format == "csv" {
				const want = "id,label,note\n3,三,\n2,it's;two,\"第一行\n第二行\"\n1,中文;一,\n"
				if string(data) != want {
					t.Errorf("CSV contents = %q, want %q", data, want)
				}
				wantRows := [][]string{
					{"id", "label", "note"}, {"3", "三", ""}, {"2", "it's;two", "第一行\n第二行"}, {"1", "中文;一", ""},
				}
				rows, err := csv.NewReader(strings.NewReader(string(data))).ReadAll()
				if err != nil || !reflect.DeepEqual(rows, wantRows) {
					t.Errorf("parsed CSV = %q, %v, want %q", rows, err, wantRows)
				}
				return
			}
			if !strings.HasSuffix(string(data), "\n]\n") || !strings.Contains(string(data), "第一行\\n第二行") {
				t.Errorf("JSON did not preserve record formatting and escape the field newline: %q", data)
			}
			var rows []map[string]any
			want := []map[string]any{
				{"id": float64(3), "label": "三", "note": ""},
				{"id": float64(2), "label": "it's;two", "note": "第一行\n第二行"},
				{"id": float64(1), "label": "中文;一", "note": nil},
			}
			if err := json.Unmarshal(data, &rows); err != nil || !reflect.DeepEqual(rows, want) {
				t.Errorf("parsed JSON = %+v, %v, want %+v", rows, err, want)
			}
		})
	}
}
