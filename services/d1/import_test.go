package d1_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/d1"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// scratch is the demo's empty database.
const scratch = "5b06c8d1-2e7a-4d3b-8f94-6c1a0e9b7d52"

// sqlText opens text as a file.
func sqlText(text string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(text)), nil }
}

// TestImport brings what Export wrote into another database, and sends the file once.
func TestImport(t *testing.T) {
	s := cftest.Demo()
	c, ctx := d1.NewClient(signedSession(t, s)), t.Context()
	var dump strings.Builder
	if err := c.Export(ctx, account, prod, &dump, d1.ExportOptions{}); err != nil {
		t.Fatal(err)
	}
	var stages []d1.ImportStage
	var last d1.ImportProgress
	done, err := c.Import(ctx, account, scratch, sqlText(dump.String()), func(p d1.ImportProgress) {
		stages = append(stages, p.Stage)
		if p.Stage == d1.ImportUploading {
			last = p
		}
	})
	if err != nil || done.Statements < 300 || done.Bookmark == "" || !done.Meta.ChangedDB || done.Meta.RowsWritten == 0 {
		t.Fatalf("Import = %+v, %v", done, err)
	}
	if stages = slices.Compact(stages); !slices.Equal(stages, []d1.ImportStage{d1.ImportReading, d1.ImportUploading, d1.ImportRunning}) || last.Sent != last.Size || last.Size != int64(dump.Len()) {
		t.Fatalf("Progress received %v, the last upload %+v", stages, last)
	}
	users, there := table(t, c, prod, "users"), table(t, c, scratch, "users")
	want, _ := c.Rows(ctx, account, prod, users, d1.RowsOptions{Limit: 500})
	got, err := c.Rows(ctx, account, scratch, there, d1.RowsOptions{Limit: 500})
	if err != nil || len(got) != len(want) || got[4].Values[1].Text != want[4].Values[1].Text || got[4].Values[4].Text != want[4].Values[4].Text {
		t.Fatalf("%d rows of %d came over, %v", len(got), len(want), err)
	}

	// Cloudflare has the file, and refuses its first CREATE TABLE now.
	puts := func() int {
		n := 0
		for _, r := range s.Requests() {
			if strings.HasPrefix(r, "PUT ") {
				n++
			}
		}
		return n
	}
	_, err = c.Import(ctx, account, scratch, sqlText(dump.String()), nil)
	if refused, ok := errors.AsType[*d1.ImportError](err); !ok || !strings.Contains(refused.Message, "already exists") || puts() != 1 {
		t.Fatalf("a second import: %v after %d uploads", err, puts())
	}
}

// TestImportKeeps leaves the database as it was when the last of a file's statements fails.
func TestImportKeeps(t *testing.T) {
	c, ctx := d1.NewClient(cftest.Demo().Session()), t.Context()
	if _, err := c.Import(ctx, account, scratch, sqlText("CREATE TABLE a (id INTEGER PRIMARY KEY);\nINSERT INTO b VALUES (1);"), nil); err == nil || !strings.Contains(err.Error(), "no such table: b") {
		t.Fatalf("Import = %v", err)
	}
	if tables, err := c.Tables(ctx, account, scratch); err != nil || len(tables) != 0 {
		t.Fatalf("a failed import left %+v, %v", tables, err)
	}
}

