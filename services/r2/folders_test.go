package r2_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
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
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// folderWait is for what takes several answers, on machines that do much else.
const folderWait = 15 * time.Second

const objectPattern = "PUT /accounts/{account}/r2/buckets/{bucket}/objects/{key...}"

func folderOf(files map[string]string) fstest.MapFS {
	m := fstest.MapFS{}
	for name, body := range files {
		m[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return m
}

func paths(files []r2.FolderFile) []string {
	var list []string
	for _, f := range files {
		list = append(list, f.Path)
	}
	return list
}

func TestReadFolder(t *testing.T) {
	folder := folderOf(map[string]string{"index.html": "home", "css/site.css": "p{}", ".DS_Store": "x", "css/.DS_Store": "x", ".well-known/security.txt": "s", "empty.txt": ""})
	folder["latest"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("css")}
	folder["css/old.css"] = &fstest.MapFile{Mode: fs.ModeSymlink, Data: []byte("site.css")}
	folder["pipe"] = &fstest.MapFile{Mode: fs.ModeNamedPipe}
	got, err := r2.ReadFolder(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".well-known/security.txt", "css/site.css", "empty.txt", "index.html"}; !slices.Equal(paths(got.Files), want) {
		t.Errorf("the files are %q", paths(got.Files))
	}
	if !slices.Equal(got.Links, []string{"css/old.css", "latest"}) || got.TooLarge != nil || got.Files[3].Size != 4 {
		t.Errorf("ReadFolder = %+v", got)
	}

	dir := t.TempDir()
	film, err := os.Create(filepath.Join(dir, "film.mov"))
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(film.Truncate(r2.MaxUpload+1), film.Close()); err != nil {
		t.Fatal(err)
	}
	if got, err := r2.ReadFolder(t.Context(), os.DirFS(dir)); err != nil || len(got.Files) != 0 || !slices.Equal(paths(got.TooLarge), []string{"film.mov"}) {
		t.Errorf("ReadFolder of a large file = %+v, %v", got, err)
	}
	if _, err := r2.ReadFolder(t.Context(), os.DirFS(filepath.Join(dir, "gone"))); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("ReadFolder of nothing = %v", err)
	}
	ended, end := context.WithCancel(t.Context())
	end()
	if _, err := r2.ReadFolder(ended, folder); !errors.Is(err, context.Canceled) {
		t.Errorf("ReadFolder given up = %v", err)
	}
}

func TestTaken(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	files := []r2.FolderFile{{Path: "site.css"}, {Path: "new.css"}, {Path: "print.css"}}
	got, err := c.Taken(t.Context(), account, assets, "css/", files)
	if err != nil || !slices.Equal(got, []string{"print.css", "site.css"}) || len(s.Requests()) != 1 {
		t.Fatalf("Taken = %q, %v after %q", got, err, s.Requests())
	}
	if got, err := c.Taken(t.Context(), account, assets, "css/", nil); err != nil || got != nil || len(s.Requests()) != 1 {
		t.Fatalf("Taken of no files = %q, %v", got, err)
	}
	if _, err := c.Taken(t.Context(), account, r2.Ref{Name: "nowhere"}, "", files); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("Taken in no bucket = %v", err)
	}
}

// TestTakenAmongMany asks for two files by name rather than read the list of the fifty thousand objects beside them.
func TestTakenAmongMany(t *testing.T) {
	s := cftest.New()
	keys := make([]map[string]any, 50_000)
	for i := range keys {
		keys[i] = map[string]any{"key": fmt.Sprintf("photos/%05d.jpg", i)}
	}
	s.Handle("GET /accounts/{account}/r2/buckets/{bucket}/objects", func(r *cftest.Request) cftest.Response {
		prefix := r.URL.Query().Get("prefix")
		return cftest.Page(r, slices.DeleteFunc(slices.Clone(keys), func(o map[string]any) bool { return !strings.HasPrefix(o["key"].(string), prefix) }))
	})
	got, err := r2.NewClient(s.Session()).Taken(t.Context(), account, assets, "photos/", []r2.FolderFile{{Path: "49999.jpg"}, {Path: "00001.jpg"}, {Path: "new.jpg"}})
	if err != nil || !slices.Equal(got, []string{"00001.jpg", "49999.jpg"}) {
		t.Fatalf("Taken = %q, %v", got, err)
	}
	if n := len(s.Requests()); n > 5 {
		t.Errorf("it took %d requests", n)
	}
}

