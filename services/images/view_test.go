package images_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/images"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait = 10 * time.Second
	back = "label:/^(Back|返回)$/"
	sale = "label:/summer-sale.webp/"
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return images.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

func write(t *testing.T, name, body string) core.File {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return core.File{Name: name, Path: path, Size: int64(len(body))}
}

func stored(t *testing.T, s *cftest.Server) []images.Image {
	t.Helper()
	p, err := images.NewClient(s.Session()).List(t.Context(), cftest.AccountID, images.Query{}, "")
	if err != nil {
		t.Fatal(err)
	}
	return p.Images
}

func names(list []images.Image) string {
	var out []string
	for _, i := range list {
		out = append(out, i.Filename)
	}
	return strings.Join(out, " ")
}

// TestUpload stores two files, one of them again after a failure, without storing the first one twice.
func TestUpload(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:9 of 100,000 images stored", wait)
	app.WaitFor(sale, wait)
	app.Press("id:add")
	if app.Enabled("id:upload-form-submit") {
		t.Fatal("nothing can be uploaded")
	}
	files := []core.File{write(t, "one.gif", gif), write(t, "notes.txt", "no picture")}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return files }
	app.Press("id:choose-files")
	app.WaitFor("text:notes.txt", wait)
	if app.Exists("id:upload-id") {
		t.Fatal("two images can have one ID")
	}
	app.Press("id:upload-form-submit")
	app.WaitFor("id:upload-form-error", wait)
	app.WaitForGone("text:one.gif", wait)
	app.Press("label:Remove notes.txt")
	app.WaitForGone("text:notes.txt", wait)
	files = []core.File{write(t, "two.gif", gif)}
	app.Press("id:choose-files")
	app.WaitFor("text:two.gif", wait)
	app.Press("id:upload-private")
	app.Press("id:upload-form-submit")
	app.WaitForGone("id:upload-form", wait)
	app.WaitFor("label:/^two.gif.*Private/", wait)
	app.WaitFor("text:11 of 100,000 images stored", wait)
	if got := names(stored(t, s)); !strings.HasPrefix(got, "two.gif one.gif summer-sale.webp") {
		t.Fatalf("stored %s", got)
	}
}

// TestUploadAddress stores what is at an address under an ID of its own, which a private image cannot have.
func TestUploadAddress(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(sale, wait)
	app.Press("id:add")
	app.Press("id:from-address")
	app.Type("id:upload-address", "example.com/cat.jpg")
	if app.Enabled("id:upload-form-submit") {
		t.Fatal("what is no address can be sent")
	}
	app.Clear("id:upload-address")
	app.Type("id:upload-address", "https://example.com/cat.jpg")
	app.Type("id:upload-id", "pets/cat")
	app.Press("id:upload-private")
	app.WaitFor("text:/cannot have an ID of its own/", wait)
	if app.Enabled("id:upload-form-submit") {
		t.Fatal("a private image can have an ID of its own")
	}
	app.Press("id:upload-private")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:upload-form-submit") })
	app.Press("id:upload-form-submit")
	app.WaitFor("id:image-pets/cat", wait)
}

// TestUploadName has Cloudflare fetch from a site by a name that is not ASCII as browsers do.
func TestUploadName(t *testing.T) {
	s := cftest.Demo()
	sent := ""
	s.Handle("POST /accounts/{account}/images/v1", func(r *cftest.Request) cftest.Response {
		sent = string(r.Body)
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(sale, wait)
	app.Press("id:add")
	app.Press("id:from-address")
	app.Type("id:upload-address", "https://bücher.example/cat.jpg")
	app.Press("id:upload-form-submit")
	app.WaitFor("id:upload-form-error", wait)
	if !strings.Contains(sent, "https://xn--bcher-kva.example/cat.jpg") {
		t.Errorf("Cloudflare is sent %s", sent)
	}
}

func TestDrop(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(sale, wait)
	f := write(t, "dropped.gif", gif)
	// A path of Windows begins with its drive, and its URL's with a slash before that.
	app.DropFiles("id:drop", (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(f.Path), "/")}).String())
	app.WaitFor("text:dropped.gif", wait)
	app.Press("id:upload-form-submit")
	app.WaitFor("label:/^dropped.gif/", wait)
}

// TestTooLarge says which file is larger than Images takes before anything is sent.
func TestTooLarge(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(sale, wait)
	app.Press("id:add")
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "poster.png", Path: "/nowhere", Size: images.MaxFile + 1}}
	}
	app.Press("id:choose-files")
	app.WaitFor("text:/^Larger than/", wait)
	if app.Enabled("id:upload-form-submit") {
		t.Fatal("a file over the limit can be sent")
	}
}

