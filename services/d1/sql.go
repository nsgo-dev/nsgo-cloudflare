package d1

import (
	"slices"
	"strings"
)

// Risk is what a statement does that a user may not have meant.
type Risk uint8

const (
	// RiskNone is a statement that reads, adds, or says which rows it changes.
	RiskNone Risk = iota
	// RiskAllRows is an UPDATE or DELETE of every row: without a WHERE, or with one that names no column.
	RiskAllRows
	// RiskDrop is a statement that takes away a table, a column or another part of the schema.
	RiskDrop
)

// Statement is one statement of a script.
type Statement struct {
	// Text is the statement without the space, the comments and the semicolon around it. It starts at byte Start of the script.
	Text  string
	Start int
	Risk  Risk
}

type tokenKind uint8

const (
	tokenWord tokenKind = iota
	// tokenName is an identifier in quotes, never a keyword.
	tokenName
	tokenText
	tokenOther
)

type token struct {
	kind       tokenKind
	start, end int
	// word is a tokenWord in capitals, or the character of a tokenOther.
	word string
}

// Split parts sql into its statements as SQLite does, knowing its texts, its quoted names, its comments and the semicolons inside a trigger, and says what each one risks. Empty statements are left out.
func Split(sql string) []Statement {
	var out []Statement
	var tokens []token
	add := func() {
		if len(tokens) > 0 {
			start := tokens[0].start
			out = append(out, Statement{Text: sql[start:tokens[len(tokens)-1].end], Start: start, Risk: riskOf(tokens)})
		}
		tokens = nil
	}
	for at := 0; at < len(sql); {
		t, ok := next(sql, at)
		at = t.end
		if !ok {
			continue
		}
		if t.word == ";" && !insideTrigger(tokens) {
			add()
			continue
		}
		tokens = append(tokens, t)
	}
	add()
	return out
}

// next reads the token at byte at of sql, and is not ok for space and comments, which only end.
func next(sql string, at int) (token, bool) {
	c := sql[at]
	rest := sql[at:]
	// until is the end of what goes on to close, or of sql when nothing closes it.
	until := func(from int, close string) int {
		if i := strings.Index(rest[from:], close); i >= 0 {
			return at + from + i + len(close)
		}
		return len(sql)
	}
	switch {
	case strings.IndexByte(" \t\n\r\f", c) >= 0:
		return token{end: at + 1}, false
	case strings.HasPrefix(rest, "--"):
		return token{end: until(2, "\n")}, false
	case strings.HasPrefix(rest, "/*"):
		return token{end: until(2, "*/")}, false
	case c == '\'' || c == '"' || c == '`':
		end := at + 1
		for end < len(sql) {
			if sql[end] != c {
				end++
				continue
			}
			end++
			// Twice the quote is the quote itself.
			if end == len(sql) || sql[end] != c {
				break
			}
			end++
		}
		kind := tokenName
		if c == '\'' {
			kind = tokenText
		}
		return token{kind: kind, start: at, end: end}, true
	case c == '[':
		return token{kind: tokenName, start: at, end: until(1, "]")}, true
	case isWord(c):
		end := at + 1
		for end < len(sql) && isWord(sql[end]) {
			end++
		}
		return token{kind: tokenWord, start: at, end: end, word: strings.ToUpper(sql[at:end])}, true
	}
	return token{kind: tokenOther, start: at, end: at + 1, word: string(rune(c))}, true
}

