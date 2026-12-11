package service

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"modernc.org/sqlite"

	"qingdb/internal/model"
)

// RunReadOnlyQuery is the execution path for model-generated queries that have
// already passed the AI SQL risk gate.
func (s *Service) RunReadOnlyQuery(ctx context.Context, id, schema, query string, limit int) (model.QueryResult, string, error) {
	result, err := withConnectionContext(ctx, s, id, func(ctx context.Context, p *pool, conn *sql.Conn) (model.QueryResult, error) {
		stmt, err := readOnlyStatement(query, p.config.Type)
		if err != nil {
			return model.QueryResult{}, err
		}
		requested := schema
		schema, err = schemaName(ctx, p.dialect, conn, requested)
		if err != nil {
			return model.QueryResult{}, err
		}
		if p.config.Type == model.SQLite {
			if err := conn.QueryRowContext(ctx, "SELECT name FROM pragma_database_list WHERE name = ? COLLATE NOCASE", schema).Scan(&schema); err != nil {
				return model.QueryResult{}, err
			}
			return querySQLiteReadOnly(ctx, conn, stmt, limit)
		}
		// Start with the requested session schema, then discard the session so
		// model-driven queries cannot leak session state to the manual editor.
		defer discardConn(conn)
		if requested != "" {
			if _, err := conn.ExecContext(ctx, p.dialect.UseSchemaSQL(schema)); err != nil {
				return model.QueryResult{}, err
			}
			if p.config.Type == model.Postgres {
				actual, err := schemaName(ctx, p.dialect, conn, "")
				if err != nil || actual != schema {
					return model.QueryResult{}, errors.New("requested schema is unavailable")
				}
			}
		}
		tx, err := conn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return model.QueryResult{}, err
		}
		defer tx.Rollback()
		if p.config.Type == model.DM {
			// The driver's BeginTx attempts this command without checking its result.
			if _, err := tx.ExecContext(ctx, "SP_SET_SESSION_READONLY(1)"); err != nil {
				return model.QueryResult{}, err
			}
		}
		var args []any
		if p.config.Type == model.Postgres {
			// The extended protocol accepts only one statement.
			args = append(args, pgx.QueryExecModeExec)
		}
		rows, err := tx.QueryContext(ctx, stmt, args...)
		if err != nil {
			return model.QueryResult{}, err
		}
		return readResult(rows, limit)
	})
	return result, schema, err
}

// These routines can affect resources outside a transaction or access server files.
var unsafeSQLRoutine = regexp.MustCompile(`(?i)\b(?:dblink[a-z_]*|lo_(?:import|export)|pg_(?:read[a-z_]*file|stat_file|ls_[a-z_]+|advisory_[a-z_]+|try_advisory_[a-z_]+|notify|cancel_backend|terminate_backend|reload_conf)|set_config|load_file|get_lock|release_(?:all_)?locks?)["\x60]?\s*\(`)

func readOnlyStatement(query string, kind model.DBType) (string, error) {
	const refusal = "query refused by the read-only session policy. Present the SQL in a code block for manual user confirmation"
	statements, err := splitSQL(query, kind)
	if err != nil || len(statements) != 1 {
		return "", errors.New(refusal)
	}
	stmt := statements[0]
	if unsafeSQLRoutine.MatchString(stmt.text) {
		return "", errors.New(refusal)
	}
	switch stmt.words[0] {
	case "SELECT", "VALUES", "TABLE", "WITH", "SHOW", "DESC", "DESCRIBE", "EXPLAIN", "PRAGMA":
	default:
		return "", errors.New(refusal)
	}
	// The open connection may use a different string or comment mode from
	// the dialect tokenizer. Reject ambiguous MySQL syntax before sending SQL.
	if (kind == model.MySQL || kind == model.TiDB) && strings.ContainsAny(stmt.text, "\\#") {
		return "", errors.New(refusal)
	}
	tokens, err := tokenizeSQL(stmt.text, kind)
	if err != nil {
		return "", errors.New(refusal)
	}
	for index, token := range tokens {
		switch token.text {
		case "INTO", "UPDATE", "LOCK", "mysql-version-comment":
			return "", errors.New(refusal)
		case "SHARE":
			if index > 0 && tokens[index-1].text == "FOR" {
				return "", errors.New(refusal)
			}
		}
	}
	return stmt.text, nil
}

func querySQLiteReadOnly(ctx context.Context, conn *sql.Conn, query string, limit int) (model.QueryResult, error) {
	if err := setSQLiteAuthorizer(conn, authorizeSQLiteRead); err != nil {
		discardConn(conn)
		return model.QueryResult{}, err
	}
	defer func() {
		if err := setSQLiteAuthorizer(conn, nil); err != nil {
			discardConn(conn)
		}
	}()
	rows, err := conn.QueryContext(ctx, query)
	if err != nil {
		return model.QueryResult{}, err
	}
	return readResult(rows, limit)
}

func setSQLiteAuthorizer(conn *sql.Conn, policy sqlite.AuthorizerFn) error {
	return conn.Raw(func(driverConn any) error {
		registerer, ok := driverConn.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("SQLite read-only authorization unavailable")
		}
		return registerer.RegisterAuthorizer(policy)
	})
}

func authorizeSQLiteRead(action sqlite.AuthorizerActionCode, first, second, _, _ string) sqlite.AuthorizerReturnCode {
	switch action {
	case sqlite.AuthRead, sqlite.AuthSelect, sqlite.AuthRecursive:
		return sqlite.AuthorizerOK
	case sqlite.AuthFunction:
		switch strings.ToLower(second) {
		case "load_extension", "readfile", "writefile", "fts3_tokenizer":
		default:
			return sqlite.AuthorizerOK
		}
	case sqlite.AuthPragma:
		switch strings.ToLower(first) {
		case "table_info", "table_xinfo", "table_list", "index_info", "index_xinfo", "index_list",
			"foreign_key_list", "foreign_key_check", "integrity_check", "quick_check":
			return sqlite.AuthorizerOK
		case "database_list", "schema_version", "user_version", "page_count", "encoding":
			if second == "" {
				return sqlite.AuthorizerOK
			}
		}
	}
	return sqlite.AuthorizerDeny
}