func TestUploadFolder(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	files := map[string]string{"index.html": "home", "css/site.css": "p{}", "empty.txt": "", "été/日本語 #1?.txt": "notes"}
	for i := range 20 {
		files[fmt.Sprintf("img/%02d.txt", i)] = strings.Repeat("x", i)
	}
	folder := folderOf(files)
	found, err := r2.ReadFolder(t.Context(), folder)
	if err != nil {
		t.Fatal(err)
	}
	var last r2.FolderProgress
	u := r2.FolderUpload{Folder: folder, Files: found.Files, Prefix: "site/", StorageClass: r2.InfrequentAccess, Progress: func(p r2.FolderProgress) {
		if p.Files < last.Files || p.Files > last.Files+1 {
			t.Errorf("from %+v to %+v", last, p)
		}
		last = p
	}}
	if err := c.UploadFolder(t.Context(), account, assets, u); err != nil {
		t.Fatal(err)
	}
	size := int64(0)
	for name, body := range files {
		size += int64(len(body))
		if got := object(t, s, assets, "site/"+name); got != body {
			t.Errorf("%s holds %q", name, got)
		}
	}
	if last != (r2.FolderProgress{Files: len(files), Sent: size}) {
		t.Errorf("it ends at %+v of %d bytes", last, size)
	}
	l, err := c.Objects(t.Context(), account, assets, r2.Query{Prefix: "site/css/"})
	if err != nil || len(l.Objects) != 1 || l.Objects[0].StorageClass != r2.InfrequentAccess || !strings.HasPrefix(l.Objects[0].ContentType, "text/css") {
		t.Errorf("the style sheet is %+v, %v", l.Objects, err)
	}
}

// TestUploadFolderGoesOn sends the others when some fail, and those again alone.
func TestUploadFolderGoesOn(t *testing.T) {
	s := cftest.Demo()
	c := r2.NewClient(s.Session())
	folder := folderOf(map[string]string{"a.txt": "a", "b.txt": "b", "legal/x.txt": "x", "z.txt": "z"})
	found, _ := r2.ReadFolder(t.Context(), folder)
	delete(folder, "b.txt")
	refuse := true
	s.Handle(objectPattern, func(r *cftest.Request) cftest.Response {
		if refuse && strings.HasPrefix(r.PathValue("key"), "legal/") {
			return cftest.Refuse(http.StatusConflict, 10069, "Object is protected by a bucket lock rule and cannot be modified or deleted.")
		}
		return cftest.Result(map[string]any{})
	})
	var last r2.FolderProgress
	u := r2.FolderUpload{Folder: folder, Files: found.Files, Progress: func(p r2.FolderProgress) { last = p }}
	err := c.UploadFolder(t.Context(), account, assets, u)
	left, ok := errors.AsType[*r2.FolderError](err)
	if !ok || len(left.Failed) != 2 || left.Failed[0].Path != "b.txt" || !errors.Is(left.Failed[0].Err, fs.ErrNotExist) || left.Failed[1].Path != "legal/x.txt" || !strings.Contains(session.Message(left.Failed[1].Err), "lock rule") {
		t.Fatalf("UploadFolder = %v", err)
	}
	if !strings.HasPrefix(err.Error(), "b.txt and 1 more were not uploaded") || !errors.Is(err, fs.ErrNotExist) || last != (r2.FolderProgress{Files: 2, Failed: 2, Sent: 4}) {
		t.Errorf("it says %q at %+v", err, last)
	}
	refuse, folder["b.txt"] = false, &fstest.MapFile{Data: []byte("b")}
	before := sent(s, "PUT ")
	u.Files = []r2.FolderFile{left.Failed[0].FolderFile, left.Failed[1].FolderFile}
	if err := c.UploadFolder(t.Context(), account, assets, u); err != nil || sent(s, "PUT ")-before != 2 {
		t.Errorf("the second time = %v after %d requests", err, sent(s, "PUT ")-before)
	}
}

