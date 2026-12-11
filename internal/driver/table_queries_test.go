package driver

import (
	"reflect"
	"strconv"
	"strings"
	"testing"

	"qingdb/internal/model"
)

var tableDialects = []model.DBType{model.DM, model.MySQL, model.TiDB, model.Postgres, model.SQLite}

func TestStructuredTableQueriesByDialect(t *testing.T) {
	for _, kind := range tableDialects {
		t.Run(string(kind), func(t *testing.T) {
			d := getDialect(t, kind)
			req := model.TableDataRequest{
				Schema: "app", Table: "items", Page: 3, PageSize: 5, WhereClause: "enabled = 1",
				SortColumn: "legacy", SortDir: "ASC", Sorts: []model.SortRule{{Column: "tag", Dir: "asc"}, {Column: "id", Dir: "desc"}},
				Filters: []model.FilterCondition{
					{Enabled: false, Operator: "invalid"},
					{Enabled: true, Column: "tag", Operator: "contains", Value: "%_!"},
					{Enabled: true, Column: "id", Operator: "not_between", Value: "10", Value2: "20", Logic: "OR"},
					{Enabled: true, Column: "tag", Operator: "in", Value: ` 'comma,value', "double""quote",  'O''Reilly', "", bare `},
					{Enabled: true, Column: "tag", Operator: "is_null", Logic: "OR"},
				},
			}
			var placeholders []string
			for i := 1; i <= 10; i++ {
				want := "?"
				if kind == model.Postgres {
					want = "$" + strconv.Itoa(i)
				}
				if got := d.Placeholder(i); got != want {
					t.Fatalf("Placeholder(%d) = %q, want %q", i, got, want)
				}
				placeholders = append(placeholders, want)
			}
			tag, id := d.QuoteIdent("tag"), d.QuoteIdent("id")
			source := d.QuoteIdent("app") + "." + d.QuoteIdent("items") + " WHERE (enabled = 1\n) AND (" +
				tag + " LIKE " + placeholders[0] + " ESCAPE '!' OR " + id + " NOT BETWEEN " + placeholders[1] + " AND " +
				placeholders[2] + " AND " + tag + " IN (" + strings.Join(placeholders[3:8], ", ") + ") OR " + tag + " IS NULL)"
			filterArgs := []any{"%!%!_!!%", "10", "20", "comma,value", `double"quote`, "O'Reilly", "", "bare"}
			count, args, err := d.BuildCountQuery(req)
			assertStatement(t, count, args, err, "SELECT COUNT(*) FROM "+source, filterArgs)
			page, args, err := d.BuildPageQuery(req)
			order := " ORDER BY " + tag + " ASC, " + id + " DESC"
			if kind == model.DM {
				assertStatement(t, page, args, err, "SELECT * FROM "+source+order+" OFFSET ? ROWS FETCH NEXT ? ROWS ONLY",
					append(filterArgs, int64(10), 5))
			} else {
				assertStatement(t, page, args, err, "SELECT * FROM "+source+order+" LIMIT "+placeholders[8]+" OFFSET "+placeholders[9],
					append(filterArgs, 5, int64(10)))
			}
		})
	}
}

func assertStatement(t *testing.T, query string, args []any, err error, wantQuery string, wantArgs []any) {
	t.Helper()
	if err != nil || query != wantQuery || !reflect.DeepEqual(args, wantArgs) {
		t.Fatalf("query = %q args = %#v err = %v; want %q, %#v", query, args, err, wantQuery, wantArgs)
	}
}

func TestStructuredFilterOperators(t *testing.T) {
	d := getDialect(t, model.SQLite)
	for _, tt := range []struct {
		op, value, value2, expression string
		args                          []any
	}{
		{"=", "arbitrary", "", " = ?", []any{"arbitrary"}},
		{"!=", "arbitrary", "", " != ?", []any{"arbitrary"}},
		{"<", "0", "", " < ?", []any{"0"}},
		{"<=", "0", "", " <= ?", []any{"0"}},
		{">", "0", "", " > ?", []any{"0"}},
		{">=", "0", "", " >= ?", []any{"0"}},
		{"contains", "hi", "", " LIKE ? ESCAPE '!'", []any{"%hi%"}},
		{"not_contains", "hi", "", " NOT LIKE ? ESCAPE '!'", []any{"%hi%"}},
		{"starts_with", "%hi", "", " LIKE ? ESCAPE '!'", []any{"!%hi%"}},
		{"not_starts_with", "hi", "", " NOT LIKE ? ESCAPE '!'", []any{"hi%"}},
		{"ends_with", "hi", "", " LIKE ? ESCAPE '!'", []any{"%hi"}},
		{"not_ends_with", "hi", "", " NOT LIKE ? ESCAPE '!'", []any{"%hi"}},
		{"is_null", "", "", " IS NULL", nil},
		{"is_not_null", "", "", " IS NOT NULL", nil},
		{"is_empty", "", "", " = ''", nil},
		{"is_not_empty", "", "", " <> ''", nil},
		{"between", " 1..2 ", "", " BETWEEN ? AND ?", []any{"1", "2"}},
		{"not_between", "1, 2", "", " NOT BETWEEN ? AND ?", []any{"1", "2"}},
		{"in", "left,right", "", " IN (?, ?)", []any{"left", "right"}},
		{"not_in", "'left, right', last", "", " NOT IN (?, ?)", []any{"left, right", "last"}},
	} {
		t.Run(tt.op, func(t *testing.T) {
			req := model.TableDataRequest{Table: "t", Filters: []model.FilterCondition{
				{Enabled: true, Column: `the"column`, Operator: tt.op, Value: tt.value, Value2: tt.value2},
			}}
			sql, args, err := d.BuildCountQuery(req)
			assertStatement(t, sql, args, err, `SELECT COUNT(*) FROM "t" WHERE ("the""column"`+tt.expression+")", tt.args)
		})
	}
}

