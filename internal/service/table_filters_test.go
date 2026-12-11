package service

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"qingdb/internal/model"
)

func TestSQLiteStructuredFiltersAndSorting(t *testing.T) {
	s, _, id := sqliteFixture(t)
	runSQLiteQuery(t, s, id, `CREATE TABLE filter_items (id INTEGER PRIMARY KEY, label TEXT, rank INTEGER, note TEXT);
		INSERT INTO filter_items VALUES (1, 'one%_! here', 2, 'kept'),
			(2, 'wild guess', 3, ''), (3, 'comma,value', 4, NULL),
			(4, 'one text here', 3, 'ignored'), (5, 'extra%_!', 10, ''),
			(6, 'excluded%_!', 3, 'not inside manual range'),
			(7, 'x'' OR 1=1 --', 0, 'sql-looking data');`, 20)
	req := model.TableDataRequest{
		ConnID: id, Table: "filter_items", Page: 2, PageSize: 2, WhereClause: "id < 6",
		Sorts: []model.SortRule{{Column: "rank", Dir: "DESC"}, {Column: "id", Dir: "ASC"}},
		Filters: []model.FilterCondition{
			{Enabled: true, Column: "label", Operator: "contains", Value: "%_!"},
			{Enabled: true, Column: "rank", Operator: "between", Value: "2", Value2: "4", Logic: "AND"},
			{Enabled: true, Column: "label", Operator: "in", Value: `'comma,value', "missing"`, Logic: "OR"},
			{Enabled: true, Column: "note", Operator: "is_null", Logic: "AND"},
			{Enabled: true, Column: "note", Operator: "is_empty", Logic: "OR"},
			{Enabled: false, Column: "missing", Operator: "bad", Logic: "OR"},
		},
	}
	page, err := s.GetTableData(t.Context(), req)
	if err != nil || page.TotalRows != 4 || page.RowCount != 2 || page.Rows[0][0] != int64(2) || page.Rows[1][0] != int64(1) ||
		len(page.ColumnInfo) != 4 || !page.ColumnInfo[0].IsPrimaryKey || len(page.RowKeys) != 2 {
		t.Fatalf("unexpected filtered page: %+v, %v", page, err)
	}
	for _, clause := range []string{`SELECT * FROM "main"."filter_items" WHERE (id < 6`, `"label" LIKE ? ESCAPE '!'`,
		`"rank" BETWEEN ? AND ?`, `"label" IN (?, ?)`, `"note" IS NULL`, `"note" = ''`, `ORDER BY "rank" DESC, "id" ASC LIMIT ? OFFSET ?`} {
		if !strings.Contains(page.QuerySQL, clause) {
			t.Errorf("missing %q in %s", clause, page.QuerySQL)
		}
	}

	out := filepath.Join(t.TempDir(), "filtered.csv")
	if err := s.ExportTableData(req, "csv", out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil || !strings.HasPrefix(string(data), "id,label,rank,note\n5,extra%_!,10,\n") ||
		!strings.Contains(string(data), "\n1,one%_! here,2,kept\n") || strings.Contains(string(data), "excluded") {
		t.Fatalf("filtered export = %q, %v", data, err)
	}

	req.Filters = []model.FilterCondition{{Enabled: true, Column: "label", Operator: "=", Value: "x' OR 1=1 --"}}
	req.WhereClause, req.Page = "", 1
	page, err = s.GetTableData(t.Context(), req)
	if err != nil || page.TotalRows != 1 || !reflect.DeepEqual(page.Rows, [][]any{{int64(7), "x' OR 1=1 --", int64(0), "sql-looking data"}}) {
		t.Fatalf("filter value was not treated as data: %+v, %v", page, err)
	}

	req.Filters[0].Column = `label" OR 1=1 --`
	if _, err := s.GetTableData(t.Context(), req); err == nil || !strings.Contains(err.Error(), "invalid filter column") {
		t.Errorf("unrecognized filter column accepted: %v", err)
	}
	req.Filters = nil
	req.Sorts = []model.SortRule{{Column: "unknown", Dir: "ASC"}}
	if _, err := s.GetTableData(t.Context(), req); err == nil || !strings.Contains(err.Error(), "invalid sort column") {
		t.Errorf("unrecognized sort column accepted: %v", err)
	}
	req.Sorts = nil
	req.WhereClause = "label = ?1"
	if _, err := s.GetTableData(t.Context(), req); err == nil || !strings.Contains(err.Error(), "bound parameters") {
		t.Errorf("unbound manual placeholder accepted: %v", err)
	}
}
