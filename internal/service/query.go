package service

import (
	"context"
	"database/sql"
	sqldriver "database/sql/driver"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"qingdb/internal/model"
)

func (s *Service) ExecuteQuery(connID, schema, sqlText string, maxRows int) ([]model.QueryResult, error) {
	return s.ExecuteQueryWithID(uuid.NewString(), connID, schema, sqlText, maxRows)
}

// ExecuteQueryWithID lets the caller know which query to cancel while it is running.
func (s *Service) ExecuteQueryWithID(queryID, connID, schema, sqlText string, maxRows int) ([]model.QueryResult, error) {
	if strings.TrimSpace(queryID) == "" {
		return nil, errors.New("query ID is required")
	}
	p, err := s.poolFor(connID)
	if err != nil {
		return nil, err
	}
	statements, err := splitSQL(sqlText, p.config.Type)
	if err != nil {
		return nil, err
	}
	if len(statements) == 0 {
		return []model.QueryResult{}, nil
	}
	return s.executeQuery(queryID, connID, sqlText, maxRows, p, func(ctx context.Context, limit int) []model.QueryResult {
		return runStatements(ctx, p, queryID, schema, statements, limit)
	})
}

func (s *Service) ExecuteReadOnlyQueryWithID(queryID, connID, schema, sqlText string, maxRows int) ([]model.QueryResult, error) {
	if strings.TrimSpace(queryID) == "" {
		return nil, errors.New("query ID is required")
	}
	p, err := s.poolFor(connID)
	if err != nil {
		return nil, err
	}
	return s.executeQuery(queryID, connID, sqlText, maxRows, p, func(ctx context.Context, limit int) []model.QueryResult {
		start := time.Now()
		result, _, err := s.RunReadOnlyQuery(ctx, connID, schema, sqlText, limit)
		result.QueryID = queryID
		result.DurationMs = time.Since(start).Milliseconds()
		if err != nil {
			result.Error = queryError(ctx, err, p.config)
		}
		return []model.QueryResult{result}
	})
}

func (s *Service) executeQuery(queryID, connID, sqlText string, maxRows int, p *pool, run func(context.Context, int) []model.QueryResult) ([]model.QueryResult, error) {
	if maxRows <= 0 {
		maxRows = defaultMaxRows
	}
	ctx, cancel := context.WithTimeout(s.ctx, queryTimeout)
	defer cancel()
	if err := s.registerQuery(queryID, connID, p, cancel); err != nil {
		return nil, err
	}
	defer s.removeQuery(queryID)

	start := time.Now()
	results := run(ctx, maxRows)
	item := model.HistoryItem{
		ID: uuid.NewString(), ConnID: connID, ConnName: p.config.Name, DBType: p.config.Type,
		SQL: sqlText, Status: "success", ExecutedAt: start.UTC().Format(time.RFC3339Nano),
		DurationMs: time.Since(start).Milliseconds(),
	}
	for _, result := range results {
		item.RowCount += result.RowCount
		if result.Error != "" {
			item.Status, item.Error = "error", result.Error
			switch ctx.Err() {
			case context.Canceled:
				item.Status = "cancelled"
			case context.DeadlineExceeded:
				item.Status = "timeout"
			}
		}
	}
	if err := s.store.AppendHistory(item); err != nil {
		return results, fmt.Errorf("save query history: %w", err)
	}
	return results, nil
}

func (s *Service) registerQuery(id, connID string, p *pool, cancel context.CancelFunc) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.pools[connID] != p {
		return errors.New("connection closed")
	}
	if _, exists := s.queries[id]; exists {
		return fmt.Errorf("query %q is already running", id)
	}
	s.queries[id] = runningQuery{connID, cancel}
	return nil
}

func (s *Service) removeQuery(queryID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.queries, queryID)
}

func (s *Service) CancelQuery(queryID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	query, found := s.queries[queryID]
	if found {
		query.cancel()
	}
	return found
}