// TestUploadFolderGivesUp does not send file after file into the same refusal, nor when it was given up.
func TestUploadFolderGivesUp(t *testing.T) {
	files := map[string]string{}
	for i := range 50 {
		files[fmt.Sprintf("%02d.txt", i)] = "x"
	}
	folder := folderOf(files)
	found, _ := r2.ReadFolder(t.Context(), folder)
	for name, want := range map[string]error{"catalog": r2.ErrCatalog, "gone": nil, "limit": nil} {
		s := cftest.Demo()
		bucket := lake
		switch name {
		case "gone":
			bucket = r2.Ref{Name: "nowhere"}
		case "limit":
			bucket = assets
			s.Handle(objectPattern, func(*cftest.Request) cftest.Response {
				r := cftest.Refuse(http.StatusTooManyRequests, 971, "Please wait and consider throttling your request speed")
				r.Header = http.Header{"Retry-After": {"300"}}
				return r
			})
		}
		err := r2.NewClient(s.Session()).UploadFolder(t.Context(), account, bucket, r2.FolderUpload{Folder: folder, Files: found.Files})
		left, ok := errors.AsType[*r2.FolderError](err)
		if !ok || len(left.Failed) != 50 || want != nil && !errors.Is(err, want) {
			t.Errorf("%s: %v", name, err)
		}
		if n := sent(s, "PUT "); n > 10 {
			t.Errorf("%s: %d files are sent", name, n)
		}
	}
	s := cftest.Demo()
	ctx, stop := context.WithCancel(t.Context())
	err := r2.NewClient(s.Session()).UploadFolder(ctx, account, assets, r2.FolderUpload{Folder: folder, Files: found.Files, Progress: func(p r2.FolderProgress) {
		if p.Files == 5 {
			stop()
		}
	}})
	if !errors.Is(err, context.Canceled) || sent(s, "PUT ") > 10 {
		t.Errorf("given up = %v after %d files", err, sent(s, "PUT "))
	}
}

// unsized is a folder that calls its files empty, as Android does those whose provider keeps their size to itself.
type unsized struct{ fs.FS }

type unsizedFile struct{ fs.File }

type unsizedInfo struct{ fs.FileInfo }

func (u unsized) Open(name string) (fs.File, error) {
	f, err := u.FS.Open(name)
	return unsizedFile{f}, err
}

func (f unsizedFile) Stat() (fs.FileInfo, error) {
	i, err := f.File.Stat()
	return unsizedInfo{i}, err
}

func (unsizedInfo) Size() int64 { return -1 }

// TestUploadFolderUnsized stores a file whole whose size nobody says.
func TestUploadFolderUnsized(t *testing.T) {
	s := cftest.Demo()
	u := r2.FolderUpload{Folder: unsized{folderOf(map[string]string{"notes.txt": "all of it", "empty.txt": ""})}, Files: []r2.FolderFile{{Path: "notes.txt"}, {Path: "empty.txt"}}}
	if err := r2.NewClient(s.Session()).UploadFolder(t.Context(), account, assets, u); err != nil {
		t.Fatal(err)
	}
	if got := object(t, s, assets, "notes.txt"); got != "all of it" || object(t, s, assets, "empty.txt") != "" {
		t.Errorf("notes.txt holds %q", got)
	}
}

func (u unsized) ReadDir(name string) ([]fs.DirEntry, error) {
	list, err := fs.ReadDir(u.FS, name)
	for i, e := range list {
		if info, err := e.Info(); err == nil {
			list[i] = fs.FileInfoToDirEntry(unsizedInfo{info})
		}
	}
	return list, err
}

