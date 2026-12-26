package d1_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
)

func TestMigrations(t *testing.T) {
	s := cftest.Demo()
	c, ctx := d1.NewClient(s.Session()), t.Context()
	list, err := c.Migrations(ctx, account, prod)
	if err != nil || len(list) != 2 || list[0].Name != "0001_init.sql" || !list[1].Applied.Equal(time.Date(2026, 6, 18, 14, 2, 11, 0, time.UTC)) {
		t.Fatalf("Migrations = %+v, %v", list, err)
	}
	if list, err := c.Migrations(ctx, account, scratch); err != nil || len(list) != 0 {
		t.Fatalf("Migrations of a database without any = %+v, %v", list, err)
	}
	if tables, _ := c.Tables(ctx, account, scratch); len(tables) != 0 {
		t.Fatalf("reading the migrations made %+v", tables)
	}

	// The last statement has no semicolon, and the file begins as Windows writes one.
	first := d1.MigrationFile{Name: "0001_it's.sql", SQL: "\ufeff-- Migration number: 0001\r\nCREATE TABLE notes (id INTEGER PRIMARY KEY, text TEXT);\r\nINSERT INTO notes VALUES (1, 'a;\r\nb')"}
	if err := c.ApplyMigration(ctx, account, scratch, first); err != nil {
		t.Fatal(err)
	}
	notes := table(t, c, scratch, "notes")
	if rows, err := c.Rows(ctx, account, scratch, notes, d1.RowsOptions{}); err != nil || rows[0].Values[1].Text != "a;\r\nb" {
		t.Fatalf("Rows = %+v, %v", rows, err)
	}
	// One that fails leaves nothing, and one that is empty is recorded, as wrangler does.
	if err := c.ApplyMigration(ctx, account, scratch, d1.MigrationFile{Name: "0002_bad.sql", SQL: "CREATE TABLE half (id INTEGER); INSERT INTO none VALUES (1);"}); err == nil || !strings.Contains(err.Error(), "no such table: none") {
		t.Fatalf("a wrong migration: %v", err)
	}
	if err := c.ApplyMigration(ctx, account, scratch, d1.MigrationFile{Name: "0003_empty.sql", SQL: "-- Migration number: 0003\n"}); err != nil {
		t.Fatal(err)
	}
	if err := c.ApplyMigration(ctx, account, scratch, first); err == nil {
		t.Fatal("a migration is applied twice")
	}
	list, err = c.Migrations(ctx, account, scratch)
	if err != nil || len(list) != 2 || list[0].Name != "0001_it's.sql" || list[1].Name != "0003_empty.sql" {
		t.Fatalf("Migrations = %+v, %v", list, err)
	}
	if tables, _ := c.Tables(ctx, account, scratch); slices.ContainsFunc(tables, func(x d1.Table) bool { return x.Name == "half" }) {
		t.Fatalf("a failed migration left %+v", tables)
	}
}

// TestMigrationTrigger sends a trigger's body with plain line breaks, and the texts in it as they are.
func TestMigrationTrigger(t *testing.T) {
	s := cftest.Demo()
	sent := ""
	s.Handle("POST /accounts/{account}/d1/database/{db}/raw", func(r *cftest.Request) cftest.Response {
		var in struct{ SQL string }
		r.Decode(&in)
		sent = in.SQL
		return cftest.Result([]any{})
	})
	if err := d1.NewClient(s.Session()).ApplyMigration(t.Context(), account, scratch, d1.MigrationFile{Name: "1.sql", SQL: "CREATE TRIGGER t AFTER INSERT ON a\r\nBEGIN\r\n  UPDATE a SET b = 'x\r\ny'; -- why\r\nEND;\r\n"}); err != nil {
		t.Fatal(err)
	}
	want := "CREATE TRIGGER t AFTER INSERT ON a\nBEGIN\n  UPDATE a SET b = 'x\r\ny'; -- why\nEND;\nINSERT INTO \"d1_migrations\" (name) VALUES ('1.sql')"
	if !strings.HasPrefix(sent, `CREATE TABLE IF NOT EXISTS "d1_migrations"(`) || !strings.HasSuffix(sent, want) {
		t.Fatalf("sent %q", sent)
	}
}

func TestReadMigrations(t *testing.T) {
	names := func(folder fstest.MapFS) string {
		t.Helper()
		files, err := d1.ReadMigrations(t.Context(), folder)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, f := range files {
			names = append(names, f.Name)
			if f.SQL != "SELECT 1;" {
				t.Errorf("%s holds %q", f.Name, f.SQL)
			}
		}
		return strings.Join(names, " ")
	}
	sql := &fstest.MapFile{Data: []byte("SELECT 1;")}
	if got := names(fstest.MapFS{"10_c.sql": sql, "0009_b.sql": sql, "1_a.sql": sql, "01_b.sql": sql, "20260102030405_z.sql": sql, "seed.sql": sql, "add.sql": sql, ".9_x.sql": sql, "readme.md": sql, "0000_old/migration.sql": sql}); got != "01_b.sql 1_a.sql 0009_b.sql 10_c.sql 20260102030405_z.sql add.sql seed.sql" {
		t.Errorf("read %s", got)
	}
	if got := names(fstest.MapFS{"0010_b/migration.sql": sql, "0002_a/migration.sql": sql, "0002_a/snapshot.json": sql, "meta/journal.json": sql}); got != "0002_a/migration.sql 0010_b/migration.sql" {
		t.Errorf("read %s", got)
	}
	if got := names(fstest.MapFS{"readme.md": sql}); got != "" {
		t.Errorf("read %s", got)
	}
}

