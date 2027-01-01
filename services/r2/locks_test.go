package r2_test

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
)

// TestLocks changes one rule at a time and gives the others back with what the package does not know in them.
func TestLocks(t *testing.T) {
	c, ctx := r2.NewClient(cftest.Demo().Session()), t.Context()
	if err := c.SetLocks(ctx, account, assets, `[{"id":"web","enabled":true,"prefix":"css/","condition":{"type":"Indefinite"},"note":"ask first"},{"id":"day","enabled":false,"condition":{"type":"Date","date":"2027-01-01T00:00:00Z"}}]`); err != nil {
		t.Fatal(err)
	}
	if err := c.AddLock(ctx, account, assets, r2.LockRule{ID: "web", Condition: r2.Retention{Type: r2.RetainForever}}); !errors.Is(err, r2.ErrLockExists) {
		t.Fatalf("a second web: %v", err)
	}
	if err := c.AddLock(ctx, account, assets, r2.LockRule{ID: "month", Enabled: true, Prefix: "tmp/", Condition: r2.Retention{Type: r2.RetainAge, MaxAge: 2592000}}); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"css/site.css", "tmp/draft #3 (50%)?.txt"} {
		if err := c.DeleteObject(ctx, account, assets, key); err == nil || !strings.Contains(err.Error(), "bucket lock rule") {
			t.Errorf("deleting %s: %v", key, err)
		}
		if _, err := c.Upload(ctx, account, assets, r2.Upload{Key: key}); err == nil {
			t.Errorf("%s was overwritten", key)
		}
	}
	if err := c.SetLockEnabled(ctx, account, assets, "web", false); err != nil {
		t.Fatal(err)
	}
	if err := c.SetLockEnabled(ctx, account, assets, "none", false); !errors.Is(err, r2.ErrNoLock) {
		t.Fatalf("a rule that is not there: %v", err)
	}
	for range 2 {
		if err := c.RemoveLock(ctx, account, assets, "month"); err != nil {
			t.Fatal(err)
		}
	}
	got, err := c.Locks(ctx, account, assets)
	if err != nil || len(got.Rules) != 2 || got.Rules[0].Enabled || got.Rules[1].Condition.Date != "2027-01-01T00:00:00Z" || !strings.Contains(got.JSON, `"note": "ask first"`) {
		t.Fatalf("Locks = %+v, %v", got, err)
	}
	if err := c.DeleteObject(ctx, account, assets, "css/site.css"); err != nil {
		t.Fatalf("deleting what is no longer locked: %v", err)
	}
	if err := c.SetLocks(ctx, account, assets, `[{"id":"web","enabled":true,"condition":{"type":"Age"}}]`); err == nil {
		t.Fatal("a rule without its age is taken")
	}
}

// TestLocksAtOnce changes the rules several times at once, and loses none of it.
func TestLocksAtOnce(t *testing.T) {
	s := faulty.New(cftest.Demo())
	c, ctx := r2.NewClient(s.Session()), t.Context()
	if err := c.SetLocks(ctx, account, assets, `[]`); err != nil {
		t.Fatal(err)
	}
	// Slow enough that all have read before one writes, unless they wait for each other.
	s.Fail(faulty.At(http.MethodGet, "/lock"), func(_ *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
		defer time.Sleep(20 * time.Millisecond)
		return ask()
	})
	var all sync.WaitGroup
	for _, id := range []string{"a", "b", "c", "d"} {
		all.Go(func() {
			// A client past the question of Basin Catalog changes the same rules.
			if err := c.WithoutCatalogCheck().AddLock(ctx, account, assets, r2.LockRule{ID: id, Condition: r2.Retention{Type: r2.RetainForever}}); err != nil {
				t.Error(err)
			}
		})
	}
	all.Wait()
	if got, err := c.Locks(ctx, account, assets); err != nil || len(got.Rules) != 4 {
		t.Fatalf("Locks = %+v, %v", got.Rules, err)
	}
}

