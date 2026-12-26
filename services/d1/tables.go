package d1

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// TableKind is what a Table is.
type TableKind string

const (
	KindTable TableKind = "table"
	KindView  TableKind = "view"
	// KindVirtual is a module's table, such as full-text search; KindShadow one such a module keeps its data in.
	KindVirtual TableKind = "virtual"
	KindShadow  TableKind = "shadow"
)

// Table is a table or a view of a database.
type Table struct {
	Name string
	Kind TableKind
	// SQL is the statement that made it.
	SQL string
	// ColumnCount is how many columns it has. Columns are those, once Describe has read them.
	ColumnCount int
	Columns     []Column
	// WithoutRowID and Strict are how the table was made, as SQLite's documentation has them.
	WithoutRowID, Strict bool
}

// Column is a column of a Table.
type Column struct {
	Name string
	// Type is as the table's statement has it, often empty in a view.
	Type string
	// NotNull reports that the column refuses NULL. Default is the expression of a new row's value, empty without one.
	NotNull bool
	Default string
	// Key is the column's place in the primary key, from 1, and 0 outside it.
	Key int
	// Generated is a column SQLite computes, which takes no value.
	Generated bool
}

// QuoteIdent writes name as an identifier in SQL, whatever it holds.
func QuoteIdent(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

// tablesSQL lists the tables and views but for SQLite's and Cloudflare's own.
const tablesSQL = `SELECT name, type, sql FROM sqlite_master WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE '\_cf\_%' ESCAPE '\' ORDER BY name COLLATE NOCASE; PRAGMA table_list`

// Tables returns the database's tables and views, by name, without their columns.
func (c *Client) Tables(ctx context.Context, accountID, databaseID string) ([]Table, error) {
	results, err := c.Script(ctx, accountID, databaseID, tablesSQL)
	if err != nil {
		return nil, err
	}
	if len(results) != 2 {
		return nil, fmt.Errorf("d1: %d answers to 2 statements", len(results))
	}
	type entry struct {
		Schema string `json:"schema"`
		Name   string `json:"name"`
		Type   string `json:"type"`
		SQL    string `json:"sql"`
		NCol   int    `json:"ncol"`
		WR     int    `json:"wr"`
		Strict int    `json:"strict"`
	}
	var made, listed []entry
	if err := errors.Join(results[0].Decode(&made), results[1].Decode(&listed)); err != nil {
		return nil, err
	}
	about := map[string]entry{}
	for _, e := range listed {
		if e.Schema == "main" {
			about[e.Name] = e
		}
	}
	tables := make([]Table, len(made))
	for i, m := range made {
		e := about[m.Name]
		t := Table{Name: m.Name, Kind: TableKind(m.Type), SQL: m.SQL, ColumnCount: e.NCol, WithoutRowID: e.WR != 0, Strict: e.Strict != 0}
		if e.Type != "" {
			t.Kind = TableKind(e.Type)
		}
		tables[i] = t
	}
	return tables, nil
}

// Describe returns t with its Columns.
func (c *Client) Describe(ctx context.Context, accountID, databaseID string, t Table) (Table, error) {
	r, err := c.Query(ctx, accountID, databaseID, "PRAGMA table_xinfo("+QuoteIdent(t.Name)+")")
	if err != nil {
		return Table{}, err
	}
	var info []struct {
		Name    string  `json:"name"`
		Type    string  `json:"type"`
		NotNull int     `json:"notnull"`
		Default *string `json:"dflt_value"`
		Key     int     `json:"pk"`
		Hidden  int     `json:"hidden"`
	}
	if err := r.Decode(&info); err != nil {
		return Table{}, err
	}
	if len(info) == 0 {
		return Table{}, fmt.Errorf("no such table: %s", t.Name)
	}
	t.Columns = nil
	for _, i := range info {
		// 1 is a virtual table's hidden column, 2 and 3 are generated ones.
		if i.Hidden == 1 {
			continue
		}
		col := Column{Name: i.Name, Type: i.Type, NotNull: i.NotNull != 0, Key: i.Key, Generated: i.Hidden > 1}
		if i.Default != nil {
			col.Default = *i.Default
		}
		t.Columns = append(t.Columns, col)
	}
	t.ColumnCount = len(t.Columns)
	return t, nil
}

// maxColumns is how many columns D1 lets a SELECT answer.
const maxColumns = 100

// key are the expressions that name one row of t: its rowid, which is unique and never NULL where a primary key may be neither, or the primary key of a table without one. It is empty where a row has no name, as in a view, whose rows cannot be changed.
func (t Table) key() []string {
	if t.Kind != KindTable {
		return nil
	}
	if t.WithoutRowID {
		var in []Column
		for _, c := range t.Columns {
			if c.Key > 0 {
				in = append(in, c)
			}
		}
		if len(t.Columns)+len(in) > maxColumns {
			return nil
		}
		slices.SortFunc(in, func(a, b Column) int { return a.Key - b.Key })
		var key []string
		for _, c := range in {
			key = append(key, "t."+QuoteIdent(c.Name))
		}
		return key
	}
	if len(t.Columns) >= maxColumns {
		return nil
	}
	// A column called rowid hides the real one, which answers to three names.
	for _, name := range []string{"rowid", "_rowid_", "oid"} {
		if !slices.ContainsFunc(t.Columns, func(c Column) bool { return strings.EqualFold(c.Name, name) }) {
			return []string{"t." + name}
		}
	}
	return nil
}

// Editable reports whether UpdateRow and DeleteRow take rows of t, once Describe has read its columns.
func (t Table) Editable() bool { return len(t.key()) > 0 }

// Row is a row of a Table.
type Row struct {
	// Key names the row to Client.Row, UpdateRow and DeleteRow, and is empty where the table is not Editable.
	Key []Value
	// Values are in the order of the table's Columns.
	Values []Value
}

// RowsOptions are the rows to read.
type RowsOptions struct {
	// Sort is the column to order by, the table's own order when empty.
	Sort       string
	Descending bool
	// Limit is how many rows to read, 100 when 0, after the first Offset.
	Limit, Offset int
	// Where are the conditions a row has to meet, every one of them.
	Where []Condition
}

// shown is how much of a long text or blob Rows reads.
const shown = 1000

// Rows reads a page of t, which Describe returned. Every value comes with its type and all its digits. Where rows have a Key, long texts and blobs are cut, with Value.Whole set, and Row reads them whole.
func (c *Client) Rows(ctx context.Context, accountID, databaseID string, t Table, o RowsOptions) ([]Row, error) {
	sql, params, err := t.rowsSQL(o)
	if err != nil {
		return nil, err
	}
	r, err := c.Query(ctx, accountID, databaseID, sql, params...)
	if err != nil {
		return nil, err
	}
	return t.rowsOf(r)
}

// rowsSQL selects each value as the literal SQL would write it with: D1 sends JSON, which does not tell 1 from 1.0 and whose large integers it rounds, and a key rounded so would name another row. The alias t keeps an identifier in double quotes from being read as a text where no such column exists.
func (t Table) rowsSQL(o RowsOptions) (string, []any, error) {
	where, params, err := t.filterSQL(o.Where)
	if err != nil {
		return "", nil, err
	}
	key := t.key()
	var terms []string
	for _, k := range key {
		terms = append(terms, "quote("+k+")")
	}
	for _, c := range t.Columns {
		name := "t." + QuoteIdent(c.Name)
		if len(key) == 0 {
			terms = append(terms, "quote("+name+")")
			continue
		}
		terms = append(terms, fmt.Sprintf("CASE WHEN length(%[1]s) > %[2]d THEN length(%[1]s) || ':' || quote(substr(%[1]s, 1, %[2]d)) ELSE quote(%[1]s) END", name, shown))
	}
	b := "SELECT " + strings.Join(terms, ", ") + " FROM " + QuoteIdent(t.Name) + " AS t" + where
	order := key
	if o.Sort != "" {
		by := "t." + QuoteIdent(o.Sort)
		if o.Descending {
			by += " DESC"
		}
		// The key after it keeps rows of one value in one order from page to page.
		order = append([]string{by}, key...)
	}
	if len(order) > 0 {
		b += " ORDER BY " + strings.Join(order, ", ")
	}
	limit := o.Limit
	if limit <= 0 {
		limit = 100
	}
	return b + " LIMIT " + strconv.Itoa(limit) + " OFFSET " + strconv.Itoa(max(o.Offset, 0)), params, nil
}

func (t Table) rowsOf(r Result) ([]Row, error) {
	keys := len(t.key())
	rows := make([]Row, len(r.Rows))
	for i, cells := range r.Rows {
		if len(cells) != keys+len(t.Columns) {
			return nil, fmt.Errorf("d1: a row of %d values for %d columns", len(cells), keys+len(t.Columns))
		}
		values := make([]Value, len(cells))
		for j, cell := range cells {
			v, err := parseLiteral(cell.Text)
			if err != nil {
				return nil, err
			}
			values[j] = v
		}
		rows[i] = Row{Key: values[:keys:keys], Values: values[keys:]}
	}
	return rows, nil
}

// parseLiteral reads what SQLite's quote() writes, after its whole length and a colon when it was cut.
func parseLiteral(s string) (Value, error) {
	whole := 0
	if at := strings.IndexByte(s, ':'); at > 0 {
		if n, err := strconv.Atoi(s[:at]); err == nil {
			whole, s = n, s[at+1:]
		}
	}
	switch {
	case s == "NULL":
		return Value{}, nil
	case len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'':
		return Value{Kind: Text, Text: strings.ReplaceAll(s[1:len(s)-1], "''", "'"), Whole: whole}, nil
	case len(s) >= 3 && s[0] == 'X' && s[1] == '\'' && s[len(s)-1] == '\'':
		b, err := hex.DecodeString(s[2 : len(s)-1])
		return Value{Kind: Blob, Bytes: b, Whole: whole}, err
	}
	if _, err := strconv.ParseInt(s, 10, 64); err == nil {
		return Value{Kind: Integer, Text: s}, nil
	}
	f, err := strconv.ParseFloat(s, 64)
	switch {
	case errors.Is(err, strconv.ErrRange):
		// quote() writes infinity as 9.0e+999.
		return Value{Kind: Real, Text: s}, nil
	case err != nil:
		return Value{}, fmt.Errorf("d1: %.40q is no value", s)
	}
	return Value{Kind: Real, Text: realText(f)}, nil
}

// realText is the shortest text that reads back as f, always with a sign that it is not an integer: quote() writes 0.1+0.2 with 20 digits.
func realText(f float64) string {
	form := byte('f')
	if a := math.Abs(f); a != 0 && (a < 1e-6 || a >= 1e21) {
		form = 'e'
	}
	s := strconv.FormatFloat(f, form, -1, 64)
	if !strings.ContainsAny(s, ".e") {
		s += ".0"
	}
	return s
}

// bind writes v in a statement as itself, not as what the text of a parameter would become.
func (v Value) bind(params []any) (string, []any) {
	switch v.Kind {
	case Integer:
		return "CAST(? AS INTEGER)", append(params, v.Text)
	case Real:
		return "CAST(? AS REAL)", append(params, v.Text)
	case Text:
		return "?", append(params, v.Text)
	case Blob:
		return "X'" + hex.EncodeToString(v.Bytes) + "'", params
	}
	return "NULL", params
}

// ErrRowGone is returned for a row that is no longer there, or no longer as it was read.
var ErrRowGone = errors.New("the row was changed or deleted since it was read")

// where names the row of key.
func (t Table) where(key []Value, params []any) (string, []any, error) {
	names := t.key()
	if len(names) == 0 || len(key) != len(names) || slices.ContainsFunc(key, func(v Value) bool { return v.IsNull() || v.Whole > 0 }) {
		return "", nil, fmt.Errorf("a row of %s has no key to find it by", t.Name)
	}
	terms := make([]string, len(key))
	for i, v := range key {
		var term string
		term, params = v.bind(params)
		terms[i] = names[i] + " = " + term
	}
	return " WHERE " + strings.Join(terms, " AND "), params, nil
}

// Row reads the row of key again, with every value whole.
func (c *Client) Row(ctx context.Context, accountID, databaseID string, t Table, key []Value) (Row, error) {
	where, params, err := t.where(key, nil)
	if err != nil {
		return Row{}, err
	}
	var terms []string
	for _, k := range t.key() {
		terms = append(terms, "quote("+k+")")
	}
	for _, col := range t.Columns {
		terms = append(terms, "quote(t."+QuoteIdent(col.Name)+")")
	}
	r, err := c.Query(ctx, accountID, databaseID, "SELECT "+strings.Join(terms, ", ")+" FROM "+QuoteIdent(t.Name)+" AS t"+where, params...)
	if err != nil {
		return Row{}, err
	}
	rows, err := t.rowsOf(r)
	if err != nil {
		return Row{}, err
	}
	if len(rows) == 0 {
		return Row{}, ErrRowGone
	}
	return rows[0], nil
}

// UpdateRow sets the columns that changes names in the row old, which Rows or Row returned. It returns ErrRowGone, having changed nothing, when the row or one of those columns is no longer as old has it.
func (c *Client) UpdateRow(ctx context.Context, accountID, databaseID string, t Table, old Row, changes map[string]Value) error {
	if len(changes) == 0 {
		return nil
	}
	if len(old.Values) != len(t.Columns) {
		return fmt.Errorf("d1: a row of %d values for %d columns", len(old.Values), len(t.Columns))
	}
	var params []any
	var set []string
	var changed []int
	for i, col := range t.Columns {
		v, ok := changes[col.Name]
		if !ok {
			continue
		}
		if col.Generated {
			return fmt.Errorf("%s is computed and takes no value", col.Name)
		}
		if v.Whole > 0 || old.Values[i].Whole > 0 {
			return fmt.Errorf("%s was not read whole", col.Name)
		}
		var term string
		term, params = v.bind(params)
		set, changed = append(set, QuoteIdent(col.Name)+" = "+term), append(changed, i)
	}
	if len(set) != len(changes) {
		return fmt.Errorf("%s does not have every column to change", t.Name)
	}
	where, params, err := t.where(old.Key, params)
	if err != nil {
		return err
	}
	for _, i := range changed {
		var term string
		term, params = old.Values[i].bind(params)
		where += " AND t." + QuoteIdent(t.Columns[i].Name) + " IS " + term
	}
	return c.one(ctx, accountID, databaseID, "UPDATE "+QuoteIdent(t.Name)+" AS t SET "+strings.Join(set, ", ")+where, params)
}

// DeleteRow deletes the row of key.
func (c *Client) DeleteRow(ctx context.Context, accountID, databaseID string, t Table, key []Value) error {
	where, params, err := t.where(key, nil)
	if err != nil {
		return err
	}
	return c.one(ctx, accountID, databaseID, "DELETE FROM "+QuoteIdent(t.Name)+" AS t"+where, params)
}

// one runs a statement that changes one row. RETURNING answers the rows it matched; the count of changes takes in what triggers did.
func (c *Client) one(ctx context.Context, accountID, databaseID, sql string, params []any) error {
	r, err := c.Query(ctx, accountID, databaseID, sql+" RETURNING 1", params...)
	if err != nil {
		return err
	}
	if len(r.Rows) == 0 {
		return ErrRowGone
	}
	return nil
}

// affinity is the type SQLite prefers for a column's values, by its rules over the declared type's name.
type affinity uint8

const (
	affinityNone affinity = iota
	affinityText
	affinityNumber
)

func (t Table) affinity(c Column) affinity {
	typ := strings.ToUpper(c.Type)
	switch {
	case typ == "", t.Strict && typ == "ANY":
		return affinityNone
	case strings.Contains(typ, "INT"):
		return affinityNumber
	case strings.Contains(typ, "CHAR"), strings.Contains(typ, "CLOB"), strings.Contains(typ, "TEXT"):
		return affinityText
	case strings.Contains(typ, "BLOB"):
		return affinityNone
	}
	return affinityNumber
}

// Parse is the value that text typed into column c stands for, where was held before. A column of a declared type converts a text itself, as SQLite does; one without keeps a number a number.
func (t Table) Parse(c Column, was Value, text string) Value {
	if t.affinity(c) == affinityNone && (was.Kind == Integer || was.Kind == Real) {
		if _, err := strconv.ParseInt(text, 10, 64); err == nil && was.Kind == Integer {
			return Value{Kind: Integer, Text: text}
		}
		// ParseFloat takes words and underscores that SQL does not.
		if _, err := strconv.ParseFloat(text, 64); err == nil && strings.Trim(text, "+-.0123456789eE") == "" {
			return Value{Kind: Real, Text: text}
		}
	}
	return Value{Kind: Text, Text: text}
}
