package r2_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
)

// TestDrop uploads what the app hands to the view, which asks before it replaces anything, and leaves another account's alone.
func TestDrop(t *testing.T) {
	s := cftest.Demo()
	var drops *core.Signal[*r2.Drop]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		drops = core.NewSignal[*r2.Drop](cx, nil)
		r2.DropKey.Provide(cx, drops)
		return r2.View{Session: s.Session(), AccountID: account}
	}, nsgotest.Size(360, 720), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "en-US"}))
	app.WaitFor("id:bucket-"+assets.Name, 5*time.Second)
	dir := t.TempDir()
	file := func(name, body string) core.File {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return core.File{Name: name, Path: path, Size: int64(len(body)), Temporary: true}
	}
	app.Post(func() {
		drops.Set(&r2.Drop{AccountID: "0000000000000000000000000000beef", Bucket: r2.Bucket{Ref: assets}, Files: []core.File{file("other.txt", "other")}})
	})
	app.Settle()
	if !app.Exists("id:bucket-" + assets.Name) {
		t.Fatal("the view took files for another account")
	}
	app.Post(func() {
		drops.Set(&r2.Drop{AccountID: account, Bucket: r2.Bucket{Ref: assets}, Prefix: "css/", Files: []core.File{file("site.css", "shared"), file("photo.txt", "p")}})
	})
	app.WaitFor("id:replace-action", 5*time.Second)
	app.WaitFor("id:object-css/photo.txt", 5*time.Second)
	app.Press("id:replace-action")
	app.WaitUntil(5*time.Second, func() bool { return object(t, s, assets, "css/site.css") == "shared" })
	app.WaitForGone("id:transfers", 5*time.Second)
	if _, err := os.Stat(filepath.Join(dir, "site.css")); err == nil {
		t.Error("the copy the system made is still there")
	}
}

// TestDropRules leaves the rules that somebody is writing where they are.
func TestDropRules(t *testing.T) {
	s := cftest.Demo()
	var drops *core.Signal[*r2.Drop]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		drops = core.NewSignal[*r2.Drop](cx, nil)
		r2.DropKey.Provide(cx, drops)
		return r2.View{Session: s.Session(), AccountID: account}
	}, nsgotest.Size(360, 720), nsgotest.Locale("en-US"))
	app.WaitFor("id:bucket-"+assets.Name, 5*time.Second)
	app.Press("id:bucket-" + assets.Name)
	app.WaitFor("id:object-index.html", 5*time.Second)
	app.Press("id:settings")
	app.WaitFor("id:edit-lifecycle", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:edit-lifecycle") })
	app.ScrollIntoView("id:edit-lifecycle")
	app.Press("id:edit-lifecycle")
	app.WaitFor("id:rules-json", 5*time.Second)
	app.Press("id:add-rule")
	path := filepath.Join(t.TempDir(), "site.css")
	if err := os.WriteFile(path, []byte("shared"), 0o644); err != nil {
		t.Fatal(err)
	}
	app.Post(func() {
		drops.Set(&r2.Drop{AccountID: account, Bucket: r2.Bucket{Ref: assets}, Prefix: "css/", Files: []core.File{{Name: "site.css", Path: path, Size: 6, Temporary: true}}})
	})
	app.WaitFor("id:replace-action", 5*time.Second)
	app.Press("id:replace-action")
	app.WaitUntil(5*time.Second, func() bool { return object(t, s, assets, "css/site.css") == "shared" })
	if !app.Exists("id:rules-json") || !app.Enabled("id:save-rules") {
		t.Error("the rules went, and what was not saved with them")
	}
}
