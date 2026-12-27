package r2_test

import (
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/r2"
)

var pair = r2.S3Key{ID: strings.Repeat("0a", 16), Secret: strings.Repeat("5e", 32)}

func TestPublicHost(t *testing.T) {
	c := r2.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	is := func(want string) {
		t.Helper()
		if host, err := c.PublicHost(ctx, account, assets); err != nil || host != want {
			t.Fatalf("PublicHost = %q, %v, not %q", host, err, want)
		}
	}
	is("cdn.example.com")
	if err := c.SetDomainEnabled(ctx, account, assets, "cdn.example.com", false); err != nil {
		t.Fatal(err)
	}
	// One that Cloudflare still sets up does not answer yet.
	if err := c.AddDomain(ctx, account, assets, "files.example.com", ""); err != nil {
		t.Fatal(err)
	}
	is("pub-0113a9e4549cf9b1ff1bf56e04da0cef.r2.dev")
	if _, err := c.SetDevDomain(ctx, account, assets, false); err != nil {
		t.Fatal(err)
	}
	is("")
}

func TestPublicURL(t *testing.T) {
	for key, want := range map[string]string{
		"index.html": "/index.html", "tmp/draft #3 (50%)?.txt": "/tmp/draft%20%233%20%2850%25%29%3F.txt", "a+b&c": "/a%2Bb%26c", "tmp/été/": "/tmp/%C3%A9t%C3%A9/", "/a//b": "//a//b", "...": "/...",
	} {
		if got, err := r2.PublicURL("cdn.example.com", key); err != nil || got != "https://cdn.example.com"+want {
			t.Errorf("PublicURL(%q) = %q, %v", key, got, err)
		}
	}
	for _, key := range []string{"", ".", "..", "a/../b", "a/."} {
		if got, err := r2.PublicURL("cdn.example.com", key); !errors.Is(err, r2.ErrNoLink) || got != "" {
			t.Errorf("PublicURL(%q) = %q, %v", key, got, err)
		}
	}
}

func TestSignLink(t *testing.T) {
	read, err := r2.SignLink(pair, account, r2.Link{Bucket: records, Key: "2026/contracts.csv", Life: 90 * time.Minute})
	u, bad := url.Parse(read)
	if err != nil || bad != nil || u.Host != account+".eu.r2.cloudflarestorage.com" || u.Path != "/acme-customer-records/2026/contracts.csv" || u.Query().Get("X-Amz-Expires") != "5400" || strings.Contains(read, pair.Secret) {
		t.Fatalf("SignLink = %q, %v", read, err)
	}
	if write, err := r2.SignLink(pair, account, r2.Link{Bucket: records, Key: "2026/contracts.csv", Method: http.MethodPut, Life: 90 * time.Minute}); err != nil || write[len(write)-64:] == read[len(read)-64:] {
		t.Fatalf("a link to write is signed as one to read: %q, %v", write, err)
	}
	for _, life := range []time.Duration{0, time.Millisecond, -time.Hour, r2.MaxLinkLife + time.Second} {
		if _, err := r2.SignLink(pair, account, r2.Link{Bucket: assets, Key: "a", Life: life}); !errors.Is(err, r2.ErrLinkLife) {
			t.Errorf("a link for %v: %v", life, err)
		}
	}
	if _, err := r2.SignLink(pair, account, r2.Link{Bucket: assets, Key: "a/../b", Life: time.Hour}); !errors.Is(err, r2.ErrNoLink) {
		t.Errorf("a link past its bucket: %v", err)
	}
}

// TestS3KeyPrinted keeps the secret out of logs.
func TestS3KeyPrinted(t *testing.T) {
	var log strings.Builder
	slog.New(slog.NewJSONHandler(&log, nil)).Info("made", "key", pair)
	if text := fmt.Sprintf("%v %+v %#v %s", pair, pair, &pair, pair) + log.String(); strings.Contains(text, pair.Secret) || !strings.Contains(text, pair.ID) {
		t.Fatalf("a key prints as %s", text)
	}
}

// TestCopyPublicLink copies where anyone can read an object, and says when nobody can.
func TestCopyPublicLink(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 360)
	app.Press("id:object-catalogue 2026.pdf")
	app.WaitFor("id:public-url", 5*time.Second)
	app.Press("label:Copy Public link")
	if want := "https://cdn.example.com/catalogue%202026.pdf"; app.Clipboard != want {
		t.Fatalf("copied %q, not %q", app.Clipboard, want)
	}
	app.Press("id:object-close")
	const pattern = "GET /accounts/{account}/r2/buckets/{bucket}/domains/custom"
	s.Handle(pattern, func(*cftest.Request) cftest.Response { return cftest.Refuse(http.StatusBadRequest, 10001, "Not now.") })
	app.Press("id:object-robots.txt")
	app.WaitFor("text:/Not now/", 5*time.Second)
	s.Handle(pattern, func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{"domains": []any{}}) })
	s.Handle("GET /accounts/{account}/r2/buckets/{bucket}/domains/managed", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"domain": "pub-0113a9e4549cf9b1ff1bf56e04da0cef.r2.dev", "enabled": false})
	})
	app.Press("id:public-retry")
	app.WaitFor("text:The bucket is not public", 5*time.Second)
}

