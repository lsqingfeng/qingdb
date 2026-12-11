package driver

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"qingdb/internal/model"
)

func (d baseDialect) Placeholder(index int) string {
	if d.driver == "pgx" {
		return "$" + strconv.Itoa(index)
	}
	return "?"
}

type bindings struct {
	dialect baseDialect
	args    []any
}

func (b *bindings) add(value any) string {
	b.args = append(b.args, value)
	return b.dialect.Placeholder(len(b.args))
}

func (d baseDialect) tableSource(req model.TableDataRequest, bind *bindings) (string, error) {
	source := d.qualified(req.Schema, req.Table)
	where := []string{}
	if manual := strings.TrimSpace(req.WhereClause); manual != "" {
		where = append(where, "("+manual+"\n)")
	}
	var conditions strings.Builder
	for _, filter := range req.Filters {
		if !filter.Enabled {
			continue
		}
		expression, err := d.filterExpression(filter, bind)
		if err != nil {
			return "", fmt.Errorf("filter on %q: %w", filter.Column, err)
		}
		if conditions.Len() > 0 {
			logic := strings.ToUpper(strings.TrimSpace(filter.Logic))
			switch logic {
			case "", "AND":
				conditions.WriteString(" AND ")
			case "OR":
				conditions.WriteString(" OR ")
			default:
				return "", errors.New("filter logic must be AND or OR")
			}
		}
		conditions.WriteString(expression)
	}
	if conditions.Len() > 0 {
		where = append(where, "("+conditions.String()+")")
	}
	if len(where) > 0 {
		source += " WHERE " + strings.Join(where, " AND ")
	}
	return source, nil
}

var likeEscaper = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")

func (d baseDialect) filterExpression(f model.FilterCondition, bind *bindings) (string, error) {
	if strings.TrimSpace(f.Column) == "" {
		return "", errors.New("column is required")
	}
	column := d.QuoteIdent(f.Column)
	operator := strings.ToLower(strings.TrimSpace(f.Operator))
	switch operator {
	case "=", "!=", "<", "<=", ">", ">=":
		return column + " " + operator + " " + bind.add(f.Value), nil
	case "is_null":
		return column + " IS NULL", nil
	case "is_not_null":
		return column + " IS NOT NULL", nil
	case "is_empty":
		return column + " = ''", nil
	case "is_not_empty":
		return column + " <> ''", nil
	case "contains", "not_contains", "starts_with", "not_starts_with", "ends_with", "not_ends_with":
		value := likeEscaper.Replace(f.Value)
		if !strings.HasSuffix(operator, "starts_with") {
			value = "%" + value
		}
		if !strings.HasSuffix(operator, "ends_with") {
			value += "%"
		}
		like := " LIKE "
		if strings.HasPrefix(operator, "not_") {
			like = " NOT LIKE "
		}
		return column + like + bind.add(value) + " ESCAPE '!'", nil
	case "in", "not_in":
		values, err := parseFilterList(f.Value)
		if err != nil {
			return "", err
		}
		placeholders := make([]string, 0, len(values))
		for _, value := range values {
			placeholders = append(placeholders, bind.add(value))
		}
		return column + " " + strings.ToUpper(strings.ReplaceAll(operator, "_", " ")) + " (" + strings.Join(placeholders, ", ") + ")", nil
	case "between", "not_between":
		left, right := f.Value, f.Value2
		if right == "" {
			if values, err := parseFilterList(left); err == nil && len(values) == 2 {
				left, right = values[0], values[1]
			} else if first, second, ok := strings.Cut(left, ".."); ok {
				left, right = strings.TrimSpace(first), strings.TrimSpace(second)
			}
		}
		if strings.TrimSpace(left) == "" || strings.TrimSpace(right) == "" {
			return "", errors.New("BETWEEN requires two values")
		}
		return column + " " + strings.ToUpper(strings.ReplaceAll(operator, "_", " ")) + " " + bind.add(left) + " AND " + bind.add(right), nil
	default:
		return "", fmt.Errorf("unsupported operator %q", f.Operator)
	}
}