func TestInvalidStructuredTableQuery(t *testing.T) {
	d := getDialect(t, model.Postgres)
	valid := model.FilterCondition{Enabled: true, Column: "keep", Operator: "=", Value: "x"}
	for _, invalid := range []model.FilterCondition{
		{Enabled: true, Column: " ", Operator: "="},
		{Enabled: true, Column: "col", Operator: "run arbitrary SQL"},
		{Enabled: true, Column: "col", Operator: "in", Value: " "},
		{Enabled: true, Column: "col", Operator: "in", Value: "one,"},
		{Enabled: true, Column: "col", Operator: "in", Value: "'unclosed"},
		{Enabled: true, Column: "col", Operator: "in", Value: "'one' extra, two"},
		{Enabled: true, Column: "col", Operator: "between", Value: "single"},
		{Enabled: true, Column: "col", Operator: "=", Logic: "XOR"},
	} {
		req := model.TableDataRequest{Table: "t", Page: 1, PageSize: 5, Filters: []model.FilterCondition{valid, invalid}}
		if _, _, err := d.BuildPageQuery(req); err == nil {
			t.Errorf("accepted invalid filter %+v", invalid)
		}
	}
	for _, sort := range []model.SortRule{{Column: " ", Dir: "ASC"}, {Column: "column", Dir: "DESC NULLS LAST"}, {Column: "column"}} {
		req := model.TableDataRequest{Table: "t", Page: 1, PageSize: 5, Sorts: []model.SortRule{sort}}
		if _, _, err := d.BuildPageQuery(req); err == nil {
			t.Errorf("accepted invalid sort %+v", sort)
		}
	}
}

func TestTableChangeQueriesByDialect(t *testing.T) {
	for _, kind := range tableDialects {
		t.Run(string(kind), func(t *testing.T) {
			d := getDialect(t, kind)
			table := d.QuoteIdent("schema") + "." + d.QuoteIdent("table")
			c, k, z := d.QuoteIdent("col"), d.QuoteIdent("key"), d.QuoteIdent("zz")
			p1, p2, p3 := d.Placeholder(1), d.Placeholder(2), d.Placeholder(3)
			values := map[string]model.CellValue{"col": {Value: ""}, "zz": {IsNull: true, Value: "ignored"}}
			keys := map[string]model.CellValue{"key": {Value: "abc"}, "zz": {IsNull: true}}
			query, args, err := d.BuildInsertSQL("schema", "table", values, []string{"zz", "col"})
			assertStatement(t, query, args, err, "INSERT INTO "+table+" ("+z+", "+c+") VALUES ("+p1+", "+p2+")", []any{nil, ""})

			query, args, err = d.BuildUpdateSQL("schema", "table", keys, values)
			assertStatement(t, query, args, err, "UPDATE "+table+" SET "+c+" = "+p1+", "+z+" = "+p2+" WHERE "+k+" = "+p3+" AND "+z+" IS NULL", []any{"", nil, "abc"})

			query, args, err = d.BuildDeleteSQL("schema", "table", keys)
			assertStatement(t, query, args, err, "DELETE FROM "+table+" WHERE "+k+" = "+p1+" AND "+z+" IS NULL", []any{"abc"})

			query, args, err = d.BuildInsertSQL("schema", "table", nil, nil)
			suffix := " DEFAULT VALUES"
			if kind == model.MySQL || kind == model.TiDB {
				suffix = " () VALUES ()"
			}
			assertStatement(t, query, args, err, "INSERT INTO "+table+suffix, nil)

			if _, _, err := d.BuildUpdateSQL("", "t", keys, nil); err == nil {
				t.Error("empty updates were accepted")
			}
			if _, _, err := d.BuildUpdateSQL("", "t", nil, values); err == nil {
				t.Error("update without keys was accepted")
			}
			if _, _, err := d.BuildDeleteSQL("", "t", nil); err == nil {
				t.Error("delete without keys was accepted")
			}
		})
	}
}
