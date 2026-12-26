package d1

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"
)

// migrationsTable is where wrangler records the migrations it applied, unless its configuration names another table.
const migrationsTable = "d1_migrations"

// createMigrations makes that table as wrangler does.
const createMigrations = "CREATE TABLE IF NOT EXISTS \"" + migrationsTable + "\"(\n\t\tid         INTEGER PRIMARY KEY AUTOINCREMENT,\n\t\tname       TEXT UNIQUE,\n\t\tapplied_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP NOT NULL\n)"

// Migration is one that was applied to a database, by this package or by wrangler.
type Migration struct {
	// ID counts the migrations in the order they were applied.
	ID int64
	// Name is its file's, under the folder of migrations.
	Name    string
	Applied time.Time
}

// Migrations returns the migrations applied to the database, the first one first. It is empty where none ever was.
func (c *Client) Migrations(ctx context.Context, accountID, databaseID string) ([]Migration, error) {
	r, err := c.Query(ctx, accountID, databaseID, "SELECT id, name, applied_at FROM "+QuoteIdent(migrationsTable)+" ORDER BY id")
	if err != nil {
		if strings.Contains(err.Error(), "no such table: "+migrationsTable) {
			return nil, nil
		}
		return nil, err
	}
	var rows []struct {
		ID      int64  `json:"id"`
		Name    string `json:"name"`
		Applied string `json:"applied_at"`
	}
	if err := r.Decode(&rows); err != nil {
		return nil, err
	}
	list := make([]Migration, len(rows))
	for i, row := range rows {
		// SQLite's CURRENT_TIMESTAMP is in UTC.
		at, _ := time.Parse(time.DateTime, row.Applied)
		list[i] = Migration{ID: row.ID, Name: row.Name, Applied: at}
	}
	return list, nil
}

// MigrationFile is a migration to apply.
type MigrationFile struct {
	// Name is what it is recorded by: its path in the folder of migrations, with slashes.
	Name, SQL string
}

// ReadMigrations reads the migrations of a folder in the order wrangler applies them: its .sql files, or where it has none, the migration.sql in each of its folders, as Drizzle writes them.
func ReadMigrations(ctx context.Context, folder fs.FS) ([]MigrationFile, error) {
	entries, err := fs.ReadDir(folder, ".")
	if err != nil {
		return nil, err
	}
	var files []MigrationFile
	read := func(name string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		text, err := fs.ReadFile(folder, name)
		if err == nil {
			files = append(files, MigrationFile{Name: name, SQL: string(text)})
		}
		return err
	}
	for _, e := range entries {
		if name := e.Name(); !e.IsDir() && strings.HasSuffix(name, ".sql") && !strings.HasPrefix(name, ".") {
			if err := read(name); err != nil {
				return nil, err
			}
		}
	}
	if len(files) == 0 {
		for _, e := range entries {
			if name := e.Name(); e.IsDir() && !strings.HasPrefix(name, ".") {
				if err := read(name + "/migration.sql"); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return nil, err
				}
			}
		}
	}
	slices.SortFunc(files, func(a, b MigrationFile) int { return compareMigrations(a.Name, b.Name) })
	return files, nil
}

// compareMigrations orders migrations by the number each starts with, 9 before 10, and those without one after them by name.
func compareMigrations(a, b string) int {
	for {
		as, aRest, aMore := strings.Cut(a, "/")
		bs, bRest, bMore := strings.Cut(b, "/")
		x, numbered := leadingNumber(as)
		y, other := leadingNumber(bs)
		switch {
		case numbered != other:
			if numbered {
				return -1
			}
			return 1
		case len(x) != len(y):
			return cmp.Compare(len(x), len(y))
		}
		if c := cmp.Or(strings.Compare(x, y), strings.Compare(as, bs)); c != 0 || !aMore || !bMore {
			return c
		}
		a, b = aRest, bRest
	}
}

// leadingNumber is the digits name starts with but for zeros in front, a date and time of any length among them, and whether there are any.
func leadingNumber(name string) (string, bool) {
	rest := strings.TrimLeft(name, "0123456789")
	return strings.TrimLeft(name[:len(name)-len(rest)], "0"), rest != name
}

// ApplyMigration runs a migration and records it, in one transaction: when a statement fails, or the migration was applied before, the database stays as it was.
func (c *Client) ApplyMigration(ctx context.Context, accountID, databaseID string, m MigrationFile) error {
	if m.Name == "" {
		return errors.New("d1: a migration without a name")
	}
	statements := []string{createMigrations}
	for _, s := range Split(plainBreaks(strings.TrimPrefix(m.SQL, "\ufeff"))) {
		statements = append(statements, s.Text)
	}
	statements = append(statements, "INSERT INTO "+QuoteIdent(migrationsTable)+" (name) VALUES ('"+strings.ReplaceAll(m.Name, "'", "''")+"')")
	_, err := c.Script(ctx, accountID, databaseID, strings.Join(statements, ";\n"))
	return err
}

// plainBreaks is sql with "\n" for the line breaks Windows writes, but for those in texts and quoted names: D1 parts a trigger's body in the wrong places when it finds them there.
func plainBreaks(sql string) string {
	if !strings.Contains(sql, "\r") {
		return sql
	}
	var b strings.Builder
	for at := 0; at < len(sql); {
		t, ok := next(sql, at)
		part := sql[at:t.end]
		switch at = t.end; {
		case ok:
		case part == "\r" && at < len(sql) && sql[at] == '\n':
			part = ""
		default:
			part = strings.ReplaceAll(part, "\r\n", "\n")
		}
		b.WriteString(part)
	}
	return b.String()
}