func TestSearch(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(sale, wait)
	app.Type("id:search", "desk")
	app.WaitForGone(sale, wait)
	app.WaitFor("label:/^standing-desk.jpg/", wait)
	app.WaitFor("label:/^desk-lamp.jpg/", wait)
	app.Clear("id:search")
	app.Press("id:filter")
	app.Type("id:filter-creator", "people")
	app.Press("id:filter-form-submit")
	app.WaitForGone(sale, wait)
	app.WaitFor("label:/^team-photo.jpg/", wait)
	app.Press("id:filter")
	app.Type("id:filter-field", "album")
	app.Type("id:filter-value", "nothing")
	app.Press("id:filter-form-submit")
	app.WaitFor("id:no-match", wait)
}

// TestMore goes on past the first page as the list is scrolled, and asks before a search does.
func TestMore(t *testing.T) {
	s := cftest.Demo()
	asked := 0
	s.Handle("GET /accounts/{account}/images/v2", func(r *cftest.Request) cftest.Response {
		asked++
		first := 0
		_, _ = fmt.Sscan(r.URL.Query().Get("continuation_token"), &first)
		list := []any{}
		for n := range 200 {
			list = append(list, map[string]any{"id": fmt.Sprintf("n%d", first+n), "filename": fmt.Sprintf("n%d.png", first+n), "variants": []string{}})
		}
		return cftest.Result(map[string]any{"images": list, "continuation_token": fmt.Sprint(first + 200)})
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("id:image-n0", wait)
	app.Type("id:search", "n39")
	app.WaitFor("text:Searched 200 images so far", wait)
	app.WaitFor("id:image-n39", wait)
	if asked != 1 {
		t.Fatalf("the search asked for %d pages by itself", asked)
	}
	app.Press("id:search-more")
	app.WaitFor("text:Searched 400 images so far", wait)
	app.WaitFor("id:image-n399", wait)
}

// TestImage edits an image, which gets another ID as it becomes private, and deletes it.
func TestImage(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(sale, wait)
	app.Press(sale)
	app.WaitFor("id:image-page", wait)
	app.WaitFor("text:/imagedelivery.net.*thumbnail/", wait)
	app.Press("label:Copy thumbnail")
	if !strings.HasSuffix(app.Clipboard, "/thumbnail") {
		t.Fatalf("copied %q", app.Clipboard)
	}
	old := stored(t, s)[0].ID
	app.Press("id:edit")
	app.WaitFor("id:image-form", wait)
	if app.Enabled("id:image-form-submit") {
		t.Fatal("an image nobody changed can be saved")
	}
	app.Clear("id:image-metadata")
	app.Type("id:image-metadata", `["no object"]`)
	app.WaitFor("text:/JSON object/", wait)
	app.Clear("id:image-metadata")
	app.Type("id:image-metadata", `{"album": "winter"}`)
	app.Press("id:image-private")
	app.WaitFor("id:new-id", wait)
	app.Press("id:image-form-submit")
	app.WaitForGone("id:image-form", wait)
	app.WaitFor("id:needs-signature", wait)
	got := stored(t, s)[0]
	if got.ID == old || !got.Private || string(got.Metadata) != `{"album":"winter"}` || got.Creator != "design" {
		t.Fatalf("the image is now %+v", got)
	}
	app.WaitFor("text:"+got.ID+" >> nth=0", wait)
	app.Press("id:image-page >> id:more")
	app.Press("id:delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:image-page", wait)
	app.WaitForGone(sale, wait)
}

// TestEditStale overwrites nothing that was changed elsewhere while the page was open.
func TestEditStale(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(sale, wait)
	app.Press(sale)
	app.WaitFor("id:image-page", wait)
	app.Press("id:edit")
	app.Clear("id:image-creator")
	app.Type("id:image-creator", "marketing")
	other := "sales"
	if _, err := images.NewClient(s.Session()).Edit(t.Context(), cftest.AccountID, stored(t, s)[0].ID, images.Change{Creator: &other}); err != nil {
		t.Fatal(err)
	}
	app.Press("id:image-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	if got := stored(t, s)[0].Creator; got != "sales" {
		t.Fatalf("the creator is now %s", got)
	}
}

// TestEditLost loads the list again too when the answer to a change is lost: the image may have another ID by now.
func TestEditLost(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(sale, wait)
	app.Press(sale)
	app.WaitFor("id:image-page", wait)
	s.Handle("PATCH /accounts/{account}/images/v1/{image}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
	})
	app.Press("id:edit")
	app.WaitFor("id:image-form", wait)
	app.Press("id:image-private")
	app.Press("id:image-form-submit")
	app.WaitFor("id:image-form-error", wait)
	lists := func() (n int) {
		for _, r := range s.Requests() {
			if strings.Contains(r, "/images/v2") {
				n++
			}
		}
		return n
	}
	before := lists()
	app.Press("id:image-form-cancel")
	app.WaitForGone("id:image-form", wait)
	app.WaitUntil(wait, func() bool { return lists() > before })
}

func TestVariants(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(sale, wait)
	app.Press("id:tab-variants")
	app.WaitFor("id:variant-thumbnail", wait)
	app.Press("id:add")
	app.Type("id:variant-name", "square")
	app.Press("id:variant-form-submit")
	app.WaitFor("id:variant-square", wait)
	app.Press("id:variant-square")
	app.WaitFor("id:variant-form", wait)
	if app.Enabled("id:variant-form-submit") {
		t.Fatal("a variant nobody changed can be saved")
	}
	app.Press("id:variant-open")
	app.Press("id:variant-form-submit")
	app.WaitForGone("id:variant-form", wait)
	app.WaitFor("id:variant-square >> text:For everyone", wait)
	app.Press("id:variant-square")
	app.Press("id:delete-variant")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "square")
	app.Press("id:confirm-action")
	app.WaitForGone("id:variant-square", wait)
	app.Press("id:variant-public")
	app.WaitFor("id:variant-form", wait)
	if app.Exists("id:delete-variant") {
		t.Fatal("the public variant can be deleted")
	}
}

