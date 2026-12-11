package driver

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"qingdb/internal/model"
)

func (d baseDialect) BuildInsertSQL(schema, table string, values map[string]model.CellValue, colOrder []string) (string, []any, error) {
	query := "INSERT INTO " + d.qualified(schema, table)
	if len(values) == 0 {
		if d.driver == "mysql" {
			return query + " () VALUES ()", nil, nil
		}
		return query + " DEFAULT VALUES", nil, nil
	}
	bind := bindings{dialect: d}
	columns, placeholders := []string{}, []string{}
	remaining := maps.Clone(values)
	for _, column := range append(slices.Clone(colOrder), slices.Sorted(maps.Keys(values))...) {
		value, ok := remaining[column]
		if !ok {
			continue
		}
		if strings.TrimSpace(column) == "" {
			return "", nil, errors.New("insert column is required")
		}
		arg, err := cellArg(value)
		if err != nil {
			return "", nil, fmt.Errorf("column %q: %w", column, err)
		}
		columns = append(columns, d.QuoteIdent(column))
		placeholders = append(placeholders, bind.add(arg))
		delete(remaining, column)
	}
	return query + " (" + strings.Join(columns, ", ") + ") VALUES (" + strings.Join(placeholders, ", ") + ")", bind.args, nil
}

func (d baseDialect) BuildUpdateSQL(schema, table string, keys, changes map[string]model.CellValue) (string, []any, error) {
	if len(changes) == 0 {
		return "", nil, errors.New("update requires at least one change")
	}
	bind := bindings{dialect: d}
	set, err := d.cellTerms(changes, &bind, false)
	if err != nil {
		return "", nil, err
	}
	where, err := d.keyPredicate(keys, &bind)
	if err != nil {
		return "", nil, err
	}
	return "UPDATE " + d.qualified(schema, table) + " SET " + strings.Join(set, ", ") + where, bind.args, nil
}

func (d baseDialect) BuildDeleteSQL(schema, table string, keys map[string]model.CellValue) (string, []any, error) {
	bind := bindings{dialect: d}
	where, err := d.keyPredicate(keys, &bind)
	if err != nil {
		return "", nil, err
	}
	return "DELETE FROM " + d.qualified(schema, table) + where, bind.args, nil
}

func (d baseDialect) keyPredicate(keys map[string]model.CellValue, bind *bindings) (string, error) {
	if len(keys) == 0 {
		return "", errors.New("row identity requires at least one key")
	}
	terms, err := d.cellTerms(keys, bind, true)
	if err != nil {
		return "", err
	}
	return " WHERE " + strings.Join(terms, " AND "), nil
}

func (d baseDialect) cellTerms(values map[string]model.CellValue, bind *bindings, match bool) ([]string, error) {
	terms := make([]string, 0, len(values))
	for _, column := range slices.Sorted(maps.Keys(values)) {
		if strings.TrimSpace(column) == "" {
			return nil, errors.New("column is required")
		}
		value := values[column]
		arg, err := cellArg(value)
		if err != nil {
			return nil, fmt.Errorf("column %q: %w", column, err)
		}
		name := d.QuoteIdent(column)
		if match && value.IsNull {
			terms = append(terms, name+" IS NULL")
		} else {
			terms = append(terms, name+" = "+bind.add(arg))
		}
	}
	return terms, nil
}

func cellArg(value model.CellValue) (any, error) {
	if value.IsNull {
		return nil, nil
	}
	if value.Value == nil {
		return nil, errors.New("use isNull to set an SQL NULL")
	}
	return value.Value, nil
}
