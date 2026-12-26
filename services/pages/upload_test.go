package pages_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// folder is a site of files by name, each holding its text.
func folder(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, text := range files {
		m[name] = &fstest.MapFile{Data: []byte(text)}
	}
	return m
}

func TestClientCreate(t *testing.T) {
	s := cftest.Demo()
	c, ctx := pages.NewClient(s.Session()), t.Context()
	p, err := c.CreateProject(ctx, cftest.AccountID, "acme-help", "trunk")
	if err != nil || p.Name != "acme-help" || p.ProductionBranch != "trunk" || p.Source != nil || p.Subdomain != "acme-help.pages.dev" {
		t.Fatalf("CreateProject = %+v, %v", p, err)
	}
	if _, err := c.CreateProject(ctx, cftest.AccountID, "acme-help", "trunk"); !strings.Contains(session.Message(err), "already exists") {
		t.Fatalf("a second one of that name = %v", err)
	}
}

// store is Cloudflare's store of uploaded files, which keeps what it is sent and whom it was from.
type store struct {
	t *testing.T
	// tokens counts the tokens given out, of which the last is good. has are the files it had before.
	tokens int
	has    []string
	// sent are the files by hash, as "type content", and batches how many came at once.
	sent    map[string]string
	batches []int
	kept    []string
	// manifest, branch and parts are what was deployed.
	manifest map[string]string
	branch   string
	parts    map[string]string
}

func newStore(t *testing.T, s *cftest.Server) *store {
	st := &store{t: t, sent: map[string]string{}, parts: map[string]string{}}
	s.Handle("GET /accounts/{account}/pages/projects/{project}/upload-token", func(*cftest.Request) cftest.Response {
		st.tokens++
		return cftest.Result(map[string]any{"jwt": fmt.Sprintf("upload-%d", st.tokens)})
	})
	decode := func(r *cftest.Request, in any) {
		if err := json.Unmarshal(r.Body, in); err != nil {
			t.Error(err)
		}
	}
	s.Handle("POST /pages/assets/check-missing", func(r *cftest.Request) cftest.Response {
		var in struct{ Hashes []string }
		decode(r, &in)
		return cftest.Result(slices.DeleteFunc(in.Hashes, func(h string) bool { return slices.Contains(st.has, h) }))
	})
	s.Handle("POST /pages/assets/upload", func(r *cftest.Request) cftest.Response {
		var in []struct {
			Key, Value string
			Metadata   struct{ ContentType string }
			Base64     bool
		}
		decode(r, &in)
		for _, f := range in {
			content, err := base64.StdEncoding.DecodeString(f.Value)
			if err != nil || !f.Base64 {
				t.Errorf("a file came as %q, %v", f.Value, err)
			}
			st.sent[f.Key] = f.Metadata.ContentType + " " + string(content)
		}
		st.batches = append(st.batches, len(in))
		return cftest.Result(map[string]any{"successful_key_count": len(in), "unsuccessful_keys": []string{}})
	})
	s.Handle("POST /pages/assets/upsert-hashes", func(r *cftest.Request) cftest.Response {
		var in struct{ Hashes []string }
		decode(r, &in)
		st.kept = in.Hashes
		return cftest.Result(nil)
	})
	s.Handle("POST /accounts/{account}/pages/projects/{project}/deployments", func(r *cftest.Request) cftest.Response {
		_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil {
			t.Error(err)
		}
		form := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
		for part, err := form.NextPart(); err == nil; part, err = form.NextPart() {
			v, _ := io.ReadAll(part)
			switch {
			case part.FormName() == "manifest" && part.FileName() == "":
				if err := json.Unmarshal(v, &st.manifest); err != nil {
					t.Error(err)
				}
			case part.FormName() == "branch":
				st.branch = string(v)
			case part.FileName() == part.FormName():
				st.parts[part.FormName()] = string(v)
			default:
				t.Errorf("a part %q is of the file %q", part.FormName(), part.FileName())
			}
		}
		stage := map[string]any{"name": "deploy", "status": "success"}
		return cftest.Result(map[string]any{"id": "d1", "short_id": "d1", "environment": "production", "latest_stage": stage, "deployment_trigger": map[string]any{"type": "ad_hoc"}})
	})
	return st
}

// served are the files of the manifest by path, as "type content".
func (st *store) served() map[string]string {
	st.t.Helper()
	out := map[string]string{}
	for path, hash := range st.manifest {
		f, ok := st.sent[hash]
		if !ok && !slices.Contains(st.has, hash) {
			st.t.Errorf("%s was deployed and never sent", path)
		}
		out[path] = f
	}
	return out
}