// folder is a folder of the SQL files given by name and text.
func folder(t *testing.T, files ...string) core.Directory {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < len(files); i += 2 {
		if err := os.WriteFile(filepath.Join(dir, files[i]), []byte(files[i+1]), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return core.Directory{Name: "migrations", Path: dir}
}

// demoMigrations are those of acme-prod's folder: two it has and two it does not.
func demoMigrations(t *testing.T) core.Directory {
	return folder(t, "0001_init.sql", "SELECT 1;", "0002_events.sql", "SELECT 1;", "0003_notes.sql", "CREATE TABLE notes (id INTEGER PRIMARY KEY, text TEXT);", "0004_items.sql", "DROP TABLE order_items;")
}

// openMigrations goes to the migrations of a database.
func openMigrations(t *testing.T, app *nsgotest.App, db string) {
	t.Helper()
	settingsOf(t, app, db)
	app.WaitFor("id:migrations", wait)
	app.Press("id:migrations")
	app.WaitFor("id:apply-migrations", wait)
}

func TestMigrationsView(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	dir := demoMigrations(t)
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{dir} }
	openMigrations(t, app, "acme-prod")
	app.WaitFor("id:migration-0002_events.sql", wait)
	app.Press("id:apply-migrations")
	app.WaitFor("text:Apply 2 migrations to acme-prod", wait)
	app.WaitFor("text:Removes for good: DROP TABLE order_items", wait)
	if app.Exists("id:migrations-form >> text:0002_events.sql") {
		t.Fatal("a migration that was applied is applied again")
	}
	app.Press("id:migrations-form-submit")
	app.WaitFor("id:migration-0004_items.sql", wait)
	app.WaitForGone("id:migrations-form", wait)
	app.Press("id:apply-migrations")
	app.WaitFor("text:All 4 migrations are applied already", wait)
	app.Press("label:Back")
	app.WaitFor("text:Before the last migrations", wait)
	app.WaitFor("text:4 applied", wait)
	app.Press("id:tab-tables")
	app.WaitFor("id:table-notes", wait)
	app.WaitForGone("id:table-order_items", wait)
}

// TestMigrationsViewFails stops at the migration D1 refuses, keeps those before it, and goes on from there once it is put right.
func TestMigrationsViewFails(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 360, core.Environment{Locale: "zh-Hans"})
	dir := folder(t, "1_a.sql", "CREATE TABLE a (id INTEGER);", "2_b.sql", "INSERT INTO b VALUES (1);", "3_c.sql", "CREATE TABLE c (id INTEGER);")
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{dir} }
	openMigrations(t, app, "scratch")
	app.WaitFor("id:no-migrations", wait)
	app.Press("id:apply-migrations")
	app.WaitFor("id:migrations-form", wait)
	app.WaitFor("id:migration-state-1_a.sql >> label:未应用", wait)
	app.Press("id:migrations-form-submit")
	app.WaitFor("id:migrations-form-error", wait)
	for name, state := range map[string]string{"1_a.sql": "已应用", "2_b.sql": "失败", "3_c.sql": "未应用"} {
		app.WaitFor("id:migration-state-"+name+" >> label:"+state, wait)
	}
	c := d1.NewClient(s.Session())
	if _, err := c.Query(t.Context(), account, scratch, "CREATE TABLE b (id INTEGER)"); err != nil {
		t.Fatal(err)
	}
	app.Press("id:migrations-form-submit")
	app.WaitForGone("id:migrations-form", wait)
	list, err := c.Migrations(t.Context(), account, scratch)
	if err != nil || len(list) != 3 {
		t.Fatalf("Migrations = %+v, %v", list, err)
	}
	dir = folder(t, "readme.md", "Nothing here")
	app.Press("id:apply-migrations")
	app.WaitFor("text:/没有 .sql 文件/", wait)
}

// TestMigrationLosesAnswer applies a migration once although its answer was lost.
func TestMigrationLosesAnswer(t *testing.T) {
	s := cftest.Demo()
	l := &lost{next: s, suffix: "/none"}
	app := start(t, l.session(), 900, core.Environment{})
	dir := folder(t, "1_a.sql", "CREATE TABLE a (id INTEGER);")
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{dir} }
	openMigrations(t, app, "scratch")
	app.Press("id:apply-migrations")
	app.WaitFor("id:migrations-form", wait)
	l.suffix = "/raw"
	l.only = "CREATE TABLE IF NOT EXISTS"
	app.Press("id:migrations-form-submit")
	app.WaitFor("id:migrations-form-error", wait)
	app.Press("id:migrations-form-submit")
	app.WaitForGone("id:migrations-form", wait)
	app.WaitFor("id:migration-1_a.sql", wait)
	if l.sent != 1 {
		t.Fatalf("applied %d times", l.sent)
	}
	app.Press("label:Back")
	app.WaitFor("text:Before the last migrations", wait)
}
