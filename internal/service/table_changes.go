package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"qingdb/internal/driver"
	"qingdb/internal/model"
)

type encodedKey struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

func encodeKey(value any) any {
	switch v := value.(type) {
	case float32:
		return float64(v)
	case int64:
		return encodedKey{"int64", strconv.FormatInt(v, 10)}
	case []byte:
		return encodedKey{"bytes", base64.StdEncoding.EncodeToString(v)}
	case time.Time:
		return encodedKey{"time", v.Format(time.RFC3339Nano)}
	default:
		return value
	}
}

func decodeKey(value any) (any, error) {
	var key encodedKey
	switch v := value.(type) {
	case map[string]any: // Wails decodes values nested in an interface as maps.
		key.Type, _ = v["type"].(string)
		key.Text, _ = v["text"].(string)
	case encodedKey:
		key = v
	default:
		return value, nil
	}
	switch key.Type {
	case "int64":
		return strconv.ParseInt(key.Text, 10, 64)
	case "bytes":
		return base64.StdEncoding.DecodeString(key.Text)
	case "time":
		return time.Parse(time.RFC3339Nano, key.Text)
	default:
		return nil, errors.New("invalid encoded row key")
	}
}

func identityColumns(columns []model.ColumnInfo) map[string]struct{} {
	names := make(map[string]struct{}, len(columns))
	for _, column := range columns {
		if column.IsPrimaryKey {
			names[column.Name] = struct{}{}
		}
	}
	if len(names) == 0 {
		for _, column := range columns {
			names[column.Name] = struct{}{}
		}
	}
	return names
}

func (s *Service) ApplyTableChanges(ctx context.Context, connID, schema, table string, batch model.TableChangeBatch) (model.TableChangeResult, error) {
	return withConnectionContext(ctx, s, connID, func(ctx context.Context, p *pool, conn *sql.Conn) (model.TableChangeResult, error) {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		id := uuid.NewString()
		if err := s.registerQuery(id, connID, p, cancel); err != nil {
			return model.TableChangeResult{}, err
		}
		defer s.removeQuery(id)

		start := time.Now()
		result, err := applyTableChanges(ctx, p, conn, schema, table, batch)
		if err != nil {
			return model.TableChangeResult{}, credentialSafeError(err, p.config)
		}
		result.DurationMs = time.Since(start).Milliseconds()
		if len(result.ExecutedSQL) > 0 {
			item := model.HistoryItem{
				ID: id, ConnID: connID, ConnName: p.config.Name, DBType: p.config.Type,
				SQL: "-- " + result.Summary, Status: "success", ExecutedAt: start.UTC().Format(time.RFC3339Nano),
				DurationMs: result.DurationMs, RowCount: result.Inserted + result.Updated + result.Deleted,
			}
			if err := s.store.AppendHistory(item); err != nil {
				// The transaction has committed. Returning an error here would invite a duplicate retry.
				log.Printf("save table change history: %v", err)
				result.Summary += " (query history unavailable)"
			}
		}
		return result, nil
	})
}

func applyTableChanges(ctx context.Context, p *pool, conn *sql.Conn, schema, table string, batch model.TableChangeBatch) (model.TableChangeResult, error) {
	var result model.TableChangeResult
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	schema, columns, err := tableColumns(ctx, p, tx, schema, table)
	if err != nil {
		return result, err
	}
	statements, err := buildTableChanges(p.dialect, schema, table, columns, batch)
	if err != nil {
		return result, err
	}
	if len(statements) > 0 && (p.config.Type == model.MySQL || p.config.Type == model.TiDB) {
		if err := requireTransactionalTable(ctx, p, tx, schema, table); err != nil {
			return result, err
		}
	}
	for _, stmt := range statements {
		executed, err := tx.ExecContext(ctx, stmt.sql, queryArgs(p, stmt.args)...)
		if err == nil && stmt.kind != "insert" {
			var affected int64
			affected, err = executed.RowsAffected()
			if err == nil && affected != 1 {
				err = fmt.Errorf("expected exactly 1 affected row, got %d (row changed or identity is ambiguous)", affected)
			}
		}
		if err != nil {
			return model.TableChangeResult{}, fmt.Errorf("%s row %d: %w", stmt.kind, stmt.index, err)
		}
		result.ExecutedSQL = append(result.ExecutedSQL, stmt.sql)
	}
	if err := tx.Commit(); err != nil {
		return model.TableChangeResult{}, err
	}
	result.Deleted, result.Updated, result.Inserted = len(batch.Deletes), len(batch.Updates), len(batch.Inserts)
	name := strings.NewReplacer("\n", " ", "\r", " ").Replace(schema + "." + table)
	result.Summary = fmt.Sprintf("%s: inserted %d, updated %d, deleted %d", name, result.Inserted, result.Updated, result.Deleted)
	return result, nil
}