// TestImportRefuses sends nothing of a file that holds no SQL, and takes no upload for whole that is not.
func TestImportRefuses(t *testing.T) {
	s := cftest.Demo()
	c, ctx := d1.NewClient(s.Session()), t.Context()
	for _, text := range []string{"", "SQLite format 3\x00\x10\x00"} {
		if _, err := c.Import(ctx, account, scratch, sqlText(text), nil); !errors.Is(err, d1.ErrImportFile) {
			t.Errorf("Import of %q = %v", text, err)
		}
	}
	if sent := s.Requests(); len(sent) != 0 {
		t.Fatalf("sent %q", sent)
	}
	s.Handle("PUT /signed/d1/{file}", func(*cftest.Request) cftest.Response {
		resp := cftest.Raw("text/plain", nil)
		resp.Header = http.Header{"Etag": {`"0123"`}}
		return resp
	})
	if _, err := c.Import(ctx, account, scratch, sqlText("SELECT 1;"), nil); !errors.Is(err, d1.ErrImportUpload) {
		t.Fatalf("an upload that changed on the way: %v", err)
	}
	s.Handle("PUT /signed/d1/{file}", func(*cftest.Request) cftest.Response {
		return cftest.Response{Status: http.StatusForbidden, ContentType: "application/xml", Body: []byte("<Code>AccessDenied</Code>")}
	})
	if _, err := c.Import(ctx, account, scratch, sqlText("SELECT 1;"), nil); !errors.Is(err, d1.ErrImportUpload) || !strings.Contains(err.Error(), "403") {
		t.Fatalf("a refused upload: %v", err)
	}
	s.Handle("POST /accounts/{account}/d1/database/{db}/import", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"type": "import", "success": true, "messages": []string{}})
	})
	if _, err := c.Import(ctx, account, scratch, sqlText("SELECT 1;"), nil); !errors.Is(err, d1.ErrImportStopped) {
		t.Fatalf("an import that stops: %v", err)
	}
	s.Handle("POST /accounts/{account}/d1/database/{db}/import", func(r *cftest.Request) cftest.Response {
		if strings.Contains(string(r.Body), `"poll"`) {
			return cftest.Result(map[string]any{"type": "import", "success": false, "error": "Not currently importing anything."})
		}
		return cftest.Result(map[string]any{"type": "import", "success": true, "status": "active", "at_bookmark": "00000001-00000001-00000001-0", "messages": []string{}})
	})
	if _, err := c.Import(ctx, account, scratch, sqlText("SELECT 1;"), nil); !errors.Is(err, d1.ErrImportForgotten) {
		t.Fatalf("an import Cloudflare forgot: %v", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Import(ctx, account, scratch, sqlText("SELECT 1; SELECT 2;"), nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("an import given up: %v", err)
	}
}

// TestImportPolls goes by the bookmark an import began with where an answer leaves it out, and stops at one that says it did not succeed.
func TestImportPolls(t *testing.T) {
	const at = "00000001-00000001-00000001-0"
	s := cftest.Demo()
	c := d1.NewClient(s.Session())
	var polled []string
	last := map[string]any{"type": "import", "success": true, "status": "complete", "result": map[string]any{"num_queries": 1, "final_bookmark": at, "meta": map[string]any{}}}
	s.Handle("POST /accounts/{account}/d1/database/{db}/import", func(r *cftest.Request) cftest.Response {
		var in struct {
			Action   string
			Bookmark string `json:"current_bookmark"`
		}
		r.Decode(&in)
		if in.Action != "poll" {
			return cftest.Result(map[string]any{"type": "import", "success": true, "status": "active", "at_bookmark": at})
		}
		if polled = append(polled, in.Bookmark); len(polled) == 1 {
			return cftest.Result(map[string]any{"type": "import", "success": true, "status": "active"})
		}
		return cftest.Result(last)
	})
	if done, err := c.Import(t.Context(), account, scratch, sqlText("SELECT 1;"), nil); err != nil || done.Statements != 1 || !slices.Equal(polled, []string{at, at}) {
		t.Fatalf("Import = %+v, %v after polls of %q", done, err, polled)
	}
	last = map[string]any{"type": "import", "success": false}
	polled = []string{at}
	if _, err := c.Import(t.Context(), account, scratch, sqlText("SELECT 1;"), nil); !errors.Is(err, d1.ErrImportStopped) {
		t.Fatalf("an import that did not succeed: %v", err)
	}
}

// writeSQL is a file of text named name.
func writeSQL(t *testing.T, name, text string) core.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return core.File{Name: name, Path: path, Size: int64(len(text))}
}

// settingsOf goes to the settings of a database.
func settingsOf(t *testing.T, app *nsgotest.App, db string) {
	t.Helper()
	open(t, app, db, "")
	app.Press("id:tab-settings")
	app.WaitUntil(wait, func() bool { return app.Find("id:bookmark").Text != "" })
}

func TestImportView(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, core.Environment{})
	file := writeSQL(t, "seed.sql", "CREATE TABLE notes (id INTEGER PRIMARY KEY, text TEXT);\nINSERT INTO notes VALUES (1, 'a; b'), (2, NULL);")
	file.Temporary = true
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{file} }
	settingsOf(t, app, "scratch")
	app.Press("id:import")
	app.WaitFor("text:seed.sql", wait)
	app.WaitFor("id:import-form >> text:/answers no other queries/", wait)
	app.Press("id:import-form-submit")
	app.WaitFor("text:2 statements run", wait)
	app.WaitForGone("id:import-form", wait)
	app.WaitFor("text:Before the last import", wait)
	if _, err := os.Stat(file.Path); !os.IsNotExist(err) {
		t.Fatalf("the picker's copy stays: %v", err)
	}
	app.Press("id:tab-tables")
	app.WaitFor("id:table-notes", wait)

	app.Press("id:tab-settings")
	app.Press("id:restore-undo")
	app.Type("id:confirm-name", "scratch")
	app.Press("id:confirm-action")
	app.WaitFor("text:Before the last restore", wait)
	app.Press("id:tab-tables")
	app.WaitFor("id:no-tables", wait)
}

// TestImportViewFails says what Cloudflare did not take, and offers no way back from a file that changed nothing.
func TestImportViewFails(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 360, core.Environment{Locale: "zh-Hans"})
	file := writeSQL(t, "bad.sql", "CREATE TABLE a (id INTEGER);\nSELEC 1;")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{file} }
	settingsOf(t, app, "scratch")
	app.Press("label:导入 SQL 文件")
	app.Press("id:import-form-submit")
	app.WaitFor("id:import-form-error", wait)
	if got := app.Find("id:import-form-error").Text; !strings.Contains(got, `near "SELEC"`) {
		t.Fatalf("the dialog says %q", got)
	}
	app.Press("id:import-form-cancel")
	app.WaitForGone("id:import-form", wait)
	if app.Exists("id:restore-undo") {
		t.Fatal("a refused import can be undone")
	}
	file = writeSQL(t, "app.sql", "SQLite format 3\x00")
	app.Press("id:import")
	app.Press("id:import-form-submit")
	app.WaitFor("text:/没有 SQL/", wait)
}

