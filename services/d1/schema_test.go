package d1

import (
	"strings"
	"testing"
)

func TestCreateSQL(t *testing.T) {
	for _, x := range []struct {
		table Table
		want  string
	}{
		{Table{Name: "notes", Columns: []Column{{Name: "id", Type: "INTEGER", Key: 1}, {Name: "body", Type: "TEXT", NotNull: true}, {Name: "state", Type: "TEXT", NotNull: true, Default: "'draft'"}, {Name: "made", Type: "INTEGER", Default: "unixepoch()"}}},
			"CREATE TABLE \"notes\" (\n  \"id\" INTEGER PRIMARY KEY,\n  \"body\" TEXT NOT NULL,\n  \"state\" TEXT NOT NULL DEFAULT 'draft',\n  \"made\" INTEGER DEFAULT (unixepoch())\n)"},
		{Table{Name: `a"b`, Strict: true, WithoutRowID: true, Columns: []Column{{Name: "x y", Type: "TEXT", NotNull: true, Key: 2}, {Name: "n", Type: "INTEGER", NotNull: true, Key: 1}}},
			"CREATE TABLE \"a\"\"b\" (\n  \"x y\" TEXT NOT NULL,\n  \"n\" INTEGER NOT NULL,\n  PRIMARY KEY (\"n\", \"x y\")\n) WITHOUT ROWID, STRICT"},
		{Table{Name: "t", Columns: []Column{{Name: "price", Type: "DECIMAL(10, 2)"}, {Name: "any"}}}, "CREATE TABLE \"t\" (\n  \"price\" DECIMAL(10, 2),\n  \"any\"\n)"},
	} {
		if got, err := x.table.createSQL(); err != nil || got != x.want {
			t.Errorf("createSQL = %s, %v, want %s", got, err, x.want)
		}
	}
	for _, bad := range []Table{
		{Columns: []Column{{Name: "id"}}}, {Name: "t"}, {Name: "t", Columns: []Column{{}}}, {Name: "t", Columns: []Column{{Name: "x", Generated: true}}},
		{Name: "t", Columns: []Column{{Name: "x", Type: "TEXT, y TEXT"}}}, {Name: "t", Columns: []Column{{Name: "x", Type: "TEXT); DROP TABLE users; --"}}},
		{Name: "t", Columns: []Column{{Name: "x", Default: "1); DROP TABLE users; --"}}}, {Name: "t", Columns: []Column{{Name: "x", Default: "(1"}}}, {Name: "t", Columns: []Column{{Name: "x", Default: "-- none"}}},
		// Two of the first would be one text that holds the second column.
		{Name: "t", Columns: []Column{{Name: "x", Default: "'''"}, {Name: "y", Default: "'''"}}}, {Name: "t", Columns: []Column{{Name: "x", Default: "1 /*"}}}, {Name: "t", Columns: []Column{{Name: "x", Default: "1 -- one"}}}, {Name: "t", Columns: []Column{{Name: "x", Default: "[y"}}},
	} {
		if sql, err := bad.createSQL(); err == nil {
			t.Errorf("%+v makes %s", bad, sql)
		}
	}
}

func TestDefault(t *testing.T) {
	for _, x := range []struct{ typ, typed, want string }{
		{"TEXT", "", ""}, {"TEXT", " free ", "'free'"}, {"TEXT", "it's", "'it''s'"}, {"TEXT", "007", "'007'"}, {"TEXT", "null", "NULL"}, {"TEXT", "'NULL'", "'NULL'"}, {"TEXT", "true", "'true'"},
		{"TEXT", "current_timestamp", "CURRENT_TIMESTAMP"}, {"TEXT", "(lower('A'))", "(lower('A'))"}, {"TEXT", "a) b", "'a) b'"},
		{"TEXT", "'it's'", "'''it''s'''"}, {"TEXT", "'''", "''''''''"}, {"TEXT", "(a) b)", "'(a) b)'"}, {"INTEGER", "(1 /* one */)", "(1 /* one */)"},
		{"INTEGER", "-5", "-5"}, {"INTEGER", "true", "TRUE"}, {"REAL", "1.5e3", "1.5e3"}, {"NUMERIC", "NaN", "'NaN'"}, {"INTEGER", "(1) + (2)", "((1) + (2))"}, {"TEXT", "'a' || 'b'", "('a' || 'b')"},
	} {
		got := defaultFor(x.typ, x.typed)
		if got != "" {
			var err error
			if got, err = defaultSQL(got); err != nil {
				t.Errorf("%s DEFAULT %q: %v", x.typ, x.typed, err)
				continue
			}
		}
		if got != x.want {
			t.Errorf("%s DEFAULT %q becomes %s, want %s", x.typ, x.typed, got, x.want)
		}
	}
	if got := defaultFor("TEXT", "x'); DROP TABLE users; --"); strings.Count(got, "'") != 4 {
		t.Errorf("a text leaves its quotes: %s", got)
	}
}