// uploads returns a client that may send files with the test's own tokens, which the fake does not know.
func uploads(s *cftest.Server) *pages.Client {
	return pages.NewClient(session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: anyToken{s}}}))
}

type anyToken struct{ *cftest.Server }

func (a anyToken) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/pages/assets/") {
		if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer upload-") {
			return nil, errors.New("the files are sent with the user's own token")
		}
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer "+cftest.Token)
	}
	return a.Server.RoundTrip(r)
}

func TestClientUpload(t *testing.T) {
	s := cftest.New()
	st, c := newStore(t, s), uploads(s)
	files := folder(map[string]string{
		"index.html": "<p>hi</p>", "404.html": "", "docs/index.html": "<p>hi</p>", "docs/a b.txt": "text", "copy.md": "text", "app.js.map": "{}", "LICENSE": "MIT", ".well-known/security.txt": "s", "docs/functions/x.js": "1", "docs/_headers": "2",
		"_headers": "/*\n  X-A: b", "_redirects": "/a /b", "_routes.json": "{}", "_worker.js": "export default {}",
		"functions/api.js": "secret", ".wrangler/state": "secret", "node_modules/a/index.js": "secret", "docs/node_modules/a.js": "secret", ".git/config": "secret", "docs/.git/config": "secret", ".DS_Store": "secret", "docs/.DS_Store": "secret"})
	var told []string
	d, err := c.Upload(t.Context(), cftest.AccountID, "status-page", pages.Upload{Files: files, Branch: "main", Progress: func(sent, total int) { told = append(told, fmt.Sprintf("%d/%d", sent, total)) }})
	if err != nil || d.ID != "d1" || d.State != pages.Deployed || d.Trigger != "ad_hoc" {
		t.Fatalf("Upload = %+v, %v", d, err)
	}
	want := map[string]string{"/index.html": "text/html; charset=utf-8 <p>hi</p>", "/404.html": "text/html; charset=utf-8 ", "/docs/index.html": "text/html; charset=utf-8 <p>hi</p>", "/docs/a b.txt": "text/plain; charset=utf-8 text", "/copy.md": "text/markdown; charset=utf-8 text",
		"/app.js.map": "application/json {}", "/LICENSE": "application/octet-stream MIT", "/.well-known/security.txt": "text/plain; charset=utf-8 s", "/docs/functions/x.js": "text/javascript; charset=utf-8 1", "/docs/_headers": "application/octet-stream 2"}
	if got := st.served(); !maps.Equal(got, want) {
		t.Errorf("the site is %v", got)
	}
	if parts := map[string]string{"_headers": "/*\n  X-A: b", "_redirects": "/a /b", "_routes.json": "{}", "_worker.js": "export default {}"}; !maps.Equal(st.parts, parts) || st.branch != "main" {
		t.Errorf("the parts are %v of %q", st.parts, st.branch)
	}
	// The two pages are one file, and those with the same text and another type are two.
	if len(st.sent) != 9 || !slices.Equal(st.batches, []int{9}) || len(st.kept) != 9 || !slices.Equal(told, []string{"0/9", "9/9"}) {
		t.Errorf("%d files went up in %v, %d were kept, and the progress was %v", len(st.sent), st.batches, len(st.kept), told)
	}
	for path, hash := range st.manifest {
		if len(hash) != 32 || strings.Trim(hash, "0123456789abcdef") != "" {
			t.Errorf("%s has the hash %q", path, hash)
		}
	}

	// What it has is not sent again.
	st.has, st.sent, st.batches = slices.Collect(maps.Keys(st.sent)), map[string]string{}, nil
	files["new.html"] = &fstest.MapFile{Data: []byte("new")}
	if _, err := c.Upload(t.Context(), cftest.AccountID, "status-page", pages.Upload{Files: files}); err != nil || len(st.sent) != 1 || len(st.manifest) != 11 {
		t.Errorf("a second upload sent %v, %v", st.sent, err)
	}
}