// isWord reports whether c is in a keyword, a name or a number; every byte past ASCII is, as in SQLite.
func isWord(c byte) bool {
	return c == '_' || c == '$' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// unexplained is tokens after EXPLAIN or EXPLAIN QUERY PLAN, and whether they were there.
func unexplained(tokens []token) ([]token, bool) {
	if len(tokens) == 0 || tokens[0].word != "EXPLAIN" {
		return tokens, false
	}
	if len(tokens) > 2 && tokens[1].word == "QUERY" && tokens[2].word == "PLAN" {
		return tokens[3:], true
	}
	return tokens[1:], true
}

// insideTrigger reports whether a semicolon after tokens belongs to the body of a CREATE TRIGGER, which only the one after its own END closes.
func insideTrigger(tokens []token) bool {
	t, _ := unexplained(tokens)
	if len(t) < 2 || t[0].word != "CREATE" {
		return false
	}
	if t = t[1:]; t[0].word == "TEMP" || t[0].word == "TEMPORARY" {
		t = t[1:]
	}
	if len(t) == 0 || t[0].word != "TRIGGER" || !slices.ContainsFunc(t, func(t token) bool { return t.word == "BEGIN" }) {
		return false
	}
	// A CASE ends in END too, but not after a semicolon.
	last := t[len(t)-2:]
	return last[0].word != ";" || last[1].word != "END"
}

func riskOf(tokens []token) Risk {
	tokens, explained := unexplained(tokens)
	if explained || len(tokens) == 0 {
		return RiskNone
	}
	verb := 0
	if tokens[0].word == "WITH" {
		verb = topLevel(tokens, 1, "SELECT", "VALUES", "INSERT", "REPLACE", "UPDATE", "DELETE")
		if verb < 0 {
			return RiskNone
		}
	}
	switch tokens[verb].word {
	case "DROP", "TRUNCATE":
		return RiskDrop
	case "ALTER":
		if topLevel(tokens, verb, "DROP") >= 0 {
			return RiskDrop
		}
	case "UPDATE", "DELETE":
		where := topLevel(tokens, verb, "WHERE")
		if where < 0 {
			return RiskAllRows
		}
		end := topLevel(tokens, where, "RETURNING", "ORDER", "LIMIT")
		if end < 0 {
			end = len(tokens)
		}
		// WHERE 1 and WHERE true choose no rows either.
		if !slices.ContainsFunc(tokens[where+1:end], func(t token) bool {
			return t.kind == tokenName || t.kind == tokenWord && !slices.Contains(constants, t.word) && (t.word[0] < '0' || t.word[0] > '9')
		}) {
			return RiskAllRows
		}
	}
	return RiskNone
}

// constants are the words a condition can have without looking at a row.
var constants = []string{"TRUE", "FALSE", "NOT", "NULL", "IS", "AND", "OR", "BETWEEN", "LIKE", "IN"}

// topLevel is the index of the first of words outside parentheses at or after from, -1 without one.
func topLevel(tokens []token, from int, words ...string) int {
	depth := 0
	for i := from; i < len(tokens); i++ {
		switch t := tokens[i]; {
		case t.word == "(":
			depth++
		case t.word == ")":
			depth--
		case depth == 0 && t.kind == tokenWord && slices.Contains(words, t.word):
			return i
		}
	}
	return -1
}

// Explain is the statement sql asking SQLite for its plan instead of running: whether it goes through a whole table or finds the rows by an index. Its parameters become NULL, which is what SQLite takes one without a value for, while D1 refuses to run it. Of several statements each asks for its own, since one without EXPLAIN would run.
func Explain(sql string) string {
	list := Split(sql)
	if len(list) < 2 {
		return explain(sql)
	}
	plans := make([]string, len(list))
	for i, s := range list {
		plans[i] = explain(s.Text)
	}
	return strings.Join(plans, ";\n")
}

func explain(sql string) string {
	var b strings.Builder
	var tokens []token
	from := 0
	for at := 0; at < len(sql); {
		t, ok := next(sql, at)
		at = t.end
		if !ok {
			continue
		}
		tokens = append(tokens, t)
		if t.word != "?" {
			continue
		}
		b.WriteString(sql[from:t.start] + "NULL")
		// A parameter may have a number.
		for at < len(sql) && sql[at] >= '0' && sql[at] <= '9' {
			at++
		}
		from = at
	}
	b.WriteString(sql[from:])
	if _, explained := unexplained(tokens); explained {
		return b.String()
	}
	return "EXPLAIN QUERY PLAN " + b.String()
}