func (s *Service) ListRunningQueryIDs() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ids := make([]string, 0, len(s.queries))
	for id := range s.queries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func runStatements(ctx context.Context, p *pool, id, schema string, statements []statement, maxRows int) []model.QueryResult {
	conn, err := p.db.Conn(ctx)
	if err != nil {
		return []model.QueryResult{{QueryID: id, Error: queryError(ctx, err, p.config)}}
	}
	defer conn.Close()
	if schema != "" {
		if query := p.dialect.UseSchemaSQL(schema); query != "" {
			defer discardConn(conn)
			if _, err := conn.ExecContext(ctx, query); err != nil {
				return []model.QueryResult{{QueryID: id, Error: queryError(ctx, err, p.config)}}
			}
		}
	}
	results := make([]model.QueryResult, 0, len(statements))
	usesSession := slices.ContainsFunc(statements, func(stmt statement) bool {
		switch stmt.words[0] {
		case "BEGIN", "START", "SAVEPOINT", "SET", "USE", "RESET", "DISCARD":
			return true
		default:
			return false
		}
	})
	if usesSession {
		if p.config.Type == model.SQLite {
			defer func() {
				cleanup, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				_, _ = conn.ExecContext(cleanup, "ROLLBACK")
			}()
		} else if schema == "" {
			defer discardConn(conn)
		}
	}
	for _, stmt := range statements {
		start := time.Now()
		result, err := executeStatement(ctx, conn, stmt, maxRows)
		result.QueryID = id
		result.DurationMs = time.Since(start).Milliseconds()
		if err != nil {
			result.Error = queryError(ctx, err, p.config)
		}
		results = append(results, result)
		if err != nil {
			break
		}
	}
	return results
}

func discardConn(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return sqldriver.ErrBadConn })
}

func queryError(ctx context.Context, err error, config model.ConnectionConfig) string {
	if ctx.Err() != nil {
		return ctx.Err().Error()
	}
	return credentialSafeError(err, config).Error()
}

func executeStatement(ctx context.Context, conn *sql.Conn, stmt statement, maxRows int) (model.QueryResult, error) {
	if returnsRows(stmt.words) {
		rows, err := conn.QueryContext(ctx, stmt.text)
		if err != nil {
			return model.QueryResult{IsSelect: true}, err
		}
		return readResult(rows, maxRows)
	}
	result, err := conn.ExecContext(ctx, stmt.text)
	if err != nil {
		return model.QueryResult{}, err
	}
	out := model.QueryResult{Message: "Statement executed"}
	if n, err := result.RowsAffected(); err == nil && n >= 0 {
		out.AffectedRows = n
	}
	return out, nil
}

func returnsRows(words []string) bool {
	if words[0] == "WITH" {
		for i := 1; i < len(words); i++ {
			switch words[i] {
			case "SELECT", "VALUES", "TABLE", "INSERT", "UPDATE", "DELETE", "MERGE", "REPLACE":
				words = words[i:]
				goto classified
			}
		}
	}
classified:
	switch words[0] {
	case "SELECT", "VALUES", "TABLE", "SHOW", "DESCRIBE", "DESC", "EXPLAIN", "PRAGMA", "CALL", "EXEC", "EXECUTE", "(":
		return true
	case "INSERT", "UPDATE", "DELETE", "MERGE", "REPLACE":
		return slices.Contains(words[1:], "RETURNING")
	default:
		return false
	}
}

func readResult(rows *sql.Rows, limit int) (model.QueryResult, error) {
	return readResultWithRaw(rows, limit, nil)
}

func readResultWithRaw(rows *sql.Rows, limit int, capture func(columns []string, raw, row []any)) (model.QueryResult, error) {
	defer rows.Close()
	result := model.QueryResult{IsSelect: true, Rows: [][]any{}}
	var err error
	result.Columns, err = rows.Columns()
	if err != nil {
		return result, err
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		return result, err
	}
	result.ColumnTypes = make([]string, len(types))
	for i, col := range types {
		result.ColumnTypes[i] = col.DatabaseTypeName()
	}
	scanner := newRowScanner(len(result.Columns))
	for rows.Next() {
		if len(result.Rows) == limit {
			result.Truncated = true
			break
		}
		row, err := scanner.scan(rows)
		if err != nil {
			return result, err
		}
		if capture != nil {
			capture(result.Columns, scanner.values, row)
		}
		result.Rows = append(result.Rows, row)
		result.RowCount++
	}
	return result, rows.Err()
}

type rowScanner struct {
	values  []any
	targets []any
}

func newRowScanner(width int) rowScanner {
	scanner := rowScanner{values: make([]any, width), targets: make([]any, width)}
	for i := range scanner.values {
		scanner.targets[i] = &scanner.values[i]
	}
	return scanner
}

func (s rowScanner) scan(rows *sql.Rows) ([]any, error) {
	if err := rows.Scan(s.targets...); err != nil {
		return nil, err
	}
	result := make([]any, len(s.values))
	for i, value := range s.values {
		result[i] = normalizeValue(value)
	}
	return result, nil
}

func normalizeValue(value any) any {
	switch v := value.(type) {
	case []byte:
		if utf8.Valid(v) {
			return string(v)
		}
		return base64.StdEncoding.EncodeToString(v)
	case time.Time:
		return v.Format(time.RFC3339Nano)
	default:
		return value
	}
}