// Quoted entries allow commas, whitespace and doubled quote characters.
func parseFilterList(input string) ([]string, error) {
	var values []string
	for {
		input = strings.TrimLeftFunc(input, unicode.IsSpace)
		if input == "" {
			return nil, errors.New("list requires a value at each position")
		}
		if quote := input[0]; quote == '\'' || quote == '"' {
			input = input[1:]
			var value strings.Builder
			for {
				before, after, closed := strings.Cut(input, string(quote))
				if !closed {
					return nil, errors.New("unterminated quoted list value")
				}
				value.WriteString(before)
				if len(after) == 0 || after[0] != quote {
					input = strings.TrimLeftFunc(after, unicode.IsSpace)
					break
				}
				value.WriteByte(quote)
				input = after[1:]
			}
			values = append(values, value.String())
		} else {
			value, _, _ := strings.Cut(input, ",")
			input = input[len(value):]
			value = strings.TrimSpace(value)
			if value == "" {
				return nil, errors.New("list requires a value at each position")
			}
			values = append(values, value)
		}
		if input == "" {
			return values, nil
		}
		if input[0] != ',' {
			return nil, errors.New("expected a comma after quoted list value")
		}
		input = input[1:]
	}
}

func (d baseDialect) BuildCountQuery(req model.TableDataRequest) (string, []any, error) {
	bind := bindings{dialect: d}
	source, err := d.tableSource(req, &bind)
	if err != nil {
		return "", nil, err
	}
	return "SELECT COUNT(*) FROM " + source, bind.args, nil
}

func (d baseDialect) BuildSelectQuery(req model.TableDataRequest) (string, []any, error) {
	bind := bindings{dialect: d}
	source, err := d.tableSource(req, &bind)
	if err != nil {
		return "", nil, err
	}
	query := "SELECT * FROM " + source
	sorts := req.Sorts
	if len(sorts) == 0 && req.SortColumn != "" {
		dir := req.SortDir
		if strings.TrimSpace(dir) == "" {
			dir = "ASC"
		}
		sorts = []model.SortRule{{Column: req.SortColumn, Dir: dir}}
	}
	if len(sorts) > 0 {
		terms := make([]string, 0, len(sorts))
		for _, sort := range sorts {
			if strings.TrimSpace(sort.Column) == "" {
				return "", nil, errors.New("sort column is required")
			}
			dir := strings.ToUpper(strings.TrimSpace(sort.Dir))
			if dir != "ASC" && dir != "DESC" {
				return "", nil, errors.New("sort direction must be ASC or DESC")
			}
			terms = append(terms, d.QuoteIdent(sort.Column)+" "+dir)
		}
		query += " ORDER BY " + strings.Join(terms, ", ")
	}
	return query, bind.args, nil
}

func (d baseDialect) BuildPageQuery(req model.TableDataRequest) (string, []any, error) {
	if req.Page < 1 || req.PageSize < 1 || int64(req.Page-1) > int64(^uint64(0)>>1)/int64(req.PageSize) {
		return "", nil, errors.New("invalid page or page size")
	}
	query, args, err := d.BuildSelectQuery(req)
	if err != nil {
		return "", nil, err
	}
	bind := bindings{dialect: d, args: args}
	offset := int64(req.Page-1) * int64(req.PageSize)
	if d.driver == "dm" {
		if len(req.Sorts) == 0 && req.SortColumn == "" {
			query += " ORDER BY 1"
		}
		query += " OFFSET " + bind.add(offset) + " ROWS FETCH NEXT " + bind.add(req.PageSize) + " ROWS ONLY"
	} else {
		query += " LIMIT " + bind.add(req.PageSize) + " OFFSET " + bind.add(offset)
	}
	return query, bind.args, nil
}
