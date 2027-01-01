package d1_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/patient"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
)

func names(t d1.Table) string {
	var names []string
	for _, c := range t.Columns {
		names = append(names, c.Name)
	}
	return strings.Join(names, " ")
}

// TestInsertRow adds rows of given and of left out values.
func TestInsertRow(t *testing.T) {
	c := d1.NewClient(cftest.Demo().Session())
	users := table(t, c, prod, "users")
	add := func(values map[string]d1.Value) error {
		return c.InsertRow(t.Context(), account, prod, users, values)
	}
	if err := add(map[string]d1.Value{"email": text("zoe@example.com"), "credits": text("2.5"), "created_at": integer("1767225600"), "name": {}, "avatar": {Kind: d1.Blob, Bytes: []byte{1, 2}}}); err != nil {
		t.Fatal(err)
	}
	rows, err := c.Rows(t.Context(), account, prod, users, d1.RowsOptions{Where: []d1.Condition{{Column: "email", Op: d1.OpEqual, Value: text("zoe@example.com")}}})
	if err != nil || len(rows) != 1 {
		t.Fatalf("%v, %v", rows, err)
	}
	if v := rows[0].Values; v[0].Text != "241" || !v[2].IsNull() || v[3].Text != "free" || v[4].Text != "2.5" || v[5].Kind != d1.Blob {
		t.Fatalf("the row holds %+v", v)
	}
	for want, values := range map[string]map[string]d1.Value{
		"NOT NULL constraint failed: users.email": {"created_at": integer("1")},
		"UNIQUE constraint failed: users.email":   {"email": text("zoe@example.com"), "created_at": integer("1")},
		"does not have every column":              {"mail": text("x")},
	} {
		if err := add(values); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %s", values, err, want)
		}
	}
	items := table(t, c, prod, "order_items")
	if err := c.InsertRow(t.Context(), account, prod, items, map[string]d1.Value{"total": text("1")}); err == nil || !strings.Contains(err.Error(), "computed") {
		t.Errorf("a computed column takes a value: %v", err)
	}
	empty := table(t, c, cftest.D1LegacyID, "empty table")
	if err := c.InsertRow(t.Context(), account, cftest.D1LegacyID, empty, nil); err != nil {
		t.Errorf("a row of defaults: %v", err)
	}
}

// TestInsertNotKept tells a row that a trigger turned away from one that is there.
func TestInsertNotKept(t *testing.T) {
	s := cftest.Demo()
	c := d1.NewClient(s.Session())
	users := table(t, c, prod, "users")
	s.Handle("POST /accounts/{account}/d1/database/{db}/raw", func(*cftest.Request) cftest.Response {
		return cftest.Result([]any{map[string]any{"success": true, "results": map[string]any{"columns": []string{"1"}, "rows": [][]any{}}, "meta": map[string]any{}}})
	})
	if err := c.InsertRow(t.Context(), account, prod, users, map[string]d1.Value{"email": text("x")}); !errors.Is(err, d1.ErrNotKept) {
		t.Fatalf("InsertRow = %v", err)
	}
}

