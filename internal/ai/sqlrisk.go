package ai

import "strings"

const RiskRead = "readonly"

type SQLRiskResult struct {
	Risk       string   `json:"risk"`
	ReadOnly   bool     `json:"readOnly"`
	Reason     string   `json:"reason"`
	Statements []string `json:"statements"`
}

func (r SQLRiskResult) IsSingleRead() bool {
	return r.Risk == RiskRead && len(r.Statements) == 1
}

type riskLevel uint8

const (
	readOnly riskLevel = iota
	write
	ddl
	destructive
)

// ClassifySQLRisk inspects a script without executing it or connecting to a database.
func ClassifySQLRisk(sqlText string) SQLRiskResult {
	lexer := sqlRiskLexer{}
	lexer.scan(sqlText, 0)
	statements := []string{}
	highest, reason := readOnly, "Only read-only statements detected."
	start, first := 0, 0
	for i := 0; i <= len(lexer.tokens); i++ {
		if i < len(lexer.tokens) && lexer.tokens[i].text != ";" {
			continue
		}
		end := len(sqlText)
		if i < len(lexer.tokens) {
			end = lexer.tokens[i].offset
		}
		if first < i {
			statements = append(statements, strings.TrimSpace(sqlText[start:end]))
			if level, why := statementRisk(lexer.tokens[first:i], 0); level > highest {
				highest, reason = level, why
			}
		}
		start, first = end+1, i+1
	}
	if len(statements) == 0 {
		reason = "No SQL statements detected."
	}
	return SQLRiskResult{
		Risk:     [...]string{RiskRead, "write", "ddl", "destructive"}[highest],
		ReadOnly: highest == readOnly, Reason: reason, Statements: statements,
	}
}

func statementRisk(tokens []riskToken, depth int) (riskLevel, string) {
	if len(tokens) == 0 || depth > 64 || hasToken(tokens, "<invalid>") {
		return write, "SQL could not be classified reliably."
	}
	keyword := tokens[0].text
	switch keyword {
	case "SELECT":
		if hasTopLevelToken(tokens[1:], "INTO") {
			return write, "SELECT INTO can create a table or write output."
		}
		return readOnly, ""
	case "SHOW", "DESC", "DESCRIBE", "VALUES", "TABLE":
		return readOnly, ""
	case "INSERT", "UPDATE", "REPLACE", "MERGE":
		return write, keyword + " modifies data."
	case "DELETE":
		if hasTopLevelToken(tokens[1:], "WHERE") {
			return write, "DELETE with WHERE modifies data."
		}
		return destructive, "DELETE without a top-level WHERE can remove all rows."
	case "CREATE", "ALTER", "RENAME", "COMMENT":
		return ddl, keyword + " changes schema or metadata."
	case "DROP", "TRUNCATE", "FLUSH", "GRANT", "REVOKE", "SHUTDOWN":
		return destructive, keyword + " can remove data or change database-wide state or access."
	case "PRAGMA":
		if readOnlyPragma(tokens[1:]) {
			return readOnly, ""
		}
		return write, "PRAGMA can change database settings or state."
	case "EXPLAIN":
		return explainRisk(tokens[1:], depth)
	case "WITH":
		return withRisk(tokens[1:], depth)
	default:
		return write, "Statement is not recognized as read-only."
	}
}

func hasToken(tokens []riskToken, text string) bool {
	for _, token := range tokens {
		if token.text == text {
			return true
		}
	}
	return false
}

func hasTopLevelToken(tokens []riskToken, text string) bool {
	depth := 0
	for _, token := range tokens {
		switch token.text {
		case "(":
			depth++
		case ")":
			depth--
		default:
			if depth == 0 && token.text == text {
				return true
			}
		}
	}
	return false
}

func readOnlyPragma(tokens []riskToken) bool {
	if len(tokens) >= 3 && tokens[1].text == "." {
		tokens = tokens[2:]
	}
	if len(tokens) == 0 || hasToken(tokens, "=") {
		return false
	}
	switch tokens[0].text {
	case "INCREMENTAL_VACUUM", "OPTIMIZE", "SHRINK_MEMORY", "WAL_CHECKPOINT":
		return false
	}
	if !hasToken(tokens, "(") {
		return true
	}
	switch tokens[0].text {
	case "TABLE_INFO", "TABLE_XINFO", "TABLE_LIST", "INDEX_INFO", "INDEX_XINFO", "INDEX_LIST",
		"FOREIGN_KEY_LIST", "FOREIGN_KEY_CHECK", "INTEGRITY_CHECK", "QUICK_CHECK":
		return true
	default:
		return false
	}
}

func explainRisk(tokens []riskToken, depth int) (riskLevel, string) {
	analyze := tokenIs(tokens, "ANALYZE") || tokenIs(tokens, "ANALYSE")
	if analyze {
		tokens = tokens[1:]
		if tokenIs(tokens, "VERBOSE") {
			tokens = tokens[1:]
		}
	} else if tokenIs(tokens, "(") {
		options, rest, ok := sqlGroup(tokens)
		if !ok {
			return write, "EXPLAIN options could not be parsed."
		}
		for i, option := range options {
			if option.text == "ANALYZE" || option.text == "ANALYSE" {
				next := options[i+1:]
				if tokenIs(next, "=") {
					next = next[1:]
				}
				analyze = !tokenIs(next, "FALSE") && !tokenIs(next, "OFF") && !tokenIs(next, "0")
			}
		}
		tokens = rest
	}
	if analyze {
		return statementRisk(tokens, depth+1)
	}
	return readOnly, ""
}