func requireTransactionalTable(ctx context.Context, p *pool, tx *sql.Tx, schema, table string) error {
	// Resolve the table in this transaction before checking its engine. MySQL
	// holds the metadata lock until commit, preventing concurrent engine changes.
	source := p.dialect.QuoteIdent(schema) + "." + p.dialect.QuoteIdent(table)
	rows, err := tx.QueryContext(ctx, "SELECT 1 FROM "+source+" WHERE 1 = 0")
	if err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var count int
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.TABLES t
		JOIN information_schema.ENGINES e ON e.ENGINE = t.ENGINE
		WHERE t.TABLE_SCHEMA = ? AND t.TABLE_NAME = ? AND e.TRANSACTIONS = 'YES'`, schema, table).Scan(&count)
	if err == nil && count != 1 {
		err = errors.New("table does not support transactional changes")
	}
	return err
}

type tableStatement struct {
	kind, sql string
	index     int
	args      []any
}

func buildTableChanges(d driver.Dialect, schema, table string, columns []model.ColumnInfo, batch model.TableChangeBatch) ([]tableStatement, error) {
	allowed := make(map[string]bool, len(columns))
	order := make([]string, 0, len(columns))
	for _, column := range columns {
		allowed[column.Name] = true
		order = append(order, column.Name)
	}
	validate := func(values map[string]model.CellValue) error {
		for name := range values {
			if !allowed[name] {
				return fmt.Errorf("invalid change column %q for table %q", name, table)
			}
		}
		return nil
	}

	identity := identityColumns(columns)
	keysFor := func(values map[string]model.CellValue) (map[string]model.CellValue, error) {
		if err := validate(values); err != nil {
			return nil, err
		}
		keys := make(map[string]model.CellValue, len(identity))
		for name := range identity {
			value, ok := values[name]
			if !ok {
				return nil, fmt.Errorf("missing original row key %q", name)
			}
			if !value.IsNull {
				var err error
				value.Value, err = decodeKey(value.Value)
				if err != nil {
					return nil, fmt.Errorf("invalid original row key %q: %w", name, err)
				}
			}
			keys[name] = value
		}
		return keys, nil
	}

	statements := make([]tableStatement, 0, len(batch.Deletes)+len(batch.Updates)+len(batch.Inserts))
	for i, row := range batch.Deletes {
		keys, err := keysFor(row.Keys)
		if err != nil {
			return nil, fmt.Errorf("delete row %d: %w", i+1, err)
		}
		query, args, err := d.BuildDeleteSQL(schema, table, keys)
		if err != nil {
			return nil, fmt.Errorf("delete row %d: %w", i+1, err)
		}
		statements = append(statements, tableStatement{"delete", query, i + 1, args})
	}
	for i, row := range batch.Updates {
		keys, err := keysFor(row.Keys)
		if err == nil {
			err = validate(row.Changes)
		}
		if err != nil {
			return nil, fmt.Errorf("update row %d: %w", i+1, err)
		}
		query, args, err := d.BuildUpdateSQL(schema, table, keys, row.Changes)
		if err != nil {
			return nil, fmt.Errorf("update row %d: %w", i+1, err)
		}
		statements = append(statements, tableStatement{"update", query, i + 1, args})
	}
	for i, row := range batch.Inserts {
		if err := validate(row.Values); err != nil {
			return nil, fmt.Errorf("insert row %d: %w", i+1, err)
		}
		query, args, err := d.BuildInsertSQL(schema, table, row.Values, order)
		if err != nil {
			return nil, fmt.Errorf("insert row %d: %w", i+1, err)
		}
		statements = append(statements, tableStatement{"insert", query, i + 1, args})
	}
	return statements, nil
}