// TestUploadFolderUnsizedPicked says that a folder is larger than what is known of it, and gives no size to a file without one.
func TestUploadFolderUnsizedPicked(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Name: "notes", FS: unsized{folderOf(map[string]string{"today.txt": "all of it"})}}}
	}
	chooseFolder(app)
	app.WaitFor("text:1 file, at least 0 bytes", folderWait)
	if app.Exists("id:folder-files >> text:/-1/") {
		t.Errorf("a file without a size says %q", app.Texts())
	}
	app.Press("id:folder-upload-submit")
	app.WaitFor("text:1 file uploaded", folderWait)
	if got := object(t, s, assets, "notes/today.txt"); got != "all of it" {
		t.Errorf("notes/today.txt holds %q", got)
	}
}

// choose has the picker answer with folders on disk that hold files, by the folder's name and the path in it.
func choose(t *testing.T, app *nsgotest.App, files map[string]string) (dir string) {
	t.Helper()
	dir = t.TempDir()
	var dirs []core.Directory
	for name, body := range files {
		at := filepath.Join(dir, filepath.FromSlash(name))
		if err := errors.Join(os.MkdirAll(filepath.Dir(at), 0o755), os.WriteFile(at, []byte(body), 0o644)); err != nil {
			t.Fatal(err)
		}
		top, _, _ := strings.Cut(name, "/")
		if d := (core.Directory{Name: top, Path: filepath.Join(dir, top)}); !slices.ContainsFunc(dirs, func(o core.Directory) bool { return o.Name == d.Name }) {
			dirs = append(dirs, d)
		}
	}
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return dirs }
	return dir
}

// chooseFolder goes from the objects to the dialog, once the folder is read.
func chooseFolder(app *nsgotest.App) {
	// The page this one came over may still slide away, with a menu of its own.
	app.WaitFor("id:objects >> id:more", folderWait)
	app.Press("id:objects >> id:more")
	app.WaitFor("id:upload-folder", folderWait)
	app.Press("id:upload-folder")
	app.WaitFor("id:folder-upload", folderWait)
	app.WaitForGone("id:folder-reading", folderWait)
}

// TestUploadFolderPicked says what is sent before it is, asks once about what is there, and keeps the paths under the folder shown.
func TestUploadFolderPicked(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	dir := choose(t, app, map[string]string{"css/site.css": "replaced", "css/theme/dark.css": "dark", "css/.DS_Store": "x"})
	linked := os.Symlink("site.css", filepath.Join(dir, "css", "old.css")) == nil
	chooseFolder(app)
	app.WaitFor("text:Upload to acme-assets", folderWait)
	app.WaitFor("text:1 of them is already here", folderWait)
	if got := app.Find("id:folder-size").Text; got != "1 file, 4 bytes" {
		t.Errorf("without what is there it says %q", got)
	}
	if !app.Exists("id:folder-files >> text:css/theme/dark.css") || app.Exists("text:/DS_Store/") || sent(s, "PUT ") != 0 {
		t.Errorf("before it starts it shows %q", app.Texts())
	}
	if linked && !app.Exists("text:Links are left out, such as css/old.css.") {
		t.Error("nothing says that a link is left out")
	}
	app.Press("id:folder-replace")
	app.WaitFor("text:2 files, 12 bytes", folderWait)
	app.Press("id:folder-leave")
	app.WaitFor("text:1 file, 4 bytes", folderWait)
	app.Press("id:folder-upload-submit")
	app.WaitFor("text:1 file uploaded", folderWait)
	app.WaitForGone("id:transfers", folderWait)
	if object(t, s, assets, "css/theme/dark.css") != "dark" || object(t, s, assets, "css/site.css") == "replaced" || sent(s, "PUT ") != 1 {
		t.Error("the wrong files are stored")
	}

	chooseFolder(app)
	app.WaitFor("text:2 of them are already here", folderWait)
	if app.Enabled("id:folder-upload-submit") {
		t.Error("nothing can be sent")
	}
	app.Press("id:folder-replace")
	app.Press("id:folder-upload-submit")
	app.WaitUntil(folderWait, func() bool { return object(t, s, assets, "css/site.css") == "replaced" })
}

