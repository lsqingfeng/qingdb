package service

import (
	"errors"
	"fmt"
	"strings"

	"qingdb/internal/model"
)

type sqlToken struct {
	text  string
	start int
}

type statement struct {
	text  string
	words []string
}

func splitSQL(input string, kind model.DBType) ([]statement, error) {
	tokens, err := tokenizeSQL(input, kind)
	if err != nil {
		return nil, err
	}
	var statements []statement
	var words []string
	var start, depth int
	var trigger, triggerBody bool
	var cases int
	for _, token := range tokens {
		switch token.text {
		case ";":
			if !triggerBody {
				if len(words) > 0 {
					statements = append(statements, statement{strings.TrimSpace(input[start:token.start]), words})
				}
				start, depth, words, trigger = token.start+1, 0, nil, false
			}
			continue
		case "(":
			depth++
		case ")":
			depth--
		}
		if len(words) == 0 || depth == 0 {
			words = append(words, token.text)
		}
		if kind != model.SQLite || depth != 0 {
			continue
		}
		if token.text == "TRIGGER" && words[0] == "CREATE" &&
			(len(words) == 2 || len(words) == 3 && (words[1] == "TEMP" || words[1] == "TEMPORARY")) {
			trigger = true
		}
		if !trigger {
			continue
		}
		switch token.text {
		case "BEGIN":
			triggerBody = true
		case "CASE":
			cases++
		case "END":
			if cases > 0 {
				cases--
			} else {
				triggerBody = false
			}
		}
	}
	if len(words) > 0 {
		statements = append(statements, statement{strings.TrimSpace(input[start:]), words})
	}
	return statements, nil
}

func validateWhere(input string, kind model.DBType) error {
	if input == "" {
		return nil
	}
	tokens, err := tokenizeSQL(input, kind)
	if err != nil {
		return fmt.Errorf("invalid WHERE clause: %w", err)
	}
	depth := 0
	for _, token := range tokens {
		next := token.start + 1
		switch {
		case token.text == "?" && kind != model.Postgres,
			token.text == "$" && kind == model.Postgres && next < len(input) && input[next] >= '0' && input[next] <= '9' &&
				(token.start == 0 || !wordPart(input[token.start-1])),
			kind == model.SQLite && (token.text == ":" || token.text == "@" || token.text == "$") &&
				next < len(input) && wordPart(input[next]),
			kind == model.DM && token.text == ":" && next < len(input) && wordPart(input[next]):
			return errors.New("manual WHERE clause does not support bound parameters")
		}
		switch token.text {
		case "(":
			depth++
		case ")":
			depth--
		case ";", "mysql-version-comment":
			return errors.New("WHERE clause must contain a single expression")
		}
		if depth < 0 {
			break
		}
	}
	if len(tokens) == 0 || depth != 0 {
		return errors.New("WHERE clause must contain a balanced expression")
	}
	return nil
}

func tokenizeSQL(input string, kind model.DBType) ([]sqlToken, error) {
	var tokens []sqlToken
	mysql := kind == model.MySQL || kind == model.TiDB
	for i := 0; i < len(input); {
		start := i
		ch := input[i]
		switch {
		case sqlSpace(ch):
			i++
		case strings.HasPrefix(input[i:], "--") && (!mysql || i+2 == len(input) || sqlSpace(input[i+2])),
			mysql && ch == '#':
			if end := strings.IndexByte(input[i:], '\n'); end >= 0 {
				i += end + 1
			} else {
				i = len(input)
			}
		case strings.HasPrefix(input[i:], "/*"):
			end, err := blockCommentEnd(input, i+2, kind == model.Postgres)
			if err != nil {
				return nil, err
			}
			// MySQL executes version comments. Mark them so WHERE cannot conceal SQL.
			if mysql && strings.HasPrefix(input[i:], "/*!") {
				tokens = append(tokens, sqlToken{"mysql-version-comment", start})
			}
			i = end
		case kind == model.Postgres && ch == '$' && dollarDelimiter(input[i:]) != "":
			tag := dollarDelimiter(input[i:])
			end := strings.Index(input[i+len(tag):], tag)
			if end < 0 {
				return nil, errors.New("unterminated dollar-quoted string")
			}
			i += 2*len(tag) + end
			tokens = append(tokens, sqlToken{"literal", start})
		case kind == model.DM && (ch == 'q' || ch == 'Q') && i+2 < len(input) && input[i+1] == '\'':
			end, err := dmQuoteEnd(input, i+2)
			if err != nil {
				return nil, err
			}
			i = end
			tokens = append(tokens, sqlToken{"literal", start})
		case ch == '\'' || ch == '"' || ch == '`' && (mysql || kind == model.SQLite) || ch == '[' && kind == model.SQLite:
			closeQuote := ch
			if ch == '[' {
				closeQuote = ']'
			}
			pgEscape := kind == model.Postgres && ch == '\'' && i > 0 && (input[i-1] == 'e' || input[i-1] == 'E') &&
				(i == 1 || !wordPart(input[i-2]))
			end, err := quoteEnd(input, i+1, closeQuote, (mysql && ch != '`') || pgEscape)
			if err != nil {
				return nil, err
			}
			i = end
			tokens = append(tokens, sqlToken{"literal", start})
		case wordPart(ch):
			for i++; i < len(input) && wordPart(input[i]); i++ {
			}
			tokens = append(tokens, sqlToken{strings.ToUpper(input[start:i]), start})
		default:
			tokens = append(tokens, sqlToken{string(ch), start})
			i++
		}
	}
	return tokens, nil
}

func blockCommentEnd(input string, i int, nested bool) (int, error) {
	depth := 1
	for i+1 < len(input) {
		switch input[i : i+2] {
		case "/*":
			if nested {
				depth++
				i += 2
				continue
			}
		case "*/":
			depth--
			if depth == 0 {
				return i + 2, nil
			}
			i += 2
			continue
		}
		i++
	}
	return 0, errors.New("unterminated SQL block comment")
}

func quoteEnd(input string, i int, delimiter byte, backslash bool) (int, error) {
	for i < len(input) {
		if backslash && input[i] == '\\' {
			i += 2
			continue
		}
		if input[i] != delimiter {
			i++
			continue
		}
		i++
		if delimiter == ']' || i == len(input) || input[i] != delimiter {
			return i, nil
		}
		i++
	}
	return 0, errors.New("unterminated SQL quote")
}

func dmQuoteEnd(input string, i int) (int, error) {
	delimiter := input[i]
	switch delimiter {
	case '[':
		delimiter = ']'
	case '(':
		delimiter = ')'
	case '{':
		delimiter = '}'
	case '<':
		delimiter = '>'
	}
	end := strings.Index(input[i+1:], string([]byte{delimiter, '\''}))
	if end < 0 {
		return 0, errors.New("unterminated DM quoted string")
	}
	return i + end + 3, nil
}

func dollarDelimiter(input string) string {
	for i := 1; i < len(input); i++ {
		ch := input[i]
		if ch == '$' {
			return input[:i+1]
		}
		if !wordPart(ch) || i == 1 && ch >= '0' && ch <= '9' {
			break
		}
	}
	return ""
}

func sqlSpace(ch byte) bool { return ch <= ' ' }
func wordPart(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '_' || ch >= 0x80
}
