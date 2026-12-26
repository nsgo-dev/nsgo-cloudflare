package d1

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ErrNotKept is returned for a new row that the table did not take and gave no reason for, as one of its triggers can do.
var ErrNotKept = errors.New("the table did not keep the row")

// InsertRow adds a row of values, by the names of their columns, to t, which Describe returned. A column without one takes its default.
func (c *Client) InsertRow(ctx context.Context, accountID, databaseID string, t Table, values map[string]Value) error {
	var names, terms []string
	var params []any
	for _, col := range t.Columns {
		v, ok := values[col.Name]
		if !ok {
			continue
		}
		if col.Generated {
			return fmt.Errorf("%s is computed and takes no value", col.Name)
		}
		if v.Whole > 0 {
			return fmt.Errorf("%s was not read whole", col.Name)
		}
		var term string
		term, params = v.bind(params)
		names, terms = append(names, QuoteIdent(col.Name)), append(terms, term)
	}
	if len(names) != len(values) {
		return fmt.Errorf("%s does not have every column of the row", t.Name)
	}
	sql := "INSERT INTO " + QuoteIdent(t.Name) + " DEFAULT VALUES"
	if len(names) > 0 {
		sql = "INSERT INTO " + QuoteIdent(t.Name) + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(terms, ", ") + ")"
	}
	r, err := c.Query(ctx, accountID, databaseID, sql+" RETURNING 1", params...)
	if err == nil && len(r.Rows) == 0 {
		return ErrNotKept
	}
	return err
}

// CreateTable makes the table t: its Name, its Columns, and WithoutRowID and Strict. It returns t as Tables lists it.
func (c *Client) CreateTable(ctx context.Context, accountID, databaseID string, t Table) (Table, error) {
	sql, err := t.createSQL()
	if err != nil {
		return Table{}, err
	}
	if _, err := c.Query(ctx, accountID, databaseID, sql); err != nil {
		return Table{}, err
	}
	return Table{Name: t.Name, Kind: KindTable, SQL: sql, ColumnCount: len(t.Columns), WithoutRowID: t.WithoutRowID, Strict: t.Strict}, nil
}

func (t Table) createSQL() (string, error) {
	if t.Name == "" || len(t.Columns) == 0 {
		return "", errors.New("d1: a table takes a name and a column")
	}
	keys := slices.DeleteFunc(slices.Clone(t.Columns), func(c Column) bool { return c.Key == 0 })
	slices.SortStableFunc(keys, func(a, b Column) int { return a.Key - b.Key })
	var lines []string
	for _, c := range t.Columns {
		line, err := c.definition()
		if err != nil {
			return "", err
		}
		if len(keys) == 1 && c.Key > 0 {
			line += " PRIMARY KEY"
		}
		lines = append(lines, "  "+line)
	}
	if len(keys) > 1 {
		names := make([]string, len(keys))
		for i, c := range keys {
			names[i] = QuoteIdent(c.Name)
		}
		lines = append(lines, "  PRIMARY KEY ("+strings.Join(names, ", ")+")")
	}
	sql := "CREATE TABLE " + QuoteIdent(t.Name) + " (\n" + strings.Join(lines, ",\n") + "\n)"
	switch {
	case t.WithoutRowID && t.Strict:
		sql += " WITHOUT ROWID, STRICT"
	case t.WithoutRowID:
		sql += " WITHOUT ROWID"
	case t.Strict:
		sql += " STRICT"
	}
	return sql, nil
}

// definition is c in a statement that makes it, but for its place in the primary key.
func (c Column) definition() (string, error) {
	if c.Name == "" {
		return "", errors.New("d1: a column takes a name")
	}
	if c.Generated {
		return "", fmt.Errorf("d1: %s is computed, which takes a statement of its own", c.Name)
	}
	s := QuoteIdent(c.Name)
	if c.Type != "" {
		// Words, and a length such as (10, 2), are all that a type is.
		if strings.Trim(strings.ToUpper(c.Type), "ABCDEFGHIJKLMNOPQRSTUVWXYZ_0123456789 ") != "" && !typeWithLength(c.Type) {
			return "", fmt.Errorf("d1: %q is no type of a column", c.Type)
		}
		s += " " + c.Type
	}
	if c.NotNull {
		s += " NOT NULL"
	}
	if c.Default != "" {
		value, err := defaultSQL(c.Default)
		if err != nil {
			return "", err
		}
		s += " DEFAULT " + value
	}
	return s, nil
}

func typeWithLength(typ string) bool {
	name, length, ok := strings.Cut(typ, "(")
	length, closed := strings.CutSuffix(length, ")")
	return ok && closed && strings.Trim(strings.ToUpper(name), "ABCDEFGHIJKLMNOPQRSTUVWXYZ_0123456789 ") == "" && strings.Trim(length, "0123456789, ") == ""
}