// TestSchema makes a table, changes it, and takes it away.
func TestSchema(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	made, err := c.CreateTable(ctx, account, prod, d1.Table{Name: "notes", Columns: []d1.Column{{Name: "id", Type: "INTEGER", Key: 1}, {Name: "body", Type: "TEXT", NotNull: true}, {Name: "state", Type: "TEXT", Default: "'draft'"}}})
	if err != nil || made.Kind != d1.KindTable || made.ColumnCount != 3 {
		t.Fatalf("CreateTable = %+v, %v", made, err)
	}
	if _, err := c.CreateTable(ctx, account, prod, made); err == nil {
		t.Error("a table of no columns is made")
	}
	if err := c.InsertRow(ctx, account, prod, table(t, c, prod, "notes"), map[string]d1.Value{"body": text("hello")}); err != nil {
		t.Fatal(err)
	}
	for _, err := range []error{
		c.AddColumn(ctx, account, prod, "notes", d1.Column{Name: "stars", Type: "INTEGER", NotNull: true, Default: "3"}),
		c.RenameColumn(ctx, account, prod, "notes", "body", "text"),
		c.DropColumn(ctx, account, prod, "notes", "state"),
		c.RenameTable(ctx, account, prod, "notes", `my "notes"`),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	now := table(t, c, prod, `my "notes"`)
	rows, err := c.Rows(ctx, account, prod, now, d1.RowsOptions{})
	if names(now) != "id text stars" || err != nil || len(rows) != 1 || rows[0].Values[1].Text != "hello" || rows[0].Values[2].Text != "3" {
		t.Fatalf("%s hold %+v, %v", names(now), rows, err)
	}
	if !strings.Contains(now.SQL, `"stars" INTEGER NOT NULL DEFAULT 3`) || strings.Contains(now.SQL, "state") || !strings.HasPrefix(now.SQL, `CREATE TABLE "my ""notes"""`) {
		t.Errorf("the statement is %s", now.SQL)
	}
	if err := c.DropTable(ctx, account, prod, now); err != nil {
		t.Fatal(err)
	}
	if err := c.DropTable(ctx, account, prod, d1.Table{Name: "paying_users", Kind: d1.KindView}); err != nil {
		t.Fatal(err)
	}
	left, err := c.Tables(ctx, account, prod)
	if err != nil || slices.ContainsFunc(left, func(x d1.Table) bool { return x.Name == now.Name || x.Name == "paying_users" }) {
		t.Fatalf("%+v, %v", left, err)
	}
}

// TestSchemaRefused hands on what SQLite says of a change it does not make.
func TestSchemaRefused(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	for want, err := range map[string]error{
		"already exists": func() error {
			_, err := c.CreateTable(ctx, account, prod, d1.Table{Name: "users", Columns: []d1.Column{{Name: "id"}}})
			return err
		}(),
		"there is already another table":                       c.RenameTable(ctx, account, prod, "users", "events"),
		"duplicate column name: name":                          c.AddColumn(ctx, account, prod, "users", d1.Column{Name: "name"}),
		"Cannot add a NOT NULL column with default value NULL": c.AddColumn(ctx, account, prod, "users", d1.Column{Name: "x", NotNull: true}),
		"Cannot add a column with non-constant default":        c.AddColumn(ctx, account, prod, "users", d1.Column{Name: "x", Default: "CURRENT_TIMESTAMP"}),
		"Cannot add a PRIMARY KEY column":                      c.AddColumn(ctx, account, prod, "users", d1.Column{Name: "x", Key: 1}),
		"cannot drop PRIMARY KEY column":                       c.DropColumn(ctx, account, prod, "users", "id"),
		"cannot drop UNIQUE column":                            c.DropColumn(ctx, account, prod, "users", "email"),
		"error in view paying_users after drop column":         c.DropColumn(ctx, account, prod, "users", "plan"),
		"FOREIGN KEY constraint failed":                        c.DropTable(ctx, account, prod, d1.Table{Name: "users", Kind: d1.KindTable}),
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v, want %s", err, want)
		}
	}
}

// TestAddRow fills in what a row needs and leaves the rest to the table.
func TestAddRow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "users")
	app.Press("label:Add row")
	app.WaitFor("id:add-form", wait)
	app.Type("id:new-email", "ada1@example.com")
	if app.Enabled("id:add-form-submit") {
		t.Fatal("a row without a value that the table asks for can be added")
	}
	app.Type("id:new-created_at", "1767225600")
	app.Type("id:new-name", "Zoe")
	app.Press("label:NULL in name")
	app.Press("id:add-form-submit")
	app.WaitFor("id:add-form-error", wait)
	if got := app.Find("id:add-form-error").Text; !strings.Contains(got, "UNIQUE constraint failed: users.email") {
		t.Fatalf("the dialog says %q", got)
	}
	fill(app, "id:new-email", "zoe@example.com")
	app.Press("id:add-form-submit")
	app.WaitForGone("id:add-form", wait)
	c := d1.NewClient(s.Session())
	rows, err := c.Rows(t.Context(), account, prod, table(t, c, prod, "users"), d1.RowsOptions{Sort: "id", Descending: true, Limit: 1})
	if err != nil || rows[0].Values[1].Text != "zoe@example.com" || !rows[0].Values[2].IsNull() || rows[0].Values[3].Text != "free" {
		t.Fatalf("the row holds %+v, %v", rows, err)
	}
}