// TestDropFolders takes folders and files dropped together: the files at once, the folders after their question.
func TestDropFolders(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	app.Press("id:object-images/")
	app.WaitFor("id:object-images/products/", folderWait)
	app.WaitForGone("id:object-index.html", folderWait)
	dir := choose(t, app, map[string]string{"summer 2027/tent.txt": "tent", "winter/skis.txt": "skis", "winter/red/hat.txt": "hat"})
	app.DropFiles("id:drop", fileURL(filepath.Join(dir, "summer 2027"))+"/", file(t, "plan.txt", "plan"), fileURL(filepath.Join(dir, "winter")))
	app.WaitFor("text:Upload to images", folderWait)
	app.WaitFor("text:3 files, 11 bytes", folderWait)
	app.Press("id:folder-upload-submit")
	app.WaitFor("id:object-images/winter/", folderWait)
	app.WaitForGone("id:transfers", folderWait)
	for key, want := range map[string]string{"plan.txt": "plan", "summer 2027/tent.txt": "tent", "winter/skis.txt": "skis", "winter/red/hat.txt": "hat"} {
		if got := object(t, s, assets, "images/"+key); got != want {
			t.Errorf("%s holds %q", key, got)
		}
	}
	other := choose(t, app, map[string]string{"winter/skis.txt": "other"})
	app.DropFiles("id:drop", fileURL(filepath.Join(dir, "winter")), fileURL(filepath.Join(other, "winter")))
	app.WaitFor("text:Two of the folders have the same name.", folderWait)
	if app.Enabled("id:folder-upload-submit") {
		t.Error("two folders can be sent to one")
	}
	app.Press("id:folder-upload-cancel")
	app.WaitForGone("id:folder-upload", folderWait)
	app.DropFiles("id:drop", "https://example.com/picture.png")
	app.WaitFor("text:Only files and folders can be uploaded.", folderWait)
}

// uploadGate keeps uploads from the server until it opens.
type uploadGate struct {
	next http.RoundTripper
	open chan struct{}
}

func (g uploadGate) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method == http.MethodPut {
		select {
		case <-g.open:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return g.next.RoundTrip(r)
}

// TestFolderOnItsWay asks before another upload replaces what a folder's is about to store, as a folder's and as a single file's.
func TestFolderOnItsWay(t *testing.T) {
	s, g := cftest.Demo(), uploadGate{open: make(chan struct{})}
	g.next = s
	own := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: g}})
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return r2.View{Session: own, AccountID: account, Item: "acme-assets"} }, nsgotest.Size(900, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	choose(t, app, map[string]string{"css/new.txt": "first"})
	app.WaitFor("id:object-index.html", folderWait)
	chooseFolder(app)
	app.Press("id:folder-upload-submit")
	app.WaitFor("id:transfers", folderWait)
	chooseFolder(app)
	app.WaitFor("text:1 of them is already here", folderWait)
	app.Press("id:folder-upload-cancel")
	app.WaitForGone("id:folder-upload", folderWait)

	app.Press("id:object-css/")
	app.WaitFor("id:object-css/site.css", folderWait)
	app.WaitForGone("id:object-index.html", folderWait)
	app.DropFiles("id:drop", file(t, "new.txt", "second"))
	app.WaitFor("text:Replace css/new.txt?", folderWait)
	app.Press("id:replace-action")
	app.WaitForGone("id:replace", folderWait)
	close(g.open)
	app.WaitForGone("id:transfers", folderWait)
	if got := object(t, s, assets, "css/new.txt"); got != "second" {
		t.Errorf("it holds %q, not the last", got)
	}
}

// TestFolderDrive puts the files of a whole drive, which has no name, right where the folder would be.
func TestFolderDrive(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	dir := choose(t, app, map[string]string{"drive/notes.txt": "notes"})
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory {
		return []core.Directory{{Name: string(filepath.Separator), Path: filepath.Join(dir, "drive")}}
	}
	chooseFolder(app)
	app.WaitFor("id:folder-files >> text:notes.txt", folderWait)
	app.Press("id:folder-upload-submit")
	app.WaitFor("id:object-notes.txt", folderWait)
	if got := object(t, s, assets, "notes.txt"); got != "notes" {
		t.Errorf("it holds %q", got)
	}
}