// TestClientUploadTypes names the types itself, since some systems have a style sheet or a script as plain text, which browsers then refuse.
func TestClientUploadTypes(t *testing.T) {
	s := cftest.New()
	st, c := newStore(t, s), uploads(s)
	want := map[string]string{"/a.css": "text/css; charset=utf-8 x", "/a.mjs": "text/javascript; charset=utf-8 x", "/a.svg": "image/svg+xml x"}
	files := fstest.MapFS{}
	for name := range want {
		ext := path.Ext(name)
		was := mime.TypeByExtension(ext)
		if err := mime.AddExtensionType(ext, "text/plain"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = mime.AddExtensionType(ext, was) })
		files[name[1:]] = &fstest.MapFile{Data: []byte("x")}
	}
	if _, err := c.Upload(t.Context(), cftest.AccountID, "a", pages.Upload{Files: files}); err != nil {
		t.Fatal(err)
	}
	if got := st.served(); !maps.Equal(got, want) {
		t.Errorf("the site is %v", got)
	}
}

// TestClientUploadBatches sends no more at once than Cloudflare takes.
func TestClientUploadBatches(t *testing.T) {
	s := cftest.New()
	st, c := newStore(t, s), uploads(s)
	files := fstest.MapFS{}
	for i := range 2001 {
		files[fmt.Sprintf("%d.txt", i)] = &fstest.MapFile{Data: []byte(fmt.Sprint(i))}
	}
	if _, err := c.Upload(t.Context(), cftest.AccountID, "a", pages.Upload{Files: files}); err != nil || !slices.Equal(st.batches, []int{2000, 1}) {
		t.Fatalf("2001 files went up in %v, %v", st.batches, err)
	}
	st.batches = nil
	files = fstest.MapFS{}
	for i := range 3 {
		files[fmt.Sprintf("%d.bin", i)] = &fstest.MapFile{Data: bytes.Repeat([]byte{byte(i)}, 15<<20)}
	}
	if _, err := c.Upload(t.Context(), cftest.AccountID, "a", pages.Upload{Files: files}); err != nil || !slices.Equal(st.batches, []int{2, 1}) {
		t.Fatalf("45 MiB went up in %v, %v", st.batches, err)
	}
}

// TestClientUploadToken gets a new token when the first runs out, and gives up when that is refused too.
func TestClientUploadToken(t *testing.T) {
	s := cftest.New()
	st, c := newStore(t, s), uploads(s)
	refusals := 1
	s.Handle("POST /pages/assets/check-missing", func(*cftest.Request) cftest.Response {
		if refusals > 0 {
			refusals--
			return cftest.Refuse(http.StatusForbidden, 8000013, "Authorization failed")
		}
		return cftest.Result([]string{})
	})
	files := folder(map[string]string{"index.html": "a"})
	if _, err := c.Upload(t.Context(), cftest.AccountID, "a", pages.Upload{Files: files}); err != nil || st.tokens != 2 {
		t.Fatalf("after %d tokens %v", st.tokens, err)
	}
	st.manifest, refusals = nil, 2
	if _, err := c.Upload(t.Context(), cftest.AccountID, "a", pages.Upload{Files: files}); err == nil || st.manifest != nil {
		t.Fatalf("a refused upload was deployed: %v, %v", st.manifest, err)
	}
}

// TestClientUploadFails deploys nothing that is not whole.
func TestClientUploadFails(t *testing.T) {
	s := cftest.New()
	st, c := newStore(t, s), uploads(s)
	upload := func(files fs.FS) error {
		_, err := c.Upload(t.Context(), cftest.AccountID, "a", pages.Upload{Files: files})
		return err
	}
	large := &fstest.MapFile{Data: make([]byte, pages.MaxFile+1)}
	if err, ok := errors.AsType[*pages.TooLargeError](upload(fstest.MapFS{"film.mp4": large})); !ok || err.Name != "film.mp4" {
		t.Errorf("a file too large = %v", err)
	}
	if err := upload(folder(map[string]string{"functions/a.js": "1", ".DS_Store": ""})); !errors.Is(err, pages.ErrNoFiles) {
		t.Errorf("no files = %v", err)
	}
	if err := upload(folder(map[string]string{"index.html": "", "_worker.js/index.js": "1"})); !errors.Is(err, pages.ErrWorkerFolder) {
		t.Errorf("a folder _worker.js = %v", err)
	}
	many := fstest.MapFS{}
	for i := range pages.MaxFiles + 1 {
		many[fmt.Sprint(i)] = &fstest.MapFile{}
	}
	if err := upload(many); !errors.Is(err, pages.ErrTooManyFiles) {
		t.Errorf("too many files = %v", err)
	}
	if n := sent(s, ""); n != 0 {
		t.Errorf("%d requests were made for what cannot be uploaded", n)
	}
	s.Handle("POST /pages/assets/upload", func(r *cftest.Request) cftest.Response {
		var in []struct{ Key string }
		_ = json.Unmarshal(r.Body, &in)
		return cftest.Result(map[string]any{"successful_key_count": 0, "unsuccessful_keys": []string{in[0].Key}})
	})
	if err := upload(folder(map[string]string{"index.html": "a"})); err == nil || !strings.Contains(err.Error(), "index.html") || st.manifest != nil {
		t.Errorf("a file that was not taken = %v, and %v was deployed", err, st.manifest)
	}
}

func TestCreateFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, "")
	app.WaitFor("id:project-acme-docs", wait)
	app.Press("id:create")
	app.WaitFor("id:create-name", wait)
	if app.Enabled("id:create-form-submit") {
		t.Fatal("a project without a name can be made")
	}
	app.Type("id:create-name", "Acme Help")
	app.WaitFor("text:/Lowercase letters/", wait)
	if app.Enabled("id:create-form-submit") {
		t.Fatal("a name that cannot be is not refused")
	}
	app.Clear("id:create-name")
	app.Type("id:create-name", "acme-docs")
	app.Press("id:create-form-submit")
	app.WaitFor("text:/already exists/", wait)
	app.Clear("id:create-name")
	app.Type("id:create-name", "acme-help")
	app.Press("id:create-form-submit")
	app.WaitForGone("id:create-form", wait)
	app.WaitFor("id:no-deployments", wait)

	// Its page takes the first deployment.
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Name: "dist", FS: folder(map[string]string{"index.html": "<p>hi</p>", "style.css": "p{}"})}}
	}
	app.Press("id:upload")
	app.WaitFor("id:upload-form", wait)
	if app.Enabled("id:upload-form-submit") {
		t.Fatal("no folder can be deployed")
	}
	app.Press("id:upload-folder")
	app.WaitFor("text:2 files, 12 bytes", wait)
	app.WaitFor("label:Folder, dist", wait)
	if app.Exists("id:upload-no-index") || app.Exists("id:upload-hidden") || app.Exists("id:upload-functions") {
		t.Error("a site as it should be is warned of")
	}
	app.Press("id:upload-form-submit")
	app.WaitForGone("id:upload-form", wait)
	app.WaitFor("id:deployment-page", wait)
	got, err := pages.NewClient(s.Session()).Deployments(t.Context(), cftest.AccountID, "acme-help", "", 1)
	if err != nil || len(got.Deployments) != 1 || got.Deployments[0].Environment != pages.Production {
		t.Fatalf("the deployments are %+v, %v", got, err)
	}
}

// TestUploadFlow says what a folder has that should not be there or is left out, and why one cannot be deployed.
func TestUploadFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, "status-page")
	var files fs.FS
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		if files == nil {
			return nil
		}
		return []core.Directory{{Name: "site", FS: files}}
	}
	app.WaitFor("id:upload", wait)
	if app.Exists("id:deploy") {
		t.Fatal("a project of uploads has a repository to deploy")
	}
	app.Press("id:upload")
	// Giving up the picker leaves the dialog as it was.
	app.Press("id:upload-folder")
	files = folder(map[string]string{"functions/a.js": "1"})
	app.Press("id:upload-folder")
	app.WaitFor("text:The folder has no files to upload.", wait)
	if app.Enabled("id:upload-form-submit") {
		t.Fatal("a folder without files can be deployed")
	}
	files = fstest.MapFS{"film.mp4": {Data: make([]byte, pages.MaxFile+1)}}
	app.Press("id:upload-folder")
	app.WaitFor("text:/film.mp4 is larger than 25 MiB/", wait)
	site := folder(map[string]string{"about.html": "a", ".env": "KEY=1", "functions/a.js": "1", "shared/logo.svg": "<svg/>"})
	site["assets"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("shared")}
	files = site
	app.Press("id:upload-folder")
	app.WaitFor("id:upload-no-index", wait)
	app.WaitFor("text:/left out, such as assets/", wait)
	app.WaitFor("text:/such as .env/", wait)
	app.WaitFor("id:upload-functions", wait)

	app.Clear("id:upload-branch")
	app.Type("id:upload-branch", "try/this")
	s.Handle("POST /pages/assets/upload", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusInternalServerError, 8000000, "An unknown error occurred.")
	})
	app.Press("id:upload-form-submit")
	app.WaitFor("text:/An unknown error occurred/", wait)
	app.WaitFor("text:0 of 3 new files uploaded", wait)
	s.Handle("POST /pages/assets/upload", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"successful_key_count": 2, "unsuccessful_keys": []string{}})
	})
	app.Press("id:upload-form-submit")
	app.WaitForGone("id:upload-form", wait)
	app.WaitFor("id:deployment-page", wait)
	got, err := pages.NewClient(s.Session()).Deployments(t.Context(), cftest.AccountID, "status-page", "", 1)
	if err != nil || got.Deployments[0].Environment != pages.Preview || got.Deployments[0].Branch != "try/this" {
		t.Fatalf("the newest deployment is %+v, %v", got.Deployments[0], err)
	}
}