// TestCreateTable makes a table and opens it.
func TestCreateTable(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "")
	app.Press("id:create-table")
	app.WaitFor("id:create-form", wait)
	app.Type("id:new-table-name", "users")
	app.Press("id:new-column")
	if app.Enabled("id:create-form-submit") {
		t.Fatal("a table with a column of no name can be made")
	}
	app.Type("id:column-name-1", "ID")
	app.WaitFor("id:same-name", wait)
	fill(app, "id:column-name-1", "state")
	app.Type("id:column-default-1", "draft")
	app.Press("label:NOT NULL, column 2")
	app.Press("id:new-column")
	app.Type("id:column-name-2", "gone")
	app.Press("label:Remove, column 3")
	app.Press("id:create-form-submit")
	app.WaitFor("id:create-form-error", wait)
	if got := app.Find("id:create-form-error").Text; !strings.Contains(got, "already exists") {
		t.Fatalf("the dialog says %q", got)
	}
	fill(app, "id:new-table-name", "posts")
	app.Press("id:create-form-submit")
	app.WaitFor("id:grid", wait)
	app.WaitFor("text:0 rows", wait)
	c := d1.NewClient(s.Session())
	posts := table(t, c, prod, "posts")
	if posts.SQL != "CREATE TABLE \"posts\" (\n  \"id\" INTEGER PRIMARY KEY,\n  \"state\" TEXT NOT NULL DEFAULT 'draft'\n)" {
		t.Fatalf("the statement is %s", posts.SQL)
	}
}

// TestAlterTable renames a table and its columns, adds one and deletes one.
func TestAlterTable(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "events")
	menu := func(item string) {
		app.Press("id:more")
		app.WaitFor("id:"+item, wait)
		app.Press("id:" + item)
	}
	menu("rename-table")
	app.WaitFor("id:rename-form", wait)
	fill(app, "id:table-name", "log")
	app.Press("id:rename-form-submit")
	app.WaitForGone("id:rename-form", wait)
	app.WaitFor("role:header log", wait)
	app.WaitForGone("role:header events", wait)
	app.WaitFor("id:grid >> text:signup >> nth=0", wait)
	app.Press("id:grid >> text:signup >> nth=0")
	app.WaitFor("id:row-form", wait)
	app.Press("id:filter-by-kind")
	app.WaitFor("label:kind is signup", wait)

	menu("columns")
	app.WaitFor("id:column-kind", wait)
	app.Press("id:column-kind")
	app.WaitFor("id:column-form", wait)
	fill(app, "id:edit-name", "what")
	app.Press("id:column-form-submit")
	app.WaitFor("id:column-what", wait)

	app.Press("id:add-column")
	app.WaitFor("id:new-column-form", wait)
	app.Type("id:edit-name", "seen")
	app.Press("id:edit-not-null")
	app.Press("id:new-column-form-submit")
	app.WaitFor("id:new-column-form-error", wait)
	pick(app, "edit-type", 0)
	app.Type("id:edit-default", "0")
	app.Press("id:new-column-form-submit")
	app.WaitFor("id:column-seen", wait)

	app.Press("id:column-payload")
	app.WaitFor("id:column-form", wait)
	app.Press("id:column-delete")
	app.WaitFor("id:confirm", wait)
	if app.Enabled("id:confirm-action") {
		t.Fatal("a column is deleted without its name")
	}
	app.Type("id:confirm-name", "payload")
	app.Press("id:confirm-action")
	app.WaitForGone("id:column-payload", wait)

	app.Press("label:Back")
	app.WaitForGone("id:add-column", wait)
	// The condition follows the column's name.
	app.WaitFor("label:what is signup", wait)
	menu("definition")
	app.WaitFor("id:definition-info", wait)
	c := d1.NewClient(s.Session())
	now := table(t, c, prod, "log")
	if names(now) != "id user_id what seen" {
		t.Fatalf("the columns are %s", names(now))
	}
}

