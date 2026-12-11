package service

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"qingdb/internal/model"
)

type cells = map[string]model.CellValue

func cell(value any) model.CellValue {
	return model.CellValue{IsNull: value == nil, Value: value}
}

func TestSQLiteTableChangeTransaction(t *testing.T) {
	s, st, id := sqliteFixture(t)
	runSQLiteQuery(t, s, id, `
		CREATE TABLE ledger (tenant INTEGER, id INTEGER, token TEXT NOT NULL UNIQUE, note TEXT, PRIMARY KEY (tenant, id));
		INSERT INTO ledger VALUES (1, 1, 'held', 'remove'), (1, 2, 'shift', 'value'), (2, 2, 'other', '');
	`, 10)
	req := model.TableDataRequest{ConnID: id, Table: "ledger", Sorts: []model.SortRule{{Column: "tenant", Dir: "ASC"}, {Column: "id", Dir: "ASC"}}}
	before, err := s.GetTableData(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	updateKeys := before.RowKeys[1]
	updateKeys["note"] = cell("extra key ignored when a primary key exists")
	batch := model.TableChangeBatch{
		Deletes: []model.RowDelete{{Keys: before.RowKeys[0]}},
		Updates: []model.RowUpdate{{Keys: updateKeys, Changes: cells{"token": cell("held"), "note": cell(nil)}}},
		Inserts: []model.RowInsert{{Values: cells{"tenant": cell(1), "id": cell(1), "token": cell("shift"), "note": cell("")}}},
	}
	result, err := s.ApplyTableChanges(t.Context(), id, "", "ledger", batch)
	if err != nil {
		t.Fatal(err)
	}
	if result.Inserted != 1 || result.Updated != 1 || result.Deleted != 1 || len(result.ExecutedSQL) != 3 ||
		!strings.HasPrefix(result.ExecutedSQL[0], "DELETE") || !strings.HasPrefix(result.ExecutedSQL[1], "UPDATE") ||
		!strings.HasPrefix(result.ExecutedSQL[2], "INSERT") || strings.Contains(strings.Split(result.ExecutedSQL[1], "WHERE")[1], "note") {
		t.Fatalf("unexpected transaction summary: %+v", result)
	}
	after, err := s.GetTableData(t.Context(), req)
	want := [][]any{{int64(1), int64(1), "shift", ""}, {int64(1), int64(2), "held", nil}, {int64(2), int64(2), "other", ""}}
	if err != nil || !reflect.DeepEqual(after.Rows, want) {
		t.Fatalf("committed rows = %#v, %v; want %#v", after.Rows, err, want)
	}
	history, err := st.ListHistory()
	if err != nil || len(history) == 0 || history[0].SQL != "-- "+result.Summary || history[0].RowCount != 3 {
		t.Fatalf("missing committed history entry: %+v, %v", history, err)
	}

	runSQLiteQuery(t, s, id, "CREATE TABLE defaults (id INTEGER PRIMARY KEY, label TEXT DEFAULT 'default')", 10)
	if _, err := s.ApplyTableChanges(t.Context(), id, "", "defaults", model.TableChangeBatch{Inserts: []model.RowInsert{{}}}); err != nil {
		t.Fatal(err)
	}
	if got := runSQLiteQuery(t, s, id, "SELECT label FROM defaults", 10)[0].Rows; !reflect.DeepEqual(got, [][]any{{"default"}}) {
		t.Fatalf("default insert produced %#v", got)
	}
}

func TestSQLiteTableChangesRollbackOnConstraint(t *testing.T) {
	s, st, id := sqliteFixture(t)
	runSQLiteQuery(t, s, id, `CREATE TABLE ledger (id INTEGER PRIMARY KEY, item TEXT UNIQUE NOT NULL);
		INSERT INTO ledger VALUES (1, 'first'), (2, 'second'), (3, 'third');`, 10)
	initialHistory, err := st.ListHistory()
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range []struct {
		name  string
		value any
	}{
		{"unique", "third"},
		{"not null", nil},
	} {
		t.Run(failure.name, func(t *testing.T) {
			batch := model.TableChangeBatch{
				Deletes: []model.RowDelete{{Keys: cells{"id": cell(1)}}},
				Updates: []model.RowUpdate{{Keys: cells{"id": cell(2)}, Changes: cells{"item": cell("updated")}}},
				Inserts: []model.RowInsert{{Values: cells{"id": cell(4), "item": cell(failure.value)}}},
			}
			result, err := s.ApplyTableChanges(t.Context(), id, "", "ledger", batch)
			if err == nil || !strings.Contains(err.Error(), "insert row 1") || result.Inserted != 0 || len(result.ExecutedSQL) != 0 {
				t.Fatalf("expected full rollback: %+v, %v", result, err)
			}
			got, err := s.GetTableData(t.Context(), model.TableDataRequest{ConnID: id, Table: "ledger", SortColumn: "id"})
			if want := [][]any{{int64(1), "first"}, {int64(2), "second"}, {int64(3), "third"}}; err != nil || !reflect.DeepEqual(got.Rows, want) {
				t.Fatalf("rollback left partial writes: %#v, %v", got.Rows, err)
			}
		})
	}
	if history, err := st.ListHistory(); err != nil || len(history) != len(initialHistory) {
		t.Fatalf("failed transactions should not add committed history: %+v, %v", history, err)
	}
}

func TestSQLiteTableChangesNoPrimaryKeySafety(t *testing.T) {
	s, _, id := sqliteFixture(t)
	runSQLiteQuery(t, s, id, `CREATE TABLE unkeyed (name TEXT, note TEXT);
		INSERT INTO unkeyed VALUES ('single', ''), ('dup', NULL), ('dup', NULL);`, 10)
	req := model.TableDataRequest{ConnID: id, Table: "unkeyed"}
	before, err := s.GetTableData(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{"update", "delete"} {
		for _, target := range []struct{ name, affected string }{{"missing", "0"}, {"dup", "2"}} {
			t.Run(stmt+"/"+target.name, func(t *testing.T) {
				batch := model.TableChangeBatch{Deletes: []model.RowDelete{{Keys: cells{"name": cell("single"), "note": cell("")}}}}
				keys := cells{"name": cell(target.name), "note": cell(nil)}
				if stmt == "update" {
					batch.Updates = []model.RowUpdate{{Keys: keys, Changes: cells{"note": cell("never committed")}}}
				} else {
					batch.Deletes = append(batch.Deletes, model.RowDelete{Keys: keys})
				}
				_, err := s.ApplyTableChanges(t.Context(), id, "main", "unkeyed", batch)
				if err == nil || !strings.Contains(err.Error(), "affected row, got "+target.affected) {
					t.Fatalf("expected affected-row guard, got %v", err)
				}
				after, err := s.GetTableData(t.Context(), req)
				if err != nil || !reflect.DeepEqual(after.Rows, before.Rows) {
					t.Fatalf("failed %s changed rows: %+v, %v", stmt, after.Rows, err)
				}
			})
		}
	}
	_, err = s.ApplyTableChanges(t.Context(), id, "", "unkeyed", model.TableChangeBatch{
		Updates: []model.RowUpdate{{Keys: before.RowKeys[0], Changes: cells{"note": cell(nil)}}},
	})
	if err != nil {
		t.Fatalf("full row identity with an empty string failed: %v", err)
	}
	_, err = s.ApplyTableChanges(t.Context(), id, "", "unkeyed", model.TableChangeBatch{
		Deletes: []model.RowDelete{{Keys: cells{"name": cell("single"), "note": cell(nil)}}},
	})
	if err != nil {
		t.Fatalf("full row identity with a NULL failed: %v", err)
	}
}

func TestSQLiteTableChangesValidateColumnsAndKeys(t *testing.T) {
	s, _, id := sqliteFixture(t)
	runSQLiteQuery(t, s, id, "CREATE TABLE keyed (x INTEGER, y INTEGER, PRIMARY KEY (x, y))", 10)
	key := cells{"x": cell(1), "y": cell(2)}
	for _, invalid := range []struct {
		table, message string
		batch          model.TableChangeBatch
	}{
		{"keyed", "missing original row key", model.TableChangeBatch{Deletes: []model.RowDelete{{Keys: cells{"x": cell(1)}}}}},
		{"keyed", "missing original row key", model.TableChangeBatch{Updates: []model.RowUpdate{{Keys: cells{"x": cell(1)}, Changes: key}}}},
		{"keyed", "invalid change column", model.TableChangeBatch{Updates: []model.RowUpdate{{Keys: key, Changes: cells{"bad": cell(1)}}}}},
		{"keyed", "invalid change column", model.TableChangeBatch{Inserts: []model.RowInsert{{Values: cells{"bad": cell(1)}}}}},
		{"keyed", "invalid change column", model.TableChangeBatch{Deletes: []model.RowDelete{{Keys: cells{"x": cell(1), "y": cell(2), "bad": cell(1)}}}}},
		{"keyed", "use isNull", model.TableChangeBatch{Inserts: []model.RowInsert{{Values: cells{"x": {}}}}}},
		{"missing", "not found", model.TableChangeBatch{}},
	} {
		_, err := s.ApplyTableChanges(t.Context(), id, "", invalid.table, invalid.batch)
		if err == nil || !strings.Contains(err.Error(), invalid.message) {
			t.Fatalf("batch = %+v; got %v, want error containing %q", invalid.batch, err, invalid.message)
		}
	}
}

func TestSQLiteOriginalKeysSurviveWailsJSONRoundTrip(t *testing.T) {
	s, _, id := sqliteFixture(t)
	runSQLiteQuery(t, s, id, `CREATE TABLE precise (id INTEGER PRIMARY KEY, value BLOB);
		INSERT INTO precise VALUES (9007199254740992, X'00'), (9007199254740993, X'ff');
		CREATE TABLE untyped (value, note TEXT);
		INSERT INTO untyped VALUES (X'6162', 'same'), ('ab', 'same');`, 10)
	for _, tt := range []struct {
		table string
		row   int
	}{
		{"precise", 1},
		{"untyped", 0},
	} {
		page, err := s.GetTableData(t.Context(), model.TableDataRequest{ConnID: id, Table: tt.table})
		if err != nil {
			t.Fatal(err)
		}
		if tt.table == "precise" && page.Rows[1][0] != "9007199254740993" {
			t.Fatalf("lossy grid value: %#v", page.Rows[1][0])
		}
		serialized, err := json.Marshal(page.RowKeys[tt.row])
		if err != nil {
			t.Fatal(err)
		}
		var keys cells
		if err := json.Unmarshal(serialized, &keys); err != nil {
			t.Fatal(err)
		}
		_, err = s.ApplyTableChanges(t.Context(), id, "", tt.table, model.TableChangeBatch{Deletes: []model.RowDelete{{Keys: keys}}})
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := runSQLiteQuery(t, s, id, "SELECT id FROM precise; SELECT typeof(value) FROM untyped", 10); len(got) != 2 ||
		!reflect.DeepEqual(got[0].Rows, [][]any{{int64(9007199254740992)}}) || !reflect.DeepEqual(got[1].Rows, [][]any{{"text"}}) {
		t.Fatalf("deletion targeted the wrong row: %+v", got)
	}
}
