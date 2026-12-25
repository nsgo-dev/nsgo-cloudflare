package d1_test

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	account = cftest.AccountID
	prod    = cftest.D1DatabaseID
)

func TestDatabases(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	made, err := c.Create(ctx, account, "reports", d1.Location{Hint: "weur", Jurisdiction: "eu"})
	if err != nil || made.ID == "" || made.Jurisdiction != "eu" {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if _, err := c.Create(ctx, account, "reports", d1.Location{}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("a second reports: %v", err)
	}
	if got, err := c.Get(ctx, account, made.ID); err != nil || got.Name != "reports" || got.Size == 0 {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	if err := c.Delete(ctx, account, made.ID); err != nil {
		t.Fatal(err)
	}
	list, err := c.List(ctx, account)
	if err != nil || len(list) != 4 || list[0].Name != "acme-prod" || list[0].Created.IsZero() {
		t.Fatalf("List = %+v, %v", list, err)
	}
	if _, err := c.Get(ctx, account, made.ID); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("Get of a deleted one: %v", err)
	}
}

func TestQuery(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	r, err := c.Query(ctx, account, prod, "SELECT id, email, credits, avatar, name FROM users LIMIT 4")
	if err != nil {
		t.Fatal(err)
	}
	var users []struct {
		ID      int64   `json:"id"`
		Email   string  `json:"email"`
		Credits float64 `json:"credits"`
		Avatar  []byte  `json:"avatar"`
		Name    *string `json:"name"`
	}
	if err := r.Decode(&users); err != nil {
		t.Fatal(err)
	}
	if len(users) != 4 || users[1].ID != 2 || users[1].Email != "bruno2@example.com" || users[1].Credits != 9.25 || string(users[0].Avatar[1:4]) != "PNG" || users[3].Name != nil {
		t.Fatalf("Decode = %+v", users)
	}
	if r.Meta.RowsRead != 4 || r.Meta.Duration <= 0 {
		t.Fatalf("Meta = %+v", r.Meta)
	}
	all, err := c.Script(ctx, account, prod, "SELECT 1; SELECT count(*) FROM users;")
	if err != nil || len(all) != 2 || all[1].Rows[0][0].Text != "240" {
		t.Fatalf("Script = %+v, %v", all, err)
	}
	if _, err := c.Query(ctx, account, prod, "SELEC 1"); err == nil || !strings.Contains(err.Error(), `near "SELEC": syntax error`) {
		t.Fatalf("a wrong statement: %v", err)
	}
	for _, p := range []any{int64(1) << 60, []byte("x"), struct{}{}, json.Number("9007199254740993"), json.Number("-9007199254740993"), json.Number("99999999999999999999")} {
		if _, err := c.Query(ctx, account, prod, "SELECT 1", p); err == nil {
			t.Errorf("the parameter %v is taken", p)
		}
	}
}

// TestExactNumbers keeps the digits D1 sends past what a float64 holds.
func TestExactNumbers(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/d1/database/{db}/raw", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":[{"success":true,"meta":{},"results":{"columns":["a","a","b"],"rows":[[9223372036854775807,1.50,[0,255]]]}}]}`))
	})
	r, err := d1.NewClient(s.Session()).Query(t.Context(), account, prod, "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	row := r.Rows[0]
	if n, err := row[0].Int64(); err != nil || n != 9223372036854775807 {
		t.Errorf("the integer is %d, %v", n, err)
	}
	if row[1].Text != "1.50" || row[1].Kind != d1.Real || row[2].Kind != d1.Blob || row[2].String() != "00ff" {
		t.Errorf("the row is %+v", row)
	}
	var b strings.Builder
	if err := r.WriteCSV(&b); err != nil || b.String() != "a,a,b\n9223372036854775807,1.50,00ff\n" {
		t.Errorf("WriteCSV = %q, %v", b.String(), err)
	}
}

// TestWriteCSVBlank keeps a row whose only cell is empty: a line with nothing on it is no row to who reads the file.
func TestWriteCSVBlank(t *testing.T) {
	r := d1.Result{Columns: []string{"note"}, Rows: [][]d1.Value{{{}}, {{Kind: d1.Text}}, {{Kind: d1.Text, Text: "x"}}}}
	var b strings.Builder
	if err := r.WriteCSV(&b); err != nil || b.String() != "note\n\"\"\n\"\"\nx\n" {
		t.Errorf("WriteCSV = %q, %v", b.String(), err)
	}
	read, err := csv.NewReader(strings.NewReader(b.String())).ReadAll()
	if err != nil || len(read) != 4 {
		t.Errorf("read back as %q, %v", read, err)
	}
}

// TestRoundedValues tells the integers D1 may have rounded from those it cannot have, and takes a json.Number it reads exactly.
func TestRoundedValues(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	for sql, rounded := range map[string]bool{"SELECT id FROM events LIMIT 1": true, "SELECT id FROM users LIMIT 1": false} {
		r, err := c.Query(ctx, account, prod, sql)
		if err != nil || r.Rows[0][0].Rounded != rounded {
			t.Errorf("%s = %+v, %v", sql, r.Rows, err)
		}
	}
	rows, err := c.Rows(ctx, account, prod, table(t, c, prod, "events"), d1.RowsOptions{Limit: 1})
	if err != nil || rows[0].Values[0].Rounded || rows[0].Values[0].Text != "1157920892373161954" {
		t.Errorf("Rows = %+v, %v", rows, err)
	}
	for _, n := range []json.Number{"9007199254740991", "-3", "1.5", "2e3"} {
		if _, err := c.Query(ctx, account, prod, "SELECT 1", n); err != nil {
			t.Errorf("the parameter %s: %v", n, err)
		}
	}
}

func table(t *testing.T, c *d1.Client, db, name string) d1.Table {
	t.Helper()
	tables, err := c.Tables(t.Context(), account, db)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(tables, func(x d1.Table) bool { return x.Name == name })
	if i < 0 {
		t.Fatalf("no table %q in %+v", name, tables)
	}
	if slices.ContainsFunc(tables, func(x d1.Table) bool { return strings.HasPrefix(x.Name, "_cf_") }) {
		t.Fatalf("Cloudflare's own tables show: %+v", tables)
	}
	d, err := c.Describe(t.Context(), account, db, tables[i])
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestRows(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	users := table(t, c, prod, "users")
	first, err := c.Rows(ctx, account, prod, users, d1.RowsOptions{Limit: 150})
	if err != nil || len(first) != 150 {
		t.Fatalf("%d rows, %v", len(first), err)
	}
	second, err := c.Rows(ctx, account, prod, users, d1.RowsOptions{Limit: 150, Offset: 150})
	if err != nil || len(second) != 90 || second[0].Values[0].Text != "151" {
		t.Fatalf("%d more rows, %v", len(second), err)
	}
	if rich, err := c.Rows(ctx, account, prod, users, d1.RowsOptions{Sort: "credits", Descending: true, Limit: 1}); err != nil || rich[0].Values[4].Text != "124.75" {
		t.Fatalf("the most credits = %+v, %v", rich, err)
	}

	// An integer past 2^53 is itself, though D1's JSON would round it, and names its own row.
	events := table(t, c, prod, "events")
	rows, err := c.Rows(ctx, account, prod, events, d1.RowsOptions{})
	if err != nil || rows[1].Values[0].Text != "1157920892377356259" {
		t.Fatalf("Rows = %+v, %v", rows[1], err)
	}
	if cut := rows[2].Values[3]; cut.Whole < 1500 || len(cut.Text) != 1000 {
		t.Fatalf("a long text of %d is read as %d", cut.Whole, len(cut.Text))
	}
	whole, err := c.Row(ctx, account, prod, events, rows[2].Key)
	if err != nil || !strings.HasSuffix(whole.Values[3].Text, `"end"]}`) || whole.Values[3].Whole != 0 {
		t.Fatalf("Row = %+v, %v", whole, err)
	}
	if err := c.UpdateRow(ctx, account, prod, events, rows[2], map[string]d1.Value{"payload": {}}); err == nil {
		t.Fatal("a text that was cut can be written over")
	}
	if err := c.DeleteRow(ctx, account, prod, events, rows[1].Key); err != nil {
		t.Fatal(err)
	}
	left, _ := c.Rows(ctx, account, prod, events, d1.RowsOptions{})
	if len(left) != len(rows)-1 || left[0].Values[0].Text != rows[0].Values[0].Text || left[1].Values[0].Text != rows[2].Values[0].Text {
		t.Fatalf("another row was deleted: %+v", left[:2])
	}
}

func TestUpdateRow(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	items := table(t, c, prod, "order_items")
	if !items.WithoutRowID || !items.Columns[4].Generated {
		t.Fatalf("Describe = %+v", items)
	}
	rows, err := c.Rows(ctx, account, prod, items, d1.RowsOptions{})
	if err != nil || len(rows[0].Key) != 2 {
		t.Fatalf("Rows = %+v, %v", rows[0], err)
	}
	set := map[string]d1.Value{"quantity": items.Parse(items.Columns[2], rows[1].Values[2], "9"), "sku": {Kind: d1.Text, Text: "TEE-L"}}
	if err := c.UpdateRow(ctx, account, prod, items, rows[1], set); err != nil {
		t.Fatal(err)
	}
	// The row is no longer what was read.
	if err := c.UpdateRow(ctx, account, prod, items, rows[1], set); !errors.Is(err, d1.ErrRowGone) {
		t.Fatalf("a second update: %v", err)
	}
	if err := c.UpdateRow(ctx, account, prod, items, rows[0], map[string]d1.Value{"total": {}}); err == nil {
		t.Fatal("a computed column takes a value")
	}
	if view := table(t, c, prod, "paying_users"); view.Editable() || view.Kind != d1.KindView {
		t.Fatalf("the view is %+v", view)
	}
}

// TestHostileNames reads and changes a table whose names hold quotes, keywords and statements.
func TestHostileNames(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	const db = cftest.D1LegacyID
	odd := table(t, c, db, `Q4 "final"; DROP TABLE users; --`)
	rows, err := c.Rows(ctx, account, db, odd, d1.RowsOptions{Sort: `amount (" $)`, Descending: true})
	if err != nil || len(rows) != 3 || rows[0].Values[2].Text != "1200" || rows[1].Values[2].Text != "830.25" {
		t.Fatalf("Rows = %+v, %v", rows, err)
	}
	// Two rows share the column called rowid; the key is the real one.
	if err := c.UpdateRow(ctx, account, db, odd, rows[1], map[string]d1.Value{"select": {Kind: d1.Text, Text: `"; DELETE FROM x; --`}, `amount (" $)`: {Kind: d1.Text, Text: "12.5"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteRow(ctx, account, db, odd, rows[2].Key); err != nil {
		t.Fatal(err)
	}
	rows, err = c.Rows(ctx, account, db, odd, d1.RowsOptions{})
	if err != nil || len(rows) != 2 || rows[0].Values[1].Text != "north" || rows[1].Values[1].Text != `"; DELETE FROM x; --` || rows[1].Values[2].Text != "12.5" {
		t.Fatalf("Rows = %+v, %v", rows, err)
	}
}

func TestTimeTravel(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	users := table(t, c, prod, "users")
	now, err := c.Bookmark(ctx, account, prod, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Query(ctx, account, prod, "DELETE FROM users"); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		rows, err := c.Rows(ctx, account, prod, users, d1.RowsOptions{Limit: 500})
		if err != nil {
			t.Fatal(err)
		}
		return len(rows)
	}
	previous, err := c.Restore(ctx, account, prod, now)
	if err != nil || count() != 240 {
		t.Fatalf("after Restore there are %d rows, %v", count(), err)
	}
	if _, err := c.Restore(ctx, account, prod, previous); err != nil || count() != 0 {
		t.Fatalf("after undoing it there are %d rows, %v", count(), err)
	}
	if at, err := c.Bookmark(ctx, account, prod, time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)); err != nil || at == now {
		t.Fatalf("Bookmark at a time = %q, %v", at, err)
	}
	if _, err := c.Restore(ctx, account, prod, ""); err == nil {
		t.Fatal("no bookmark is restored")
	}
}

// signedURLs answers the fake's signed URLs as R2 does, outside the API: whatever signs in is refused.
type signedURLs struct {
	t    *testing.T
	next http.RoundTripper
}

func (s signedURLs) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/signed/") {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Auth-Key") != "" {
			s.t.Error("the credentials were sent to the signed URL")
		}
	}
	return s.next.RoundTrip(r)
}

func signedSession(t *testing.T, s *cftest.Server) *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: signedURLs{t, s}}})
}

func TestExport(t *testing.T) {
	s := cftest.Demo()
	c := d1.NewClient(signedSession(t, s))
	var b strings.Builder
	var said []string
	if err := c.Export(t.Context(), account, prod, &b, d1.ExportOptions{Tables: []string{"users"}, Progress: func(m string) { said = append(said, m) }}); err != nil {
		t.Fatal(err)
	}
	if text := b.String(); !strings.Contains(text, "CREATE TABLE users") || strings.Contains(text, "CREATE TABLE events") || !strings.Contains(text, "'Grace O''Neil'") {
		t.Fatalf("the export is %.300q", text)
	}
	if len(said) != 2 {
		t.Fatalf("Progress received %q", said)
	}
	s.Handle("POST /accounts/{account}/d1/database/{db}/export", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"type": "export", "success": true, "status": "error", "error": "D1 Export error: cannot export databases with Virtual Tables (fts5)", "messages": []string{}})
	})
	if err := c.Export(t.Context(), account, prod, &b, d1.ExportOptions{}); err == nil || !strings.Contains(err.Error(), "Virtual Tables") {
		t.Fatalf("a failed export: %v", err)
	}
}
