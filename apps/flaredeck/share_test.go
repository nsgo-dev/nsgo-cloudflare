package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// receiver is the app on a phone that other apps share into.
func receiver(t *testing.T, p people, d *doorman, stored map[string]string, width core.Points) *nsgotest.App {
	t.Helper()
	t.Setenv(tokenVariable, "")
	return nsgotest.StartApp(t, func(app *core.Scope) { open(app, session.Config{HTTPClient: &http.Client{Transport: p}}, oneSaved()) }, nsgotest.Size(width, 720), nsgotest.Storage(stored),
		nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "en-US", Lifecycle: core.LifecycleActive}), func(a *nsgotest.App) {
			a.DeviceCredentialAvailable = true
			a.AuthenticationAnswer = func(nsgotest.AuthenticationRequest) core.BiometricResult { return d.answer }
		})
}

// photo is a file as the system hands over what another app shares.
func photo(t *testing.T, name string) core.SharedItem {
	t.Helper()
	path := filepath.Join(t.TempDir(), "shared-1")
	if err := os.WriteFile(path, []byte("picture of "+name), 0o644); err != nil {
		t.Fatal(err)
	}
	return core.SharedItem{Path: path, Name: name, MIME: "image/jpeg"}
}

func gone(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

// pickBucket chooses the bucket acme-assets once the buckets are there.
func pickBucket(app *nsgotest.App) {
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:share-bucket") && app.Enabled("id:share-bucket") })
	pick(app, "share-bucket", "acme-assets")
}

// TestShare uploads what another app shares to the folder that the user chooses, over a page that is not R2's and over R2's own, and forgets it when they do not.
func TestShare(t *testing.T) {
	p := twoPeople()
	app := receiver(t, p, &doorman{}, map[string]string{"console.place": queues}, 360)
	inUseOnPhone(app)
	app.ReceiveShare(core.SharedItem{Text: "only words"})
	app.WaitFor("text:/shared has none/", 5*time.Second)
	if app.Exists("id:share") {
		t.Fatal("there is a question about no file")
	}
	first := photo(t, "a.jpg")
	app.ReceiveShare(first)
	app.WaitFor("id:share-bucket", 5*time.Second)
	app.WaitFor("text:a.jpg", 5*time.Second)
	if app.Enabled("id:share-submit") || app.Exists("id:share-account") {
		t.Error("the form can be sent without a bucket, or asks for the only account")
	}
	fits(t, app, 360)
	app.Press("id:share-cancel")
	app.WaitForGone("id:share", 5*time.Second)
	if app.Settle(); !gone(first.Path) {
		t.Error("the copy of what was given up is still there")
	}

	second, third := photo(t, "b.jpg"), photo(t, "c.jpg")
	app.ReceiveShare(second)
	app.WaitFor("id:share-bucket", 5*time.Second)
	app.ReceiveShare(third)
	app.WaitFor("text:b.jpg, c.jpg", 5*time.Second)
	pickBucket(app)
	app.Type("id:share-folder", " /photos/2026/ ")
	app.Press("id:share-submit")
	app.WaitFor("id:object-photos/2026/b.jpg", 5*time.Second)
	app.WaitFor("id:object-photos/2026/c.jpg", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return gone(second.Path) && gone(third.Path) })

	app.ReceiveShare(photo(t, "b.jpg"))
	pickBucket(app)
	app.Type("id:share-folder", "photos/2026")
	app.Press("id:share-submit")
	app.WaitFor("id:replace-action", 5*time.Second)
	app.Press("id:replace-cancel")
	app.WaitForGone("id:transfers", 5*time.Second)
}

// TestShareUnsaved asks before the page of R2 takes one with unsaved work away, and has the files wait where the user stays. What comes meanwhile gets a question of its own.
func TestShareUnsaved(t *testing.T) {
	app := receiver(t, twoPeople(), &doorman{}, nil, 360)
	app.WaitFor("id:service-tokens", 5*time.Second)
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	fill(app)
	first, second := photo(t, "a.jpg"), photo(t, "b.jpg")
	app.ReceiveShare(first)
	pickBucket(app)
	app.Type("id:share-folder", "photos")
	app.Press("id:share-submit")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:share-submit") && app.Enabled("id:share-submit") })
	if gone(first.Path) || app.Find("id:share-folder").Text != "photos" {
		t.Error("the form is not as it was")
	}
	app.Press("id:share-submit")
	app.WaitFor("id:confirm", 5*time.Second)
	app.ReceiveShare(second)
	app.Press("id:confirm-action")
	app.WaitFor("id:object-photos/a.jpg", 5*time.Second)
	app.WaitFor("id:share-files", 5*time.Second)
	if text := app.Find("id:share-files").Text; text != "b.jpg" {
		t.Errorf("the form is about %q", text)
	}
	app.WaitUntil(5*time.Second, func() bool { return gone(first.Path) && !gone(second.Path) })
}