// TestNoStorage says in words that the account's plan stores no images, and offers no upload.
func TestNoStorage(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/images/v1/stats", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"count": map[string]any{"current": 0, "allowed": 0}})
	})
	s.Handle("GET /accounts/{account}/images/v2", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 5403, "The given account is not valid or is not authorized to access this service")
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("id:no-storage", wait)
	if app.Exists("id:add") {
		t.Fatal("images can be uploaded")
	}
}

// counting counts the pictures that Transport is asked for.
type counting struct {
	http.RoundTripper
	pictures *atomic.Int64
}

func (c counting) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "imagedelivery.net" {
		c.pictures.Add(1)
	}
	return c.RoundTripper.RoundTrip(r)
}

// TestRefresh leaves the pictures that show as they are when only the numbers change.
func TestRefresh(t *testing.T) {
	s := cftest.Demo()
	stats := 0
	var pictures atomic.Int64
	s.Handle("GET /accounts/{account}/images/v1/stats", func(*cftest.Request) cftest.Response {
		stats++
		return cftest.Result(map[string]any{"count": map[string]any{"current": 8 + stats, "allowed": 100_000}})
	})
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		client := &http.Client{Transport: counting{s, &pictures}}
		return images.View{Session: session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4/", HTTPClient: client}), AccountID: cftest.AccountID}
	}, nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor(sale, wait)
	app.WaitFor("text:/^9 of/", wait)
	app.WaitUntil(wait, func() bool { return pictures.Load() > 0 })
	// settled is how many pictures were asked for once no more are.
	settled := func() int64 {
		for {
			n := pictures.Load()
			app.Advance(time.Second)
			time.Sleep(100 * time.Millisecond)
			if pictures.Load() == n {
				return n
			}
		}
	}
	before := settled()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("text:/^10 of/", wait)
	app.WaitUntil(wait, func() bool {
		n := 0
		for _, r := range s.Requests() {
			if strings.HasPrefix(r, "GET ") && strings.HasSuffix(r, "/images/v1/variants") {
				n++
			}
		}
		return n == 2
	})
	if now := settled(); now != before {
		t.Errorf("%d pictures were asked for again", now-before)
	}
}

