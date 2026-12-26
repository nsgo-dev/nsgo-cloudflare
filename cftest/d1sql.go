package cftest

import (
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// d1Has reports whether word stands in s outside quotes and parentheses, whatever its case.
func d1Has(s, word string) bool {
	i, _ := d1Outside(" "+s+" ", " "+word+" ")
	return i >= 0
}

// d1Group is what stands in the parentheses s starts with, and what follows them.
func d1Group(s string) (inside, rest string, ok bool) {
	if !strings.HasPrefix(s, "(") {
		return "", s, false
	}
	// The end is where nothing but the opening parenthesis is outside.
	depth, quote := 0, byte(0)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth--; depth == 0 {
				return s[1:i], strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", s, false
}

// d1Literal is the value of a literal as SQLite reads it, and false for another expression.
func d1Literal(s string) (any, bool) {
	s = strings.TrimSpace(s)
	upper := strings.ToUpper(s)
	switch {
	case upper == "NULL":
		return nil, true
	case upper == "TRUE", upper == "FALSE":
		return d1Flag(upper == "TRUE"), true
	case upper == "CURRENT_TIMESTAMP":
		return demoTime.UTC().Format(time.DateTime), true
	case len(s) > 1 && s[0] == '\'' && s[len(s)-1] == '\'':
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'"), true
	case strings.HasPrefix(upper, "X'") && strings.HasSuffix(s, "'"):
		b, err := hex.DecodeString(s[2 : len(s)-1])
		return b, err == nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n, true
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

// d1Defined are the words that end a column's type.
var d1Defined = []string{"PRIMARY", "NOT", "NULL", "UNIQUE", "DEFAULT", "REFERENCES", "CHECK", "GENERATED", "AS", "COLLATE", "CONSTRAINT", "AUTOINCREMENT"}

// d1ColumnOf reads a column's definition.
func d1ColumnOf(definition string) d1Column {
	name, rest := d1Name(definition)
	c := d1Column{name: name}
	tail := rest
	var typ []string
	for tail != "" {
		word, after := d1Name(tail)
		if word == "" {
			// The length of a type, as in VARCHAR(50).
			inside, after, ok := d1Group(tail)
			if !ok || len(typ) == 0 {
				break
			}
			typ[len(typ)-1] += "(" + inside + ")"
			tail = after
			continue
		}
		if slices.Contains(d1Defined, strings.ToUpper(word)) {
			break
		}
		typ, tail = append(typ, word), after
	}
	c.typ = strings.Join(typ, " ")
	c.notNull = d1Has(tail, "NOT NULL")
	c.unique = d1Has(tail, "UNIQUE")
	if d1Has(tail, "PRIMARY KEY") {
		c.key = 1
	}
	if i, w := d1Outside(tail, "DEFAULT "); i >= 0 {
		value := strings.TrimSpace(tail[i+len(w):])
		if inside, _, ok := d1Group(value); ok {
			c.fallback = inside
		} else if strings.HasPrefix(value, "'") {
			end := 1
			for end < len(value) && (value[end] != '\'' || strings.HasPrefix(value[end:], "''")) {
				if value[end] == '\'' {
					end++
				}
				end++
			}
			c.fallback = value[:min(end+1, len(value))]
		} else {
			c.fallback, _ = d1Name(value)
		}
	}
	if i, w := d1Outside(tail, "AS "); i >= 0 {
		c.expression, _, c.generated = d1Group(strings.TrimSpace(tail[i+len(w):]))
	}
	return c
}

// create makes a table, or a view of some columns of one.
func (d *d1Database) create(rest string) (any, d1Error) {
	what, rest := d1Name(rest)
	switch strings.ToUpper(what) {
	case "TABLE", "VIEW":
	case "INDEX", "UNIQUE":
		// Nothing here shows an index.
		return d1Answer(nil, nil, 1, 1), ""
	default:
		return nil, "not authorized"
	}
	const unless = "IF NOT EXISTS "
	quiet := len(rest) > len(unless) && strings.EqualFold(rest[:len(unless)], unless)
	if quiet {
		rest = rest[len(unless):]
	}
	named := rest
	name, rest := d1Name(rest)
	if old := d.table(name); old != nil {
		if quiet {
			return d1Answer(nil, nil, 0, 0), ""
		}
		return nil, d1Error(d1Kind(old) + " " + name + " already exists")
	}
	// SQLite keeps the statement without its IF NOT EXISTS.
	t := &d1Table{name: name, sql: "CREATE " + strings.ToUpper(what) + " " + named}
	if strings.EqualFold(what, "VIEW") {
		return d.view(t, rest)
	}
	body, tail, ok := d1Group(rest)
	if !ok {
		return nil, d1Error(fmt.Sprintf("near %q: syntax error", rest))
	}
	t.withoutRowID = d1Has(tail, "WITHOUT ROWID")
	for _, part := range d1Parts(body, ",") {
		first, after := d1Name(part)
		if inside, _, ok := d1Group(strings.TrimSpace(strings.TrimPrefix(strings.ToUpper(after), "KEY"))); ok && strings.EqualFold(first, "PRIMARY") {
			for i, key := range d1Parts(inside, ",") {
				key, _ = d1Name(key)
				at := t.column(key)
				if at < 0 {
					return nil, d1Error("no such column: " + key)
				}
				t.columns[at].key = i + 1
			}
			continue
		}
		if slices.Contains([]string{"UNIQUE", "FOREIGN", "CHECK", "CONSTRAINT"}, strings.ToUpper(first)) {
			continue
		}
		c := d1ColumnOf(part)
		if c.name == "" {
			return nil, d1Error(`near ")": syntax error`)
		}
		if t.column(c.name) >= 0 {
			return nil, d1Error("duplicate column name: " + c.name)
		}
		t.columns = append(t.columns, c)
	}
	d.tables[strings.ToLower(name)] = t
	d.writes++
	return d1Answer(nil, nil, 1, 2), ""
}

// view is a view of some columns of a table, in rows of its own that do not follow the table's.
func (d *d1Database) view(t *d1Table, rest string) (any, d1Error) {
	rest = strings.TrimSpace(rest)
	from, word := d1Outside(rest, " FROM ")
	if from < 0 || len(rest) < 10 || !strings.EqualFold(rest[:10], "AS SELECT ") {
		return nil, "not authorized"
	}
	name, where := d1Name(rest[from+len(word):])
	of := d.table(name)
	if of == nil {
		return nil, d1Error("no such table: " + name)
	}
	where = strings.TrimSpace(where)
	at := d1All(of, where)
	if len(where) > 6 && strings.EqualFold(where[:6], "WHERE ") {
		var err d1Error
		if at, err = of.match("t."+where[6:], &[]any{}); err != "" {
			return nil, err
		}
	}
	var columns []int
	for _, term := range d1Parts(rest[10:from], ",") {
		if term == "*" {
			for i := range of.columns {
				columns = append(columns, i)
			}
			continue
		}
		column, _ := d1Name(term)
		i := of.column(column)
		if i < 0 {
			return nil, d1Error("no such column: " + column)
		}
		columns = append(columns, i)
	}
	t.view = true
	for _, i := range columns {
		t.columns = append(t.columns, d1Column{name: of.columns[i].name, typ: of.columns[i].typ})
	}
	for _, r := range at {
		row := make([]any, len(columns))
		for i, c := range columns {
			row[i] = of.rows[r][c]
		}
		t.rows, t.ids = append(t.rows, row), append(t.ids, int64(len(t.ids)+1))
	}
	d.tables[strings.ToLower(t.name)] = t
	d.writes++
	return d1Answer(nil, nil, 1, 2), ""
}

// d1Names finds name in a statement as an identifier, in quotes or not.
func d1Names(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)"` + regexp.QuoteMeta(strings.ReplaceAll(name, `"`, `""`)) + `"|\b` + regexp.QuoteMeta(name) + `\b`)
}

// alter changes a table's name or its columns.
func (d *d1Database) alter(rest string) (any, d1Error) {
	what, rest := d1Name(rest)
	name, rest := d1Name(rest)
	t := d.table(name)
	verb, rest := d1Name(rest)
	column, rest := d1Name(rest)
	quote := func(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
	// renamed writes another name in the statement of the table and of what stands on it: the views, and for the table's own name the foreign keys.
	renamed := func(old, now string) {
		names, over := d1Names(old), d1Names(t.name)
		for _, o := range d.tables {
			if o == t || (o.view || old == t.name) && over.MatchString(o.sql) {
				o.sql = names.ReplaceAllLiteralString(o.sql, quote(now))
			}
		}
	}
	switch {
	case !strings.EqualFold(what, "TABLE"):
		return nil, d1Error(fmt.Sprintf("near %q: syntax error", what))
	case t == nil:
		return nil, d1Error("no such table: " + name)
	case t.view:
		return nil, d1Error("view " + name + " may not be altered")
	}
	switch verb, second := strings.ToUpper(verb), strings.ToUpper(column); {
	case verb == "RENAME" && second == "TO":
		now, _ := d1Name(rest)
		if d.table(now) != nil {
			return nil, d1Error("there is already another table or index with this name: " + now)
		}
		renamed(t.name, now)
		delete(d.tables, strings.ToLower(t.name))
		t.name = now
		d.tables[strings.ToLower(now)] = t
	case verb == "RENAME" && second == "COLUMN":
		old, rest := d1Name(rest)
		_, rest = d1Name(rest)
		now, _ := d1Name(rest)
		i := t.column(old)
		if i < 0 {
			return nil, d1Error(fmt.Sprintf("no such column: %q", old))
		}
		if at := t.column(now); at >= 0 && at != i {
			return nil, d1Error("error in table " + t.name + " after rename: duplicate column name: " + now)
		}
		renamed(t.columns[i].name, now)
		for _, o := range d.tables {
			if at := o.column(old); o.view && at >= 0 && d1Names(t.name).MatchString(o.sql) {
				o.columns[at].name = now
			}
		}
		t.columns[i].name = now
	case verb == "ADD" && second == "COLUMN":
		c := d1ColumnOf(rest)
		var value any
		literal := false
		if c.fallback != "" {
			value, literal = d1Literal(c.fallback)
		}
		switch {
		case t.column(c.name) >= 0:
			return nil, d1Error("duplicate column name: " + c.name)
		case c.key > 0:
			return nil, "Cannot add a PRIMARY KEY column"
		case c.unique:
			return nil, "Cannot add a UNIQUE column"
		case c.notNull && (c.fallback == "" || literal && value == nil):
			return nil, "Cannot add a NOT NULL column with default value NULL"
		case c.fallback != "" && (!literal || strings.HasPrefix(strings.ToUpper(c.fallback), "CURRENT_")):
			return nil, "Cannot add a column with non-constant default"
		}
		end := strings.LastIndex(t.sql, ")")
		t.sql = strings.TrimRight(t.sql[:end], " \n") + ", " + rest + t.sql[end:]
		t.columns = append(t.columns, c)
		for i := range t.rows {
			t.rows[i] = append(t.rows[i], c.store(value))
		}
	case verb == "DROP" && second == "COLUMN":
		old, _ := d1Name(rest)
		i := t.column(old)
		switch {
		case i < 0:
			return nil, d1Error(fmt.Sprintf("no such column: %q", old))
		case t.columns[i].key > 0:
			return nil, d1Error(fmt.Sprintf("cannot drop PRIMARY KEY column: %q", old))
		case t.columns[i].unique:
			return nil, d1Error(fmt.Sprintf("cannot drop UNIQUE column: %q", old))
		case len(t.columns) == 1:
			return nil, d1Error(fmt.Sprintf("cannot drop column %q: no other columns exist", old))
		}
		for _, o := range d.tables {
			if o.view && d1Names(t.name).MatchString(o.sql) && d1Names(old).MatchString(o.sql) {
				return nil, d1Error("error in view " + o.name + " after drop column: no such column: " + old)
			}
		}
		start := strings.Index(t.sql, "(")
		body, tail, _ := d1Group(t.sql[start:])
		parts := slices.DeleteFunc(d1Parts(body, ","), func(part string) bool { n, _ := d1Name(part); return strings.EqualFold(n, old) })
		t.sql = strings.TrimSpace(t.sql[:start] + "(\n  " + strings.Join(parts, ",\n  ") + "\n) " + tail)
		t.columns = slices.Delete(t.columns, i, i+1)
		for r := range t.rows {
			t.rows[r] = slices.Delete(t.rows[r], i, i+1)
		}
	default:
		return nil, d1Error(fmt.Sprintf("near %q: syntax error", verb))
	}
	d.writes++
	return d1Answer(nil, nil, len(t.rows), 2), ""
}

// insert adds the rows of VALUES, or one of defaults.
func (d *d1Database) insert(t *d1Table, rest string, params []any) (any, d1Error) {
	var into []int
	names, after, some := d1Group(rest)
	for i, c := range t.columns {
		if !some && !c.generated {
			into = append(into, i)
		}
	}
	if some {
		rest = after
		for _, name := range d1Parts(names, ",") {
			name, _ = d1Name(name)
			i := t.column(name)
			switch {
			case i < 0:
				return nil, d1Error("table " + t.name + " has no column named " + name)
			case t.columns[i].generated:
				return nil, d1Error("cannot INSERT into generated column \"" + name + "\"")
			}
			into = append(into, i)
		}
	}
	rest, returning := strings.CutSuffix(rest, " RETURNING 1")
	word, values := d1Name(rest)
	var groups []string
	switch {
	case strings.EqualFold(rest, "DEFAULT VALUES"):
		into, groups = nil, []string{"()"}
	case strings.EqualFold(word, "VALUES"):
		groups = d1Parts(values, ",")
	default:
		return nil, d1Error(fmt.Sprintf("near %q: syntax error", word))
	}
	for _, group := range groups {
		inside, _, _ := d1Group(group)
		var cells []string
		if inside != "" {
			cells = d1Parts(inside, ",")
		}
		if len(cells) != len(into) {
			if some {
				return nil, d1Error(fmt.Sprintf("%d values for %d columns", len(cells), len(into)))
			}
			return nil, d1Error(fmt.Sprintf("table %s has %d columns but %d values were supplied", t.name, len(into), len(cells)))
		}
		row := make([]any, len(t.columns))
		for i, c := range t.columns {
			if c.fallback != "" {
				row[i], _ = d1Literal(c.fallback)
			}
		}
		for i, cell := range cells {
			c := t.columns[into[i]]
			row[into[i]] = c.store(d1Value(cell, &params))
		}
		id, own := int64(1), t.rowid()
		for _, old := range t.ids {
			id = max(id, old+1)
		}
		if own >= 0 {
			if n, ok := row[own].(int64); ok {
				id = n
			} else if row[own] == nil {
				row[own] = id
			} else {
				return nil, "datatype mismatch"
			}
		}
		if err := t.check(row, -1); err != "" {
			return nil, err
		}
		t.rows, t.ids = append(t.rows, row), append(t.ids, id)
	}
	d.writes += len(groups)
	return d1Returning(make([]int, len(groups)), returning), ""
}

// rowid is the column that is the rowid by another name, -1 without one.
func (t *d1Table) rowid() int {
	return slices.IndexFunc(t.columns, func(c d1Column) bool {
		return !t.withoutRowID && c.key == 1 && strings.EqualFold(c.typ, "INTEGER") && !slices.ContainsFunc(t.columns, func(o d1Column) bool { return o.key > 1 })
	})
}

// check computes what of row SQLite computes, and says which constraint it breaks as the row in place at, or as a new one with -1.
func (t *d1Table) check(row []any, at int) d1Error {
	number := func(v any) float64 {
		f, _ := strconv.ParseFloat(fmt.Sprint(v), 64)
		return f
	}
	for i, c := range t.columns {
		if x, y, ok := strings.Cut(c.expression, " * "); ok && t.column(x) >= 0 && t.column(y) >= 0 {
			row[i] = number(row[t.column(x)]) * number(row[t.column(y)])
		}
		if row[i] == nil && (c.notNull || c.key > 0 && t.withoutRowID) {
			return d1Error("NOT NULL constraint failed: " + t.name + "." + c.name)
		}
	}
	taken := func(columns ...int) bool {
		return slices.ContainsFunc(t.rows, func(old []any) bool {
			return (at < 0 || &old[0] != &t.rows[at][0]) && !slices.ContainsFunc(columns, func(c int) bool { return row[c] == nil || d1Compare(old[c], row[c]) != 0 })
		})
	}
	var key []int
	var names []string
	for i, c := range t.columns {
		if c.key > 0 {
			key, names = append(key, i), append(names, t.name+"."+c.name)
		}
		if c.unique && taken(i) {
			return d1Error("UNIQUE constraint failed: " + t.name + "." + c.name)
		}
	}
	if len(key) > 0 && taken(key...) {
		return d1Error("UNIQUE constraint failed: " + strings.Join(names, ", "))
	}
	return ""
}