// TestCreateRenamed opens the project that was made, whatever its field says by then.
func TestCreateRenamed(t *testing.T) {
	s := late.New(cftest.Demo())
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return pages.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 760))
	app.WaitFor("id:create", wait)
	app.Press("id:create")
	app.WaitFor("id:create-name", wait)
	app.Type("id:create-name", "acme-help")
	answer := s.Hold(http.MethodPost, "/pages/projects")
	app.Press("id:create-form-submit")
	answer.Given()
	app.Type("id:create-name", "-2")
	answer.Arrive()
	app.WaitForGone("id:create-form", wait)
	app.WaitFor("id:no-deployments", wait)
}

// TestUploadHeld has the console ask before it goes elsewhere while a folder is on its way, and no longer than that.
func TestUploadHeld(t *testing.T) {
	s, holds := late.New(cftest.Demo()), &kit.Holds{}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.HoldsKey.Provide(cx, holds)
		return pages.View{Session: s.Session(), AccountID: cftest.AccountID, Project: "status-page"}
	}, nsgotest.Size(900, 760))
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Name: "dist", FS: folder(map[string]string{"index.html": "a"})}}
	}
	app.WaitFor("id:upload", wait)
	app.Press("id:upload")
	app.Press("id:upload-folder")
	app.WaitFor("id:upload-size", wait)
	if holds.Any() {
		t.Error("a folder that was only picked is held")
	}
	answer := s.Hold(http.MethodPost, "/pages/assets/upload")
	app.Press("id:upload-form-submit")
	answer.Given()
	if !holds.Any() {
		t.Error("leaving gives up the upload unasked")
	}
	answer.Arrive()
	app.WaitFor("id:deployment-page", wait)
	if holds.Any() {
		t.Error("what is deployed is still held")
	}
}

func TestUploadPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360, "")
	app.WaitFor("id:project-acme-docs", wait)
	within(t, app, 360, "id:create", "id:refresh")
	app.Press("id:create")
	within(t, app, 360, "id:create-name", "id:create-branch", "id:create-note", "id:create-form-submit")
	app.Press("id:create-form-cancel")
	app.WaitForGone("id:create-form", wait)
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Name: "a folder with a name that is far too long for the window of a phone", FS: folder(map[string]string{"about.html": "a", ".env": "KEY=1", "functions/a.js": "1"})}}
	}
	app.Press("id:project-status-page")
	app.WaitFor("id:upload", wait)
	app.Press("id:upload")
	app.Press("id:upload-folder")
	within(t, app, 360, "id:upload-folder", "id:upload-size", "id:upload-no-index", "id:upload-functions", "id:upload-hidden", "id:upload-branch", "id:upload-form-submit")
}

// TestLookUpload saves how a project is made and deployed.
func TestLookUpload(t *testing.T) {
	for prefix, width := range map[string]core.Points{"": 900, "phone-": 390} {
		app := start(t, cftest.Demo(), width, "")
		app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
			return []core.Directory{{Name: "dist", FS: folder(map[string]string{"index.html": strings.Repeat("a", 48_000), "style.css": "p{}", ".env": "KEY=1", "functions/a.js": "1"})}}
		}
		shot := func(name string) {
			app.Advance(time.Second)
			app.Screenshot(prefix + name)
		}
		app.WaitFor("id:project-acme-docs", wait)
		app.Press("id:create")
		app.WaitFor("id:create-name", wait)
		app.Type("id:create-name", "acme-help")
		shot("create")
		app.Press("id:create-form-cancel")
		app.WaitForGone("id:create-form", wait)
		app.Press("id:project-status-page")
		app.WaitFor("id:upload", wait)
		app.Press("id:upload")
		app.Press("id:upload-folder")
		app.WaitFor("id:upload-size", wait)
		shot("upload")
	}
}