func inUseOnPhone(app *nsgotest.App) {
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:create") || app.Exists("id:services") })
}

// TestShareWaits asks only once the app is unlocked and somebody is signed in, and says why the buckets are not there.
func TestShareWaits(t *testing.T) {
	const buckets = "GET /accounts/{account}/r2/buckets"
	d, p := &doorman{answer: core.BiometricCancelled}, twoPeople()
	p["acme-secret"].Handle("GET /accounts", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": cftest.AccountID, "name": "Acme Labs"}, {"id": "0000000000000000000000000000beef", "name": "Zebra"}})
	})
	p["acme-secret"].Handle(buckets, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := receiver(t, p, d, map[string]string{"lock": stores("5"), "console.place": queues}, 360)
	app.WaitFor("id:unlock", 5*time.Second)
	app.ReceiveShare(photo(t, "a.jpg"))
	app.Settle()
	if app.Exists("id:share") {
		t.Fatal("the question is over the lock")
	}
	d.answer = core.BiometricSuccess
	app.Press("id:unlock")
	app.WaitFor("id:share-failed", 5*time.Second)
	app.WaitFor("id:share-account", 5*time.Second)
	asked := make(chan string, 9)
	p["acme-secret"].Handle(buckets, func(r *cftest.Request) cftest.Response {
		asked <- r.PathValue("account")
		if r.Header.Get("cf-r2-jurisdiction") != "" {
			return cftest.Result(map[string]any{"buckets": []any{}})
		}
		return cftest.Result(map[string]any{"buckets": []map[string]any{{"name": "only-one", "creation_date": "2026-01-02T03:04:05Z"}}})
	})
	pick(app, "share-account", "Zebra")
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:share-submit") })
	app.WaitForGone("id:share-failed", 5*time.Second)
	if id := <-asked; !strings.HasSuffix(id, "beef") {
		t.Errorf("the buckets are of %s", id)
	}
	app.Press("id:share-submit")
	app.WaitFor("id:objects", 5*time.Second)
}

// TestShareOffline tries again when Cloudflare did not say which accounts there are.
func TestShareOffline(t *testing.T) {
	p := twoPeople()
	p["acme-secret"].Handle("GET /accounts", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := receiver(t, p, &doorman{}, map[string]string{"console.place": queues}, 360)
	app.ReceiveShare(photo(t, "a.jpg"))
	app.WaitFor("id:share-failed", 5*time.Second)
	p["acme-secret"].Handle("GET /accounts", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": cftest.AccountID, "name": "Acme Labs"}})
	})
	app.Press("id:share-retry")
	app.WaitForGone("id:share-failed", 5*time.Second)
	pickBucket(app)
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:share-submit") })
}

func TestPrefixOf(t *testing.T) {
	for in, want := range map[string]string{"": "", " / ": "", "a": "a/", "/a/b/": "a/b/", " a b ": "a b/"} {
		if got := prefixOf(in); got != want {
			t.Errorf("prefixOf(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestLookShare saves how the question looks, as TestLook does.
func TestLookShare(t *testing.T) {
	for _, look := range []struct {
		name  string
		width core.Points
		lang  string
	}{{"share", 1120, `""`}, {"share-phone", 390, `""`}, {"share-chinese", 390, `"zh-Hans"`}} {
		app := launch(t, twoPeople(), oneSaved(), map[string]string{"console.place": queues, "language": stores(look.lang)}, look.width)
		app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:create") || app.Exists("id:services") })
		app.ReceiveShare(photo(t, "harbour.jpg"))
		pickBucket(app)
		app.Type("id:share-folder", "photos/2026")
		app.Advance(time.Second)
		app.Screenshot(look.name)
	}
}