// TestCreateFolder keeps a folder by an empty object, and takes no key that is not a folder's.
func TestCreateFolder(t *testing.T) {
	c, ctx := r2.NewClient(cftest.Demo().Session()), t.Context()
	if err := c.CreateFolder(ctx, account, assets, "press"); err == nil {
		t.Fatal("an object was made for a folder")
	}
	if err := c.CreateFolder(ctx, account, assets, "press/2027/"); err != nil {
		t.Fatal(err)
	}
	l, err := c.Objects(ctx, account, assets, r2.Query{Prefix: "press/", Delimiter: r2.Delimiter})
	if err != nil || !slices.Equal(l.Folders, []string{"press/2027/"}) || len(l.Objects) != 0 {
		t.Fatalf("Objects = %+v, %v", l, err)
	}
	l, err = c.Objects(ctx, account, assets, r2.Query{Prefix: "press/2027/", Delimiter: r2.Delimiter})
	if err != nil || len(l.Objects) != 1 || l.Objects[0].Key != "press/2027/" || l.Objects[0].Size != 0 {
		t.Fatalf("Objects = %+v, %v", l, err)
	}
	// An object there may be more than an empty one, and is not overwritten.
	if _, err := c.Upload(ctx, account, assets, r2.Upload{Key: "notes/", Body: strings.NewReader("kept"), Size: 4}); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"notes/", "press/", "images/"} {
		if err := c.CreateFolder(ctx, account, assets, folder); !errors.Is(err, r2.ErrFolderExists) {
			t.Errorf("a second %s: %v", folder, err)
		}
	}
	if l, err = c.Objects(ctx, account, assets, r2.Query{Prefix: "notes/"}); err != nil || len(l.Objects) != 1 || l.Objects[0].Size != 4 {
		t.Fatalf("Objects = %+v, %v", l, err)
	}
}

// TestLockSettings adds a rule, turns it off and removes it, on a phone's width.
func TestLockSettings(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 360)
	app.Press("id:settings")
	app.WaitFor("text:legal/… · kept for 365 days", 5*time.Second)
	app.ScrollIntoView("id:add-lock")
	app.Press("id:add-lock")
	app.WaitFor("id:lock-form", 5*time.Second)
	if app.Enabled("id:lock-form-submit") {
		t.Fatal("a rule without a name can be added")
	}
	app.Type("id:lock-name", "Signed contracts")
	app.Press("id:lock-form-submit")
	app.WaitFor("text:Another rule has this name.", 5*time.Second)
	app.Clear("id:lock-name")
	app.Type("id:lock-name", "Invoices")
	app.Type("id:lock-prefix", "invoices/")
	app.Press("id:lock-kind")
	app.Press("role:option >> text:Until a date")
	if app.Enabled("id:lock-form-submit") {
		t.Fatal("a rule until no date can be added")
	}
	app.Press("id:lock-kind")
	app.Press("role:option >> text:Indefinitely")
	app.Press("id:lock-form-submit")
	app.WaitFor("text:invoices/… · kept indefinitely", 5*time.Second)
	if got := app.Find("id:lock-Invoices >> id:lock-remove").Props.Label; got != "Remove Invoices" {
		t.Errorf("the button is called %q", got)
	}
	app.Press("id:lock-Invoices >> id:lock-switch")
	app.WaitUntil(5*time.Second, func() bool {
		return app.Exists("id:lock-Invoices") && !app.Find("id:lock-Invoices >> id:lock-switch").Props.Checked && app.Enabled("id:lock-Invoices >> id:lock-switch")
	})
	app.Press("id:lock-Invoices >> id:lock-remove")
	app.WaitFor("text:Remove Invoices?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitForGone("id:lock-Invoices", 5*time.Second)
	if !app.Exists("id:lock-Signed contracts") {
		t.Fatal("another rule went too")
	}
}