// TestImportGivenUp closes the dialog while Cloudflare runs the file, which may end well: the page has the way back.
func TestImportGivenUp(t *testing.T) {
	s := late.New(cftest.Demo())
	app := start(t, s.Session(), 900, core.Environment{})
	file := writeSQL(t, "seed.sql", "CREATE TABLE notes (id INTEGER PRIMARY KEY);")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{file} }
	settingsOf(t, app, "scratch")
	app.Press("id:import")
	began := s.Hold(http.MethodPost, "/import")
	app.Press("id:import-form-submit")
	began.Given()
	runs := s.Hold(http.MethodPost, "/import")
	began.Arrive()
	runs.Given()
	app.WaitFor("text:Running the statements", wait)
	app.Press("id:import-form-cancel")
	app.WaitFor("text:Before the last import", wait)
	app.Press("id:tab-tables")
	app.WaitFor("id:table-notes", wait)
}

// broken is a network that breaks while a file goes up.
type broken struct{ http.RoundTripper }

func (b broken) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPut {
		_, _ = io.Copy(io.Discard, r.Body)
		return nil, errors.New("connection reset by peer")
	}
	return b.RoundTripper.RoundTrip(r)
}

// TestImportUploadBreaks does not say of a file that never arrived that it may have run.
func TestImportUploadBreaks(t *testing.T) {
	s := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: broken{cftest.Demo()}}})
	if _, err := d1.NewClient(s).Import(t.Context(), account, scratch, sqlText("SELECT 1;"), nil); !errors.Is(err, d1.ErrImportUpload) || !strings.Contains(err.Error(), "reset by peer") || strings.Contains(err.Error(), "signed") {
		t.Fatalf("Import = %v", err)
	}
	app := start(t, s, 900, core.Environment{})
	file := writeSQL(t, "seed.sql", "SELECT 1;")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{file} }
	settingsOf(t, app, "scratch")
	app.Press("id:import")
	app.Press("id:import-form-submit")
	app.WaitFor("id:import-form-error", wait)
	if got := app.Find("id:import-form-error").Text; got != "The file could not be uploaded." {
		t.Fatalf("the dialog says %q", got)
	}
}

// TestImportLosesAnswer has the way back from a file that Cloudflare had already, and ran at once, though the answer to the first request was lost.
func TestImportLosesAnswer(t *testing.T) {
	s := cftest.Demo()
	const sql = "CREATE TABLE IF NOT EXISTS notes (id INTEGER PRIMARY KEY);"
	if _, err := d1.NewClient(s.Session()).Import(t.Context(), account, scratch, sqlText(sql), nil); err != nil {
		t.Fatal(err)
	}
	app := start(t, (&lost{next: s, suffix: "/import", only: "init"}).session(), 900, core.Environment{})
	file := writeSQL(t, "seed.sql", sql)
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{file} }
	settingsOf(t, app, "scratch")
	app.Press("id:import")
	app.Press("id:import-form-submit")
	app.WaitFor("id:import-form-error", wait)
	app.Press("id:import-form-cancel")
	app.WaitFor("text:Before the last import", wait)
}

// TestImportHeld asks before an import or migrations under way are left behind, as by quitting.
func TestImportHeld(t *testing.T) {
	holds := &kit.Holds{}
	s := late.New(cftest.Demo())
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.HoldsKey.Provide(cx, holds)
		return d1.View{Session: s.Session(), AccountID: account}
	}, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	file := writeSQL(t, "seed.sql", "CREATE TABLE notes (id INTEGER PRIMARY KEY);")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{file} }
	dir := folder(t, "1_a.sql", "CREATE TABLE a (id INTEGER);")
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{dir} }
	settingsOf(t, app, "scratch")
	during := func(form, path string) {
		t.Helper()
		app.WaitFor("id:"+form, wait)
		if holds.Any() {
			t.Errorf("%s holds before it runs", form)
		}
		answer := s.HoldEvery(http.MethodPost, path)
		app.Press("id:" + form + "-submit")
		answer.Given()
		if !holds.Any() {
			t.Errorf("%s is left unasked", form)
		}
		answer.Arrive()
		app.WaitForGone("id:"+form, wait)
		if holds.Any() {
			t.Errorf("%s holds after it ran", form)
		}
	}
	app.Press("id:import")
	during("import-form", "/import")
	app.Press("id:migrations")
	app.WaitFor("id:apply-migrations", wait)
	app.Press("id:apply-migrations")
	during("migrations-form", "/raw")
}