// TestFolderNothing says why a folder has nothing to send, and leaves out by name what is too large.
func TestFolderNothing(t *testing.T) {
	app := openAssets(t, cftest.Demo(), 900)
	dir := choose(t, app, map[string]string{"films/.DS_Store": "x"})
	chooseFolder(app)
	app.WaitFor("text:There is nothing to upload.", folderWait)
	if app.Enabled("id:folder-upload-submit") {
		t.Error("an empty folder can be sent")
	}
	app.Press("id:folder-upload-cancel")
	app.WaitForGone("id:folder-upload", folderWait)
	for i := range 9 {
		if err := errors.Join(os.WriteFile(filepath.Join(dir, "films", fmt.Sprint(i, ".mov")), nil, 0o644), os.Truncate(filepath.Join(dir, "films", fmt.Sprint(i, ".mov")), r2.MaxUpload+1)); err != nil {
			t.Fatal(err)
		}
	}
	chooseFolder(app)
	app.WaitFor("text:/at most 300 MB in one upload/", folderWait)
	if got := app.Find("id:folder-large").Text; !strings.HasPrefix(got, "films/0.mov\nfilms/1.mov") || !strings.HasSuffix(got, "and 2 more") {
		t.Errorf("it names %q", got)
	}
	if err := os.RemoveAll(filepath.Join(dir, "films")); err != nil {
		t.Fatal(err)
	}
	app.Press("id:folder-upload-cancel")
	app.WaitForGone("id:folder-upload", folderWait)
	chooseFolder(app)
	app.WaitFor("id:folder-problem", folderWait)
}

// TestFolderFails goes on after a file that fails, lists what did with why, and sends that alone again.
func TestFolderFails(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 900)
	choose(t, app, map[string]string{"legal/a.txt": "a", "legal/b.txt": "b", "legal/c.txt": "c"})
	refuse := true
	s.Handle(objectPattern, func(r *cftest.Request) cftest.Response {
		if refuse && r.PathValue("key") != "legal/b.txt" {
			return cftest.Refuse(http.StatusConflict, 10069, "Object is protected by a bucket lock rule and cannot be modified or deleted.")
		}
		return cftest.Result(map[string]any{})
	})
	chooseFolder(app)
	app.Press("id:folder-upload-submit")
	app.WaitFor("text:/^legal.a.txt and 1 more were not uploaded. Object is protected by a bucket lock rule/", folderWait)
	app.WaitFor("text:1 file uploaded", folderWait)
	app.Press("label:Show what failed")
	app.WaitFor("id:left-files >> text:legal/c.txt", folderWait)
	if app.Exists("id:left-files >> text:legal/b.txt") || !app.Exists("id:left-files >> text:/bucket lock rule/") {
		t.Errorf("the list says %q", app.Texts())
	}
	app.Press("id:left-close")
	app.WaitForGone("id:left", folderWait)
	refuse = false
	before := sent(s, "PUT ")
	app.Press("id:transfer-retry")
	app.WaitForGone("id:transfers", folderWait)
	if n := sent(s, "PUT ") - before; n != 2 {
		t.Errorf("trying again sends %d files", n)
	}
}

