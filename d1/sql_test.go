package d1

import (
	"slices"
	"testing"
)

func TestSplit(t *testing.T) {
	trigger := "CREATE TRIGGER log AFTER UPDATE ON users BEGIN\n  UPDATE users SET n = CASE WHEN n > 1 THEN 1 ELSE 0 END;\n  DELETE FROM old;\nEND"
	for _, c := range []struct {
		sql  string
		want []string
	}{
		{"", nil},
		{" ;; -- nothing\n; /* at ; all */ ", nil},
		{"SELECT 1", []string{"SELECT 1"}},
		{"SELECT ';' ; SELECT \";\";SELECT [;], `;`", []string{"SELECT ';'", "SELECT \";\"", "SELECT [;], `;`"}},
		{"SELECT 'it''s; fine'; -- one; two\nSELECT 2 /* ; */ + 1;", []string{"SELECT 'it''s; fine'", "SELECT 2 /* ; */ + 1"}},
		{trigger + "; SELECT 1", []string{trigger, "SELECT 1"}},
		{"CREATE TABLE trigger_log (begin TEXT); SELECT 1", []string{"CREATE TABLE trigger_log (begin TEXT)", "SELECT 1"}},
		{"SELECT 'open; SELECT 1", []string{"SELECT 'open; SELECT 1"}},
		{"/* open ; SELECT 1", nil},
		{"SELECT 1 - 2", []string{"SELECT 1 - 2"}},
		{"SELECT '名; 前' AS 名前; SELECT 2", []string{"SELECT '名; 前' AS 名前", "SELECT 2"}},
	} {
		var got []string
		for _, s := range Split(c.sql) {
			got = append(got, s.Text)
			if c.sql[s.Start:s.Start+len(s.Text)] != s.Text {
				t.Errorf("Split(%q): %q does not start at %d", c.sql, s.Text, s.Start)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("Split(%q) = %q, want %q", c.sql, got, c.want)
		}
	}
}

func TestRisk(t *testing.T) {
	for sql, want := range map[string]Risk{
		"SELECT * FROM users":                                              RiskNone,
		"INSERT INTO users (name) VALUES ('DROP TABLE x')":                 RiskNone,
		"DELETE FROM users":                                                RiskAllRows,
		"delete from users -- WHERE id = 1":                                RiskAllRows,
		"DELETE FROM users /* WHERE id = 1 */":                             RiskAllRows,
		"DELETE FROM \"WHERE\"":                                            RiskAllRows,
		"DELETE FROM users WHERE id = 1":                                   RiskNone,
		"DELETE FROM users WHERE \"id\" = 1":                               RiskNone,
		"DELETE FROM users WHERE 1":                                        RiskAllRows,
		"DELETE FROM users WHERE 1=1 RETURNING id":                         RiskAllRows,
		"DELETE FROM users WHERE true":                                     RiskAllRows,
		"UPDATE users SET plan = 'free' ":                                  RiskAllRows,
		"UPDATE users SET note = 'WHERE'":                                  RiskAllRows,
		"UPDATE users SET n = (SELECT 1 FROM t WHERE id = 1)":              RiskAllRows,
		"UPDATE users SET n = 1 WHERE id IN (SELECT 1)":                    RiskNone,
		"WITH old AS (SELECT id FROM users WHERE n = 1) DELETE FROM users": RiskAllRows,
		"WITH old AS (SELECT id FROM users) DELETE FROM users WHERE id IN (SELECT id FROM old)": RiskNone,
		"WITH a AS (SELECT 1) SELECT * FROM a":                                                  RiskNone,
		"/* now */ DROP TABLE users":                                                            RiskDrop,
		"DROP INDEX by_name":                                                                    RiskDrop,
		"TRUNCATE TABLE users":                                                                  RiskDrop,
		"ALTER TABLE users DROP COLUMN plan":                                                    RiskDrop,
		"ALTER TABLE users ADD COLUMN \"DROP\" TEXT":                                            RiskNone,
		"EXPLAIN QUERY PLAN DELETE FROM users":                                                  RiskNone,
		"EXPLAIN DROP TABLE users":                                                              RiskNone,
		"CREATE TRIGGER t AFTER INSERT ON a BEGIN DELETE FROM b; END":                           RiskNone,
		"REPLACE INTO users VALUES (1)":                                                         RiskNone,
	} {
		s := Split(sql)
		if len(s) != 1 {
			t.Errorf("Split(%q) = %d statements", sql, len(s))
			continue
		}
		if s[0].Risk != want {
			t.Errorf("%q risks %d, want %d", sql, s[0].Risk, want)
		}
	}
}

func FuzzSplit(f *testing.F) {
	f.Add("SELECT 'a;b' ; CREATE TRIGGER t BEGIN SELECT 1; END; [")
	f.Add("WITH ; DELETE WHERE")
	f.Add("CREATE TRIGGER BEGIN")
	f.Fuzz(func(t *testing.T, sql string) {
		for _, s := range Split(sql) {
			if sql[s.Start:s.Start+len(s.Text)] != s.Text {
				t.Fatalf("%q is not at %d of %q", s.Text, s.Start, sql)
			}
		}
	})
}

func TestLiterals(t *testing.T) {
	for in, want := range map[string]Value{
		"NULL":                       {},
		"42":                         {Kind: Integer, Text: "42"},
		"-9223372036854775808":       {Kind: Integer, Text: "-9223372036854775808"},
		"1.0":                        {Kind: Real, Text: "1.0"},
		"3.00000000000000044409e-01": {Kind: Real, Text: "0.30000000000000004"},
		"1.0e+16":                    {Kind: Real, Text: "10000000000000000.0"},
		"1.0e-09":                    {Kind: Real, Text: "1e-09"},
		"9.0e+999":                   {Kind: Real, Text: "9.0e+999"},
		"'it''s'":                    {Kind: Text, Text: "it's"},
		"'NULL'":                     {Kind: Text, Text: "NULL"},
		"'12:30'":                    {Kind: Text, Text: "12:30"},
		"''":                         {Kind: Text},
		"X'00FF'":                    {Kind: Blob, Bytes: []byte{0, 0xff}},
		"4000:'abc'":                 {Kind: Text, Text: "abc", Whole: 4000},
	} {
		got, err := parseLiteral(in)
		if err != nil || got.Kind != want.Kind || got.Text != want.Text || got.Whole != want.Whole || !slices.Equal(got.Bytes, want.Bytes) {
			t.Errorf("parseLiteral(%q) = %+v, %v, want %+v", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "nope", "'"} {
		if v, err := parseLiteral(bad); err == nil {
			t.Errorf("parseLiteral(%q) = %+v", bad, v)
		}
	}
}

func TestKeyOfHostileTables(t *testing.T) {
	named := func(names ...string) (cols []Column) {
		for i, n := range names {
			cols = append(cols, Column{Name: n, Key: i + 1})
		}
		return cols
	}
	for _, c := range []struct {
		table Table
		want  []string
	}{
		{Table{Kind: KindTable, Columns: named("id")}, []string{"t.rowid"}},
		{Table{Kind: KindTable, Columns: named("RowID")}, []string{"t._rowid_"}},
		{Table{Kind: KindTable, Columns: named("rowid", "_rowid_", "OID")}, nil},
		{Table{Kind: KindTable, WithoutRowID: true, Columns: named(`a"b`, "c")}, []string{`t."a""b"`, `t."c"`}},
		{Table{Kind: KindView, Columns: named("id")}, nil},
		{Table{Kind: KindVirtual, Columns: named("id")}, nil},
	} {
		if got := c.table.key(); !slices.Equal(got, c.want) {
			t.Errorf("key of %+v = %q, want %q", c.table, got, c.want)
		}
	}
}

func TestParse(t *testing.T) {
	for _, c := range []struct {
		typ, text string
		was       Value
		want      Kind
	}{
		{"INTEGER", "42", Value{Kind: Integer, Text: "1"}, Text},
		{"", "42", Value{Kind: Integer, Text: "1"}, Integer},
		{"", "4.5", Value{Kind: Integer, Text: "1"}, Real},
		{"", "42", Value{Kind: Text, Text: "1"}, Text},
		{"BLOB", "inf", Value{Kind: Real, Text: "1.0"}, Text},
		{"TEXT", "42", Value{Kind: Text}, Text},
	} {
		if got := (Table{}).Parse(Column{Type: c.typ}, c.was, c.text); got.Kind != c.want || got.Text != c.text {
			t.Errorf("Parse(%q) into %q = %+v, want kind %d", c.text, c.typ, got, c.want)
		}
	}
}

func TestHighlight(t *testing.T) {
	lines := []string{"SELECT 'a", "b' -- x", "/* y", "z */ FROM \"FROM\" WHERE n = 12", ""}
	got := highlight{}.Highlight(lines, 0, len(lines))
	want := [][]string{{"keyword SELECT", "string 'a"}, {"string b'", "comment -- x"}, {"comment /* y"}, {"comment z */", "keyword FROM", "keyword WHERE", "number 12"}, nil}
	for i, tokens := range got {
		var words []string
		for _, tk := range tokens {
			words = append(words, tk.Kind+" "+lines[i][tk.Start:tk.End])
		}
		if !slices.Equal(words, want[i]) {
			t.Errorf("line %d is %q, want %q", i, words, want[i])
		}
	}
	if tail := (highlight{}).Highlight(lines, 3, 4); len(tail) != 1 || len(tail[0]) != 4 {
		t.Errorf("line 3 alone is %v", tail)
	}
}