// TestLocksAsJSON edits the lock rules as the others are, in Chinese, and shows them then.
func TestLocksAsJSON(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900, func(e *core.Environment) { e.Locale = "zh-Hans" })
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:bucket-acme-assets")
	app.WaitFor("id:object-index.html", 5*time.Second)
	app.Press("id:settings")
	app.WaitFor("text:legal/… · 保留 365天", 5*time.Second)
	app.ScrollIntoView("id:edit-locks")
	app.Press("id:edit-locks")
	app.WaitFor("id:rules-json", 5*time.Second)
	app.Press("id:add-rule")
	app.Press("id:save-rules")
	app.WaitForGone("id:rules-page", 5*time.Second)
	app.WaitFor("id:lock-New rule", 5*time.Second)
}

// TestLocksFail says why the rules do not load, and why one does not change.
func TestLocksFail(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PUT /accounts/{account}/r2/buckets/{bucket}/lock", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := openAssets(t, s, 900)
	app.Press("id:settings")
	app.WaitFor("id:lock-Signed contracts", 5*time.Second)
	app.Press("id:lock-Signed contracts >> id:lock-switch")
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	if !app.Find("id:lock-Signed contracts >> id:lock-switch").Props.Checked {
		t.Fatal("the switch shows what was refused")
	}
	s.Handle("GET /accounts/{account}/r2/buckets/{bucket}/lock", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 10001, "Not now.")
	})
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:locks >> id:row-failure", 5*time.Second)
}

// TestNewFolder makes a folder in a folder, and asks first where Basin Catalog has tables in the bucket.
func TestNewFolder(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 360)
	app.Press("id:object-images/")
	app.WaitFor("id:object-images/products/", 5*time.Second)
	app.Press("id:more")
	app.WaitFor("id:new-folder", 5*time.Second)
	app.Press("id:new-folder")
	app.WaitFor("id:folder-form", 5*time.Second)
	app.Type("id:folder-name", " / ")
	if app.Enabled("id:folder-form-submit") {
		t.Fatal("a folder without a name can be made")
	}
	app.Clear("id:folder-name")
	app.Type("id:folder-name", "products")
	app.Press("id:folder-form-submit")
	app.WaitFor("text:There is a folder with this name.", 5*time.Second)
	app.Clear("id:folder-name")
	app.Type("id:folder-name", "press/")
	app.Press("id:folder-form-submit")
	app.WaitFor("id:object-images/press/", 5*time.Second)

	app = start(t, s, 900)
	app.WaitFor("id:bucket-acme-lakehouse", 5*time.Second)
	app.Press("id:bucket-acme-lakehouse")
	app.WaitFor("id:object-exports/", 5*time.Second)
	app.Press("id:more")
	app.WaitFor("id:new-folder", 5*time.Second)
	app.Press("id:new-folder")
	app.WaitFor("id:folder-form", 5*time.Second)
	app.Type("id:folder-name", "press")
	app.Press("id:folder-form-submit")
	app.WaitFor("id:confirm-action", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("id:object-press/", 5*time.Second)
}

// TestUploadAs stores files with the type and the class asked for.
func TestUploadAs(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 360)
	app.Press("id:more")
	app.WaitFor("id:upload-as", 5*time.Second)
	app.Press("id:upload-as")
	app.WaitFor("id:upload-form", 5*time.Second)
	app.Type("id:upload-type", "plain")
	if app.Enabled("id:upload-form-submit") || !app.Exists("text:A type such as text/css") {
		t.Fatal("what is no type can be used")
	}
	app.Clear("id:upload-type")
	app.Type("id:upload-type", "text/markdown; charset=utf-8")
	app.Press("id:upload-class")
	app.Press("role:option >> text:Infrequent Access")
	path := filepath.Join(t.TempDir(), "notes")
	if err := os.WriteFile(path, []byte("# Notes"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "notes", Path: path, Size: 7, MIME: "application/octet-stream"}}
	}
	app.Press("id:upload-form-submit")
	app.WaitFor("id:object-notes", 5*time.Second)
	l, err := r2.NewClient(s.Session()).Objects(t.Context(), account, assets, r2.Query{Prefix: "notes"})
	if err != nil || len(l.Objects) != 1 || l.Objects[0].ContentType != "text/markdown; charset=utf-8" || l.Objects[0].StorageClass != r2.InfrequentAccess {
		t.Fatalf("Objects = %+v, %v", l, err)
	}
}