// TestFolderEnds tells the console of a folder's end, with why some of it failed in the words that the page has for that.
func TestFolderEnds(t *testing.T) {
	s := cftest.Demo()
	var told []kit.Ended
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.ProvideWatch(cx, &kit.Watch{Tell: func(e kit.Ended) { told = append(told, e) }, Away: func() bool { return false }})
		return r2.View{Session: s.Session(), AccountID: account, Item: "acme-assets"}
	}, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:object-index.html", folderWait)
	choose(t, app, map[string]string{"legal/a.txt": "a", "legal/b.txt": "b"})
	refuse := true
	s.Handle(objectPattern, func(*cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusConflict, 10069, "Object is protected by a bucket lock rule and cannot be modified or deleted.")
		}
		return cftest.Result(map[string]any{})
	})
	chooseFolder(app)
	app.Press("id:folder-upload-submit")
	app.WaitUntil(folderWait, func() bool { return len(told) > 0 })
	if e := told[0]; len(told) > 1 || !e.Failed || e.Title != "Upload of acme-assets failed" || !strings.HasPrefix(e.Detail, "legal/a.txt and 1 more were not uploaded. Object is protected by a bucket lock rule") {
		t.Errorf("told of %+v", told)
	}
	told, refuse = nil, false
	app.Press("id:transfer-retry")
	app.WaitUntil(folderWait, func() bool { return len(told) > 0 })
	if e := told[0]; len(told) > 1 || e.Failed || e.Title != "Upload of acme-assets finished" || e.Detail != "" {
		t.Errorf("told of %+v", told)
	}
}

// TestFolderCatalog asks once before it changes a bucket with tables of Basin Catalog's.
func TestFolderCatalog(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("id:bucket-acme-lakehouse", folderWait)
	app.Press("id:bucket-acme-lakehouse")
	app.WaitFor("id:object-exports/", folderWait)
	choose(t, app, map[string]string{"june/a.csv": "a", "june/b.csv": "b"})
	chooseFolder(app)
	app.Press("id:folder-upload-submit")
	app.WaitFor("text:/were not uploaded. Basin Catalog is on/", folderWait)
	app.Press("id:transfer-retry")
	app.WaitFor("text:Change a Basin Catalog bucket?", folderWait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:transfers", folderWait)
	if object(t, s, lake, "june/a.csv") != "a" || object(t, s, lake, "june/b.csv") != "b" {
		t.Error("the folder is not stored")
	}
}

// TestStopFolder keeps what is stored when the rest is stopped, says so, and has a console ask before it leaves an upload.
func TestStopFolder(t *testing.T) {
	s, holds := late.New(cftest.Demo()), &kit.Holds{}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.HoldsKey.Provide(cx, holds)
		return r2.View{Session: s.Session(), AccountID: account, Item: "staging"}
	}, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	files := map[string]string{}
	for i := range 30 {
		files[fmt.Sprintf("many/%02d.txt", i)] = "x"
	}
	choose(t, app, files)
	app.WaitFor("id:empty", folderWait)
	chooseFolder(app)
	if holds.Any() {
		t.Error("a folder that was only picked is held")
	}
	var answers []*late.Answer
	for range 3 {
		answers = append(answers, s.Hold(http.MethodPut, ""))
	}
	app.Press("id:folder-upload-submit")
	// The form hands the upload over in a step of the app's, which none takes while the test waits for an answer.
	app.WaitFor("id:transfers", folderWait)
	for _, a := range answers {
		a.Given()
	}
	if !holds.Any() {
		t.Error("leaving gives up the upload unasked")
	}
	third := s.Hold(http.MethodPut, "")
	answers[0].Arrive()
	third.Given()
	app.WaitFor("text:1 of 30 files", folderWait)
	app.Press("label:Stop")
	app.WaitForGone("id:transfers", folderWait)
	app.WaitFor("text:1 file uploaded", folderWait)
	app.WaitFor("id:object-many/", folderWait)
	if n := sent(s.Server, "PUT "); n != 4 || holds.Any() {
		t.Errorf("%d files are sent", n)
	}
}

// TestFolderReadOnly shows what would be sent, and sends nothing.
func TestFolderReadOnly(t *testing.T) {
	s := cftest.Demo()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.ReadOnlyKey.Provide(cx, true)
		return r2.View{Session: s.Session(), AccountID: account, Item: "acme-assets"}
	}, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	choose(t, app, map[string]string{"css/a.css": "a"})
	app.WaitFor("id:object-index.html", folderWait)
	chooseFolder(app)
	app.WaitFor("id:folder-upload-read-only", folderWait)
	if app.Exists("id:folder-upload-submit") {
		t.Error("the folder can be sent")
	}
}