// TestNumbersMissing shows the images of an account whose numbers Cloudflare leaves out.
func TestNumbersMissing(t *testing.T) {
	for _, answer := range []any{map[string]any{}, map[string]any{"count": nil}, map[string]any{"count": map[string]any{"current": nil, "allowed": nil}}} {
		s := cftest.Demo()
		s.Handle("GET /accounts/{account}/images/v1/stats", func(*cftest.Request) cftest.Response { return cftest.Result(answer) })
		app := start(t, s.Session(), 900, "en-US", false)
		app.WaitFor(sale, wait)
		app.Advance(time.Second)
		if app.Exists("id:no-storage") || app.Exists("id:usage") || !app.Exists("id:add") {
			t.Errorf("%v hides the images", answer)
		}
	}
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	const list = "GET /accounts/{account}/images/v2"
	s.Handle(list, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	// An answer with holes in it is an empty list.
	s.Handle(list, func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{"images": nil}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

// TestReadOnly shows everything and offers no change.
func TestReadOnly(t *testing.T) {
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		// As the console does for such a session.
		kit.ReadOnlyKey.Provide(cx, true)
		s := cftest.Demo()
		return images.View{Session: session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4/", HTTPClient: &http.Client{Transport: s}, ReadOnly: true}), AccountID: cftest.AccountID}
	}, nsgotest.Size(900, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor(sale, wait)
	if app.Exists("id:add") {
		t.Error("images can be uploaded")
	}
	app.Press("id:tab-variants")
	app.WaitFor("id:variant-thumbnail", wait)
	if app.Exists("id:add") {
		t.Error("variants can be added")
	}
	app.Press("id:tab-images")
	app.WaitFor(sale, wait)
	app.Press(sale)
	app.WaitFor("id:image-page", wait)
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 360, "zh-Hans", false)
	app.WaitFor(sale, wait)
	// Two images stand side by side.
	a, b := app.Find("label:/^summer-sale.webp/").Frame, app.Find("label:/^id-card-front.jpg/").Frame
	if a.Origin.Y != b.Origin.Y || b.Origin.X+b.Size.Width > 360 || a.Size.Width < 140 {
		t.Fatalf("the images stand at %+v and %+v", a, b)
	}
	app.Press("label:/^id-card-front.jpg/")
	app.WaitFor("id:needs-signature", wait)
	app.WaitFor("text:/imagedelivery.net.*hero/", wait)
	if f := app.Find("text:/imagedelivery.net.*hero/").Frame; f.Origin.X+f.Size.Width > 360 {
		t.Fatalf("an address goes past the edge: %+v", f)
	}
}

// TestMetadataOrder says that nothing changed when the same fields come in another order.
func TestMetadataOrder(t *testing.T) {
	s := cftest.Demo()
	list := stored(t, s)
	at := slices.IndexFunc(list, func(i images.Image) bool { return i.Filename == "standing-desk.jpg" })
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("id:image-"+list[at].ID, wait)
	app.Press("id:image-" + list[at].ID)
	app.WaitFor("id:image-page", wait)
	app.Press("id:edit")
	app.Clear("id:image-metadata")
	other, _ := json.Marshal(map[string]string{"sku": "DESK-40", "album": "products"})
	app.Type("id:image-metadata", "  "+string(other))
	app.WaitUntil(wait, func() bool { return strings.Contains(app.Find("id:image-metadata").Text+string(other), "sku") })
	if app.Enabled("id:image-form-submit") {
		t.Fatal("the same metadata can be saved")
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {360, "en-US", false}, "dark-": {900, "en-US", true}, "zh-": {900, "zh-Hans", false}, "zh-phone-": {360, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			app := start(t, s.Session(), look.width, look.locale, look.dark)
			shot := func(of string) {
				app.Advance(time.Second)
				app.Screenshot(name + of)
			}
			app.WaitFor(sale, wait)
			shot("images")
			app.PickFiles = func(nsgotest.FilePick) []core.File {
				return []core.File{{Name: "harbour-at-dawn.jpg", Path: "/a", Size: 2_400_000}, {Name: "poster-print.tiff", Path: "/b", Size: 38_000_000}}
			}
			app.Press("id:add")
			app.Press("id:choose-files")
			app.WaitFor("text:poster-print.tiff", wait)
			shot("images-upload")
			app.Press("id:upload-form-cancel")
			app.WaitForGone("id:upload-form", wait)
			app.Press(sale)
			app.WaitFor("text:/imagedelivery.net.*hero/", wait)
			shot("image")
			app.Press("id:edit")
			app.WaitFor("id:image-form", wait)
			shot("image-edit")
			app.Press("id:image-form-cancel")
			app.WaitForGone("id:image-form", wait)
			app.Press(back)
			app.WaitForGone("id:image-page", wait)
			app.Press("id:tab-variants")
			app.WaitFor("id:variant-thumbnail", wait)
			shot("image-variants")
			app.Press("id:variant-thumbnail")
			app.WaitFor("id:variant-form", wait)
			shot("image-variant")
		})
	}
}