// TestTemporaryLink signs a link, and fills in the key for the next one.
func TestTemporaryLink(t *testing.T) {
	s := cftest.Demo()
	app := openAssets(t, s, 360)
	app.Press("id:object-index.html")
	app.WaitFor("id:object-link", 5*time.Second)
	app.Press("id:object-link")
	app.WaitFor("id:link-form", 5*time.Second)
	app.WaitForGone("id:object-info", 5*time.Second)
	app.Type("id:link-id", pair.ID)
	// A token's own value is what many try.
	app.Type("id:link-secret", "cfat_1234")
	app.WaitFor("text:/token's own value/", 5*time.Second)
	if app.Enabled("id:link-form-submit") {
		t.Fatal("a link can be signed with what is no key")
	}
	app.Clear("id:link-secret")
	app.Type("id:link-secret", pair.Secret)
	app.Press("id:link-life")
	app.Press("id:link-life-3")
	before := len(s.Requests())
	app.Press("id:link-form-submit")
	app.WaitFor("id:link-url", 5*time.Second)
	app.Press("label:Copy Link")
	u, err := url.Parse(app.Clipboard)
	if err != nil || u.Host != account+".r2.cloudflarestorage.com" || u.Path != "/acme-assets/index.html" || u.Query().Get("X-Amz-Expires") != "604800" || !strings.HasPrefix(u.Query().Get("X-Amz-Credential"), pair.ID+"/") {
		t.Fatalf("copied %q", app.Clipboard)
	}
	if says := app.Find("id:link-until").Text; !strings.Contains(says, "download index.html until ") {
		t.Fatalf("the dialog says %q", says)
	}
	if n := len(s.Requests()); n != before {
		t.Fatalf("signing made %d requests", n-before)
	}
	app.Press("id:link-made-close")

	app.Press("id:object-tmp/")
	app.WaitFor("id:object-tmp/été/", 5*time.Second)
	app.Press("id:more")
	app.Press("id:share-upload")
	app.WaitFor("id:upload-link-form", 5*time.Second)
	if app.Enabled("id:upload-link-form-submit") {
		t.Fatal("a link can be made to upload into a folder under no name")
	}
	app.Type("id:upload-link-name", "..")
	app.WaitFor("text:No link can lead to this key", 5*time.Second)
	app.Clear("id:upload-link-name")
	app.Type("id:upload-link-name", "photo 1.jpg")
	app.Press("id:upload-link-form-submit")
	app.WaitFor("id:upload-link-url", 5*time.Second)
	if says := app.Find("id:upload-link-until").Text; !strings.Contains(says, "upload photo 1.jpg with a PUT request") {
		t.Fatalf("the dialog says %q", says)
	}
	app.Press("label:Copy Link")
	if u, err := url.Parse(app.Clipboard); err != nil || u.Path != "/acme-assets/tmp/photo 1.jpg" || u.Query().Get("X-Amz-Expires") != "3600" {
		t.Fatalf("copied %q", app.Clipboard)
	}
}

// typeKey fills in the key pair of the form called name.
func typeKey(app *nsgotest.App, name string) {
	app.Type("id:"+name+"-id", pair.ID)
	app.Type("id:"+name+"-secret", pair.Secret)
}

// TestLinkPhone keeps the dialogs of a link within a phone's window, each control with a label.
func TestLinkPhone(t *testing.T) {
	app := openAssets(t, cftest.Demo(), 360)
	within := func(ids ...string) {
		t.Helper()
		app.Advance(time.Second)
		for _, id := range ids {
			if f := app.Find("id:" + id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
				t.Errorf("%s stands at %v, past a window 360 points wide", id, f)
			}
		}
	}
	app.Press("id:object-catalogue 2026.pdf")
	app.WaitFor("id:public-url", 5*time.Second)
	within("public-url", "object-link")
	app.Press("id:object-link")
	app.WaitFor("id:link-form", 5*time.Second)
	for id, label := range map[string]string{"link-life": "Works for", "link-id": "Access Key ID", "link-secret": "Secret Access Key"} {
		if got := app.Find("id:" + id).Props.Label; got != label {
			t.Errorf("%s is called %q, not %q", id, got, label)
		}
	}
	if !app.Find("id:link-secret").Input.Masked {
		t.Error("the secret shows while it is typed")
	}
	typeKey(app, "link")
	within("link-life", "link-id", "link-secret", "link-form-submit")
	app.Press("id:link-form-submit")
	app.WaitFor("id:link-url", 5*time.Second)
	within("link-until", "link-url", "link-made-close")
}

// TestLookShare hands the public link of an object to another app on a phone, and saves how the button looks, as TestLook does.
func TestLookShare(t *testing.T) {
	if on := nsgotest.Target(); on != "" && on != "ios" && on != "android" {
		t.Skip("only a phone has the button")
	}
	app := start(t, cftest.Demo(), 360, func(e *core.Environment) { e.OS, e.Idiom = core.OSIOS, core.IdiomPhone })
	app.WaitFor("id:bucket-acme-assets", 5*time.Second)
	app.Press("id:bucket-acme-assets")
	app.WaitFor("id:object-sunrise.png", 5*time.Second)
	app.Press("id:object-sunrise.png")
	app.WaitFor("id:public-url", 5*time.Second)
	app.Advance(time.Second)
	if b := app.Find("id:share").Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360 {
		t.Errorf("the button stands at %+v, past a window 360 points wide", b)
	}
	app.Screenshot("share-360")
	app.Press("id:share")
	app.Settle()
	if len(app.Shares) != 1 || app.Shares[0].Text != "https://cdn.example.com/sunrise.png" {
		t.Errorf("the shares are %+v", app.Shares)
	}
}