func TestFolderPhone(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 360)
	choose(t, app, folderDemo())
	inside := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			app.WaitFor(id, folderWait)
			if f := app.Find(id).WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360.5 {
				t.Errorf("%s runs out of the window: %+v", id, f)
			}
		}
	}
	chooseFolder(app)
	inside("id:folder-size", "id:folder-files", "id:folder-leave", "id:folder-replace", "id:folder-upload-submit")
	if label := app.Find("id:folder-files").Props.Label; label != "Files to upload" {
		t.Errorf("the list is called %q", label)
	}
	s.Handle(objectPattern, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusInternalServerError, 10001, "We encountered an internal error. Please try again.")
	})
	app.Press("id:folder-upload-submit")
	app.WaitFor("id:transfer-error", folderWait)
	inside("id:transfer-error", "id:transfer-left", "id:transfer-retry", "id:transfer-stop")
	app.Press("id:transfer-left")
	inside("id:left-files", "id:left-close")
}

// folderDemo is a small site's folder.
func folderDemo() map[string]string {
	files := map[string]string{"css/site.css": strings.Repeat("p{}", 900), "css/print.css": "nav{}", "css/themes/dark/colours-for-the-night-and-for-very-long-winter-evenings.css": strings.Repeat("a", 7000)}
	for i := range 12 {
		files[fmt.Sprintf("css/icons/icon-%02d.svg", i)] = strings.Repeat("<svg/>", 40+i)
	}
	return files
}

// TestLookFolder saves how a folder is uploaded.
func TestLookFolder(t *testing.T) {
	for _, look := range []struct {
		prefix, locale string
		width          core.Points
	}{{"", "en-US", 900}, {"phone-", "en-US", 360}, {"chinese-", "zh-Hans-CN", 900}, {"chinese-phone-", "zh-Hans-CN", 360}} {
		t.Run(look.prefix+"look", func(t *testing.T) {
			s := late.New(cftest.Demo())
			app := nsgotest.Start(t, func(*core.Scope) core.Node {
				return r2.View{Session: s.Session(), AccountID: account, Item: "acme-assets"}
			}, nsgotest.Size(look.width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: look.locale}))
			shot := func(name string) {
				app.Advance(time.Second)
				app.Screenshot(look.prefix + "folder-" + name)
			}
			dir := choose(t, app, folderDemo())
			film := filepath.Join(dir, "css", "background.mov")
			if err := errors.Join(os.WriteFile(film, nil, 0o644), os.Truncate(film, r2.MaxUpload+1)); err != nil {
				t.Fatal(err)
			}
			_ = os.Symlink("site.css", filepath.Join(dir, "css", "old.css"))
			app.WaitFor("id:object-index.html", folderWait)
			app.Press("id:objects >> id:more")
			app.WaitFor("id:upload-folder", folderWait)
			shot("menu")
			app.Press("id:upload-folder")
			app.WaitFor("id:folder-files", folderWait)
			shot("ask")
			held := s.Hold(http.MethodPut, "icon-07.svg")
			s.Handle(objectPattern, func(r *cftest.Request) cftest.Response {
				if strings.Contains(r.PathValue("key"), "/themes/") || strings.HasSuffix(r.PathValue("key"), "icon-02.svg") {
					return cftest.Refuse(http.StatusConflict, 10069, "Object is protected by a bucket lock rule and cannot be modified or deleted.")
				}
				return cftest.Result(map[string]any{})
			})
			app.Press("id:folder-upload-submit")
			app.WaitFor("id:transfers", folderWait)
			held.Given()
			app.WaitUntil(folderWait, func() bool { return sent(s.Server, "PUT ") == 13 })
			app.WaitFor(`text:/^10 \S+ 13/`, folderWait)
			shot("going")
			held.Arrive()
			app.WaitFor("id:transfer-error", folderWait)
			app.Advance(5 * time.Second)
			shot("failed")
			app.Press("id:transfer-left")
			app.WaitFor("id:left-files", folderWait)
			shot("left")
		})
	}
}