// defaultSQL is expression as DEFAULT takes it: a literal bare, and anything else in parentheses.
func defaultSQL(expression string) (string, error) {
	var tokens []token
	depth, enclosed := 0, strings.HasPrefix(expression, "(")
	for at := 0; at < len(expression); {
		t, ok := next(expression, at)
		part := expression[at:t.end]
		at = t.end
		// What stays open takes in the columns after it.
		if !closed(part) {
			return "", fmt.Errorf("d1: %q is no expression", expression)
		}
		if !ok {
			continue
		}
		switch t.word {
		case "(":
			depth++
		case ")":
			depth--
		}
		// What ended the parentheses, or the statement, would write the rest of the schema too.
		if depth < 0 || t.word == ";" {
			return "", fmt.Errorf("d1: %q is no expression", expression)
		}
		tokens = append(tokens, t)
		enclosed = enclosed && (depth > 0 || at == len(expression))
	}
	if depth != 0 || len(tokens) == 0 {
		return "", fmt.Errorf("d1: %q is no expression", expression)
	}
	if enclosed || isNumber(expression) || len(tokens) == 1 && (tokens[0].kind == tokenText || slices.Contains(literalWords, tokens[0].word)) {
		return expression, nil
	}
	return "(" + expression + ")", nil
}

// closed reports whether part, a token or a comment, has the end that its beginning asks for.
func closed(part string) bool {
	switch {
	case strings.HasPrefix(part, "--"):
		return strings.HasSuffix(part, "\n")
	case strings.HasPrefix(part, "/*"):
		return len(part) > 3 && strings.HasSuffix(part, "*/")
	case part[0] == '[':
		return strings.HasSuffix(part, "]")
	case strings.IndexByte("'\"`", part[0]) >= 0:
		// Twice the quote is the quote itself.
		return strings.Count(part, part[:1])%2 == 0
	}
	return true
}

// literalWords are the words that are a value.
var literalWords = []string{"NULL", "TRUE", "FALSE", "CURRENT_TIME", "CURRENT_DATE", "CURRENT_TIMESTAMP"}

// isNumber reports whether s is a number to SQL. ParseFloat takes words and underscores that SQL does not.
func isNumber(s string) bool {
	_, err := strconv.ParseFloat(s, 64)
	return (err == nil || errors.Is(err, strconv.ErrRange)) && strings.Trim(s, "+-.0123456789eE") == ""
}

// alter runs what on table.
func (c *Client) alter(ctx context.Context, accountID, databaseID, table, what string) error {
	_, err := c.Query(ctx, accountID, databaseID, "ALTER TABLE "+QuoteIdent(table)+" "+what)
	return err
}

// RenameTable gives a table another name, which the views, triggers and foreign keys that name it follow.
func (c *Client) RenameTable(ctx context.Context, accountID, databaseID, table, name string) error {
	if name == "" {
		return errors.New("d1: a table takes a name")
	}
	return c.alter(ctx, accountID, databaseID, table, "RENAME TO "+QuoteIdent(name))
}

// AddColumn adds column after the others of table. The rows there are take its Default, which has to be a literal, and which a column that is NotNull has to have. It cannot be in the primary key.
func (c *Client) AddColumn(ctx context.Context, accountID, databaseID, table string, column Column) error {
	definition, err := column.definition()
	if err != nil {
		return err
	}
	if column.Key > 0 {
		definition += " PRIMARY KEY"
	}
	return c.alter(ctx, accountID, databaseID, table, "ADD COLUMN "+definition)
}

// RenameColumn gives a column of table another name, which the indexes, views and triggers that name it follow.
func (c *Client) RenameColumn(ctx context.Context, accountID, databaseID, table, column, name string) error {
	if name == "" {
		return errors.New("d1: a column takes a name")
	}
	return c.alter(ctx, accountID, databaseID, table, "RENAME COLUMN "+QuoteIdent(column)+" TO "+QuoteIdent(name))
}

// DropColumn deletes a column of table and what the rows hold in it. SQLite refuses one that a key, an index or a view needs.
func (c *Client) DropColumn(ctx context.Context, accountID, databaseID, table, column string) error {
	return c.alter(ctx, accountID, databaseID, table, "DROP COLUMN "+QuoteIdent(column))
}

// DropTable deletes the table t and its rows, or the view t.
func (c *Client) DropTable(ctx context.Context, accountID, databaseID string, t Table) error {
	what := "TABLE "
	if t.Kind == KindView {
		what = "VIEW "
	}
	_, err := c.Query(ctx, accountID, databaseID, "DROP "+what+QuoteIdent(t.Name))
	return err
}

// rowid is the place of the column that is the rowid by another name, whose values SQLite makes itself, -1 without one.
func (t Table) rowid() int {
	at := slices.IndexFunc(t.Columns, func(c Column) bool { return c.Key == 1 && strings.EqualFold(c.Type, "INTEGER") })
	if t.WithoutRowID || slices.ContainsFunc(t.Columns, func(c Column) bool { return c.Key > 1 }) {
		return -1
	}
	return at
}