func withRisk(tokens []riskToken, depth int) (riskLevel, string) {
	if tokenIs(tokens, "RECURSIVE") {
		tokens = tokens[1:]
	}
	var highest riskLevel
	var reason string
	for len(tokens) > 0 {
		tokens = tokens[1:] // CTE name
		if tokenIs(tokens, "(") {
			_, rest, ok := sqlGroup(tokens)
			if !ok {
				break
			}
			tokens = rest
		}
		if !tokenIs(tokens, "AS") {
			break
		}
		tokens = tokens[1:]
		if tokenIs(tokens, "NOT") {
			tokens = tokens[1:]
		}
		if tokenIs(tokens, "MATERIALIZED") {
			tokens = tokens[1:]
		}
		body, rest, ok := sqlGroup(tokens)
		if !ok {
			break
		}
		if level, why := statementRisk(body, depth+1); level > highest {
			highest, reason = level, why
		}
		if !tokenIs(rest, ",") {
			if level, why := statementRisk(rest, depth+1); level > highest {
				return level, why
			}
			return highest, reason
		}
		tokens = rest[1:]
	}
	return write, "WITH clause could not be parsed."
}

func tokenIs(tokens []riskToken, text string) bool {
	return len(tokens) > 0 && tokens[0].text == text
}

func sqlGroup(tokens []riskToken) (body, rest []riskToken, ok bool) {
	if !tokenIs(tokens, "(") {
		return nil, nil, false
	}
	depth := 1
	for i, token := range tokens[1:] {
		switch token.text {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				return tokens[1 : i+1], tokens[i+2:], true
			}
		}
	}
	return nil, nil, false
}

type riskToken struct {
	text   string
	offset int
}

type sqlRiskLexer struct {
	tokens []riskToken
}

func (l *sqlRiskLexer) scan(input string, offset int) {
	for i := 0; i < len(input); {
		start, ch := i, input[i]
		var token string
		switch {
		case ch <= ' ':
			i++
		case ch == '#' || strings.HasPrefix(input[i:], "--"):
			i = len(input)
			if end := strings.IndexAny(input[start:], "\r\n"); end >= 0 {
				i = start + end + 1
			}
		case strings.HasPrefix(input[i:], "/*!"):
			end := strings.Index(input[i+3:], "*/")
			if end < 0 {
				l.tokens = append(l.tokens, riskToken{"<invalid>", offset + start})
				return
			}
			body, closeAt := i+3, i+3+end
			for body < closeAt && input[body] >= '0' && input[body] <= '9' {
				body++
			}
			l.scan(input[body:closeAt], offset+body)
			i = closeAt + 2
		case strings.HasPrefix(input[i:], "/*"):
			i = skipBlockComment(input, i+2)
		case ch == '$' && dollarTag(input[i:]) != "":
			tag := dollarTag(input[i:])
			end := strings.Index(input[i+len(tag):], tag)
			i, token = -1, "<quoted>"
			if end >= 0 {
				i = start + 2*len(tag) + end
			}
		case ch == '\'' || ch == '"' || ch == '`' || ch == '[':
			closer := ch
			if ch == '[' {
				closer = ']'
			}
			i, token = skipQuoted(input, i+1, closer), "<quoted>"
		case sqlWordByte(ch):
			for i++; i < len(input) && (sqlWordByte(input[i]) || input[i] == '$'); i++ {
			}
			token = strings.ToUpper(input[start:i])
		default:
			i++
			token = string(ch)
		}
		if i < 0 {
			l.tokens = append(l.tokens, riskToken{"<invalid>", offset + start})
			return
		}
		if token != "" {
			l.tokens = append(l.tokens, riskToken{token, offset + start})
		}
	}
}

func skipBlockComment(input string, i int) int {
	depth := 1
	for i+1 < len(input) {
		switch input[i : i+2] {
		case "/*":
			depth++
			i++
		case "*/":
			depth--
			if depth == 0 {
				return i + 2
			}
			i++
		}
		i++
	}
	return -1
}

func skipQuoted(input string, i int, closer byte) int {
	for i < len(input) {
		if input[i] == '\\' && (closer == '\'' || closer == '"') {
			i += 2
			continue
		}
		if input[i] != closer {
			i++
			continue
		}
		i++
		if closer == ']' || i == len(input) || input[i] != closer {
			return i
		}
		i++
	}
	return -1
}

func dollarTag(input string) string {
	for i := 1; i < len(input); i++ {
		ch := input[i]
		if ch == '$' {
			return input[:i+1]
		}
		if !sqlWordByte(ch) || i == 1 && ch >= '0' && ch <= '9' {
			break
		}
	}
	return ""
}

func sqlWordByte(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' ||
		ch >= '0' && ch <= '9' || ch == '_' || ch >= 0x80
}