// TestDeleteTable asks for a table's name, says why SQLite keeps one, and deletes a view without a name.
func TestDeleteTable(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	remove := func(table string) {
		t.Helper()
		app.WaitFor("id:table-"+table, wait)
		app.Press("id:table-" + table)
		app.WaitFor("id:grid", wait)
		app.Press("id:more")
		app.WaitFor("id:delete-table", wait)
		app.Press("id:delete-table")
		app.WaitFor("id:confirm", wait)
	}
	open(t, app, "acme-prod", "")
	remove("users")
	if app.Enabled("id:confirm-action") {
		t.Fatal("a table is deleted without its name")
	}
	app.Type("id:confirm-name", "users")
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", wait)
	if got := app.Find("id:confirm-error").Text; !strings.Contains(got, "FOREIGN KEY constraint failed") {
		t.Fatalf("the question says %q", got)
	}
	app.Press("id:confirm-cancel")
	app.Press("label:Back")
	remove("order_items")
	app.Type("id:confirm-name", "order_items")
	app.Press("id:confirm-action")
	app.WaitForGone("id:table-order_items", wait)
	remove("paying_users")
	if app.Exists("id:confirm-name") {
		t.Fatal("a view, which holds nothing, asks for its name")
	}
	app.Press("id:confirm-action")
	app.WaitForGone("id:table-paying_users", wait)
}

// TestLeaveNewTable asks before an edit of the first column is lost, and only then.
func TestLeaveNewTable(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, core.Environment{})
	open(t, app, "acme-prod", "")
	for name, edit := range map[string]func(){
		"name":    func() { app.Type("id:column-name-0", "entity") },
		"default": func() { app.Press("id:column-key-0"); app.Type("id:column-default-0", "7") },
	} {
		app.Press("id:create-table")
		app.WaitFor("id:create-form", wait)
		app.Press("id:create-form-cancel")
		app.WaitForGone("id:create-form", wait)
		app.Press("id:create-table")
		app.WaitFor("id:create-form", wait)
		edit()
		app.Press("id:create-form-cancel")
		if !app.Exists("id:confirm") {
			t.Fatalf("an edit of the first column's %s is lost without a question", name)
		}
		app.Press("id:confirm-action")
		app.WaitForGone("id:create-form", wait)
	}
}

// TestSchemaOnPhone keeps the fields of a new table inside a phone's width.
func TestSchemaOnPhone(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 360, core.Environment{Locale: "zh-Hans"})
	open(t, app, "acme-prod", "")
	within := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			if b := app.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
				t.Errorf("%s stands at %v in 360 points", id, b)
			}
		}
	}
	within("create-table")
	app.Press("id:create-table")
	app.WaitFor("id:create-form", wait)
	app.Press("id:new-column")
	within("new-table-name", "column-name-1", "column-type-1", "column-remove-1", "column-key-1", "column-not-null-1", "column-default-1", "create-form-submit")
	for _, label := range []string{"名称，第 2 列", "类型，第 2 列", "主键，第 2 列", "默认值，第 2 列", "移除，第 2 列"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %s", label)
		}
	}
	app.Press("id:create-form-cancel")
	app.Press("id:confirm-action")
	app.WaitForGone("id:create-form", wait)
	patient.Press(app, wait, "id:table-users")
	app.WaitFor("id:grid", wait)
	within("filter", "refresh", "add-row")
	app.Press("id:add-row")
	app.WaitFor("id:add-form", wait)
	within("new-email", "unset-plan", "new-plan", "add-form-submit")
	if !app.Exists("label:plan 使用默认值") {
		t.Error("the check of a default has no name of its own")
	}
	app.Press("id:add-form-cancel")
	app.WaitForGone("id:add-form", wait)
	app.Press("id:more")
	app.WaitFor("id:columns", wait)
	app.Press("id:columns")
	app.WaitFor("id:column-id >> text:PRIMARY KEY", wait)
}
