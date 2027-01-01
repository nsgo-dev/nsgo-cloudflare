package stream_test

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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
	"github.com/nsgo-dev/nsgo-cloudflare/services/stream"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait   = 10 * time.Second
	back   = "label:/^(Back|返回)$/"
	launch = "id:video >> label:/^Product launch/"
	studio = "id:input >> label:/^Studio A/"
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return stream.View{Session: s, AccountID: cftest.AccountID} },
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

func stored(t *testing.T, s *cftest.Server, search string) []stream.Video {
	t.Helper()
	p, err := stream.NewClient(s.Session()).List(t.Context(), cftest.AccountID, stream.Query{Search: search}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p.Videos
}

// TestUploadFile stores a file under a name of its own, for signed addresses, and refuses one that takes tus.
func TestUploadFile(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:/ of 1,000 minutes stored/", wait)
	app.WaitFor(launch, wait)
	app.Press("id:add")
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "film.mov", Path: "/nowhere", Size: stream.MaxFile + 1}}
	}
	app.Press("id:choose-file")
	app.WaitFor("text:/go up in parts/", wait)
	if app.Enabled("id:upload-form-submit") {
		t.Fatal("a file over the limit can be sent")
	}
	f := write(t, "clip.mp4", "moving pictures")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{f} }
	app.Press("id:choose-file")
	app.WaitForGone("text:/go up in parts/", wait)
	app.Type("id:upload-name", "Office party")
	app.Press("id:upload-signed")
	app.Press("id:upload-form-submit")
	app.WaitForGone("id:upload-form", wait)
	app.WaitFor("id:video >> label:/^Office party/", wait)
	if got := stored(t, s, "party"); len(got) != 1 || !got[0].Signed {
		t.Fatalf("stored %+v", got)
	}
}

// gate holds back requests to Hold until open is closed.
type gate struct {
	http.RoundTripper
	hold func(*http.Request) bool
	held chan struct{}
	open chan struct{}
}

func (g gate) RoundTrip(r *http.Request) (*http.Response, error) {
	if g.hold(r) {
		select {
		case g.held <- struct{}{}:
		default:
		}
		select {
		case <-g.open:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return g.RoundTripper.RoundTrip(r)
}

// TestUploadClosed limits who may watch an uploaded video though its dialog was closed before that was done.
func TestUploadClosed(t *testing.T) {
	s := cftest.Demo()
	g := gate{s, func(r *http.Request) bool {
		return r.Method == http.MethodPost && regexp.MustCompile("/stream/[0-9a-f]+$").MatchString(r.URL.Path)
	}, make(chan struct{}, 1), make(chan struct{})}
	app := start(t, session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4/", HTTPClient: &http.Client{Transport: g}}), 900, "en-US", false)
	app.WaitFor(launch, wait)
	f := write(t, "clip.mp4", "moving pictures")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{f} }
	app.Press("id:add")
	app.Press("id:choose-file")
	app.WaitFor("text:/^clip.mp4, /", wait)
	app.Press("id:upload-signed")
	app.Press("id:upload-form-submit")
	app.WaitUntil(wait, func() bool { return len(g.held) > 0 })
	app.Press("id:upload-form-cancel")
	app.WaitForGone("id:upload-form", wait)
	close(g.open)
	app.WaitUntil(wait, func() bool { got := stored(t, s, "clip"); return len(got) == 1 && got[0].Signed })
}

// TestUploadUnset says that a video is there without its name and limits, which a second upload would not mend.
func TestUploadUnset(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/stream/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	f := write(t, "clip.mp4", "moving pictures")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{f} }
	app.Press("id:add")
	app.Press("id:choose-file")
	app.WaitFor("text:/^clip.mp4, /", wait)
	app.Press("id:upload-signed")
	app.Press("id:upload-form-submit")
	app.WaitForGone("id:upload-form", wait)
	app.WaitFor("text:/who may watch it are not set.*lacks the permission/", wait)
}

// TestUploadUnsetOnce says so once, of the video it is true of, when another upload goes on meanwhile.
func TestUploadUnsetOnce(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/stream/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	hold := func(next http.RoundTripper, path string, on *atomic.Bool) gate {
		return gate{next, func(r *http.Request) bool {
			return on.Load() && r.Method == http.MethodPost && regexp.MustCompile(path).MatchString(r.URL.Path)
		}, make(chan struct{}, 1), make(chan struct{})}
	}
	var always, second atomic.Bool
	always.Store(true)
	settings := hold(s, "/stream/[0-9a-f]+$", &always)
	upload := hold(settings, "/stream$", &second)
	app := start(t, session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4/", HTTPClient: &http.Client{Transport: upload}}), 900, "en-US", false)
	app.WaitFor(launch, wait)
	f := write(t, "clip.mp4", "moving pictures")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{f} }
	send := func(signed bool) {
		app.Press("id:add")
		app.Press("id:choose-file")
		app.WaitFor("text:/^clip.mp4, /", wait)
		if signed {
			app.Press("id:upload-signed")
		}
		app.Press("id:upload-form-submit")
	}
	send(true)
	app.WaitUntil(wait, func() bool { return len(settings.held) > 0 })
	app.Press("id:upload-form-cancel")
	app.WaitForGone("id:upload-form", wait)
	second.Store(true)
	send(false)
	app.WaitUntil(wait, func() bool { return len(upload.held) > 0 })
	close(settings.open)
	const unset = "text:/who may watch it are not set/"
	app.WaitFor(unset, wait)
	app.WaitUntil(time.Minute, func() bool { return !app.Exists(unset) })
	close(upload.open)
	app.WaitForGone("id:upload-form", wait)
	app.WaitUntil(wait, func() bool { return len(stored(t, s, "clip")) == 2 })
	app.Advance(time.Second)
	if app.Exists(unset) {
		t.Error("the second video is said to lack what it never asked for")
	}
}

// TestFollows goes on asking for a video that is encoded once the user refreshes after a failure.
func TestFollows(t *testing.T) {
	s := cftest.Demo()
	asked := 0
	s.Handle("GET /accounts/{account}/stream/{id}", func(r *cftest.Request) cftest.Response {
		state := "inprogress"
		switch asked++; {
		case asked == 2:
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		case asked > 3:
			state = "ready"
		}
		return cftest.Result(map[string]any{"uid": r.PathValue("id"), "meta": map[string]any{"name": "Customer story"}, "status": map[string]any{"state": state}})
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("id:video >> label:/^Customer story/", wait)
	app.Press("id:video >> label:/^Customer story/")
	app.WaitUntil(time.Minute, func() bool { return asked >= 2 })
	app.Advance(time.Second)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:video-page >> id:refresh") })
	app.Press("id:video-page >> id:refresh")
	app.WaitUntil(time.Minute, func() bool { return app.Exists("id:video-page >> text:Ready") })
}

// TestUploadAddress has Cloudflare fetch a video, and its page follow it until it can be watched.
func TestUploadAddress(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press("id:add")
	app.Press("id:from-address")
	app.Type("id:upload-address", "example.com/a.mp4")
	if app.Enabled("id:upload-form-submit") {
		t.Fatal("what is no address can be sent")
	}
	app.Clear("id:upload-address")
	app.Type("id:upload-address", "https://example.com/welcome.mp4")
	app.Press("id:upload-form-submit")
	app.WaitForGone("id:upload-form", wait)
	app.WaitFor("id:video >> label:/^welcome.mp4.*Downloading/", wait)
	app.Press("id:video >> label:/^welcome.mp4/")
	app.WaitFor("id:video-page", wait)
	app.WaitUntil(time.Minute, func() bool { return app.Exists("id:video-page >> text:Ready") })
	app.WaitFor("id:addresses", wait)
	app.WaitFor("text:1:34", wait)
}

// TestUploadName has Cloudflare fetch from a site by a name that is not ASCII as browsers do.
func TestUploadName(t *testing.T) {
	s := cftest.Demo()
	sent := ""
	s.Handle("POST /accounts/{account}/stream/copy", func(r *cftest.Request) cftest.Response {
		sent = string(r.Body)
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press("id:add")
	app.Press("id:from-address")
	app.Type("id:upload-address", "https://bücher.example/welcome.mp4")
	app.Press("id:upload-form-submit")
	app.WaitFor("id:upload-form-error", wait)
	if !strings.Contains(sent, "https://xn--bcher-kva.example/welcome.mp4") {
		t.Errorf("Cloudflare is sent %s", sent)
	}
}

func TestDrop(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	f := write(t, "dropped.mp4", "moving pictures")
	// A path of Windows begins with its drive, and its URL's with a slash before that.
	app.DropFiles("id:drop", (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(f.Path), "/")}).String())
	app.WaitFor("text:/^dropped.mp4, /", wait)
	app.Press("id:upload-form-submit")
	app.WaitFor("id:video >> label:/^dropped.mp4/", wait)
}

// TestSearch asks Cloudflare, as the account may have more videos than are loaded.
func TestSearch(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Type("id:search", "desk")
	app.WaitForGone(launch, wait)
	app.WaitFor("id:video >> label:/^Standing desk assembly/", wait)
	app.Clear("id:search")
	app.Type("id:search", "nothing like it")
	app.WaitFor("id:no-match", wait)
}

// TestVideo limits who can watch a video, makes an address for it, and deletes it.
func TestVideo(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press(launch)
	app.WaitFor("id:addresses", wait)
	app.Press("label:Copy Embed code")
	if !strings.HasPrefix(app.Clipboard, "<iframe src=\"https://customer-") {
		t.Fatalf("copied %q", app.Clipboard)
	}
	app.Press("id:edit")
	app.WaitFor("id:video-form", wait)
	if app.Enabled("id:video-form-submit") {
		t.Fatal("a video nobody changed can be saved")
	}
	app.Clear("id:video-name")
	app.Type("id:video-name", "Winter launch")
	app.Press("id:video-signed")
	// Nobody needs to enter what is typed.
	app.Type("id:video-origins", "https://Example.com/videos")
	app.Press("id:video-form-submit")
	app.WaitForGone("id:video-form", wait)
	app.WaitFor("id:video-page >> text:example.com", wait)
	app.WaitFor("text:Only signed addresses show it.", wait)
	if app.Exists("label:Copy HLS") {
		t.Fatal("an address that opens nothing is offered")
	}
	app.Press("id:sign")
	app.Press("id:sign-form-submit")
	app.WaitForGone("id:sign-form", wait)
	app.WaitFor("label:Copy HLS", wait)
	// These do not open the download, whose address waits for some that do.
	app.WaitFor("text:/Needs a signed address/", wait)
	if app.Exists("label:Copy Video (MP4)") {
		t.Fatal("an address of the download is offered that opens nothing")
	}
	app.Press("id:sign")
	app.Press("id:sign-downloads")
	app.Press("id:sign-form-submit")
	app.WaitForGone("id:sign-form", wait)
	app.WaitFor("label:Copy Video (MP4)", wait)
	app.ScrollIntoView("id:download-video")
	app.Press("label:Copy Video (MP4)")
	if !strings.Contains(app.Clipboard, "/eyJ") || !strings.HasSuffix(app.Clipboard, "/downloads/default.mp4") {
		t.Fatalf("copied %q", app.Clipboard)
	}
	app.ScrollIntoView("label:Copy HLS")
	app.Press("label:Copy HLS")
	got := stored(t, s, "Winter")[0]
	if !got.Signed || strings.Contains(app.Clipboard, got.ID) || !strings.HasSuffix(app.Clipboard, "/manifest/video.m3u8") {
		t.Fatalf("copied %s of %+v", app.Clipboard, got)
	}
	app.Press("id:video-page >> id:more")
	if app.Exists("id:watch") {
		t.Fatal("the page of a video that takes a signature is offered")
	}
	app.Press("id:delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:video-page", wait)
	app.WaitForGone("id:video >> label:/^Winter launch/", wait)
}

// TestOriginNames allows a site whose name is not ASCII by the Punycode that browsers name it in.
func TestOriginNames(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press(launch)
	app.WaitFor("id:addresses", wait)
	app.Press("id:edit")
	app.WaitFor("id:video-form", wait)
	app.Type("id:video-origins", "https://bücher.example:8443/videos")
	app.Press("id:video-form-submit")
	app.WaitForGone("id:video-form", wait)
	if got := stored(t, s, "Product launch"); len(got) != 1 || !slices.Contains(got[0].Origins, "xn--bcher-kva.example:8443") {
		t.Fatalf("stored %+v", got)
	}
}

// TestEditStale overwrites nothing that was changed elsewhere while the page was open.
func TestEditStale(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press(launch)
	app.WaitFor("id:addresses", wait)
	app.Press("id:edit")
	app.Clear("id:video-name")
	app.Type("id:video-name", "Mine")
	if _, err := stream.NewClient(s.Session()).Edit(t.Context(), cftest.AccountID, stored(t, s, "launch")[0].ID, func(v *stream.Video) error { v.Name = "Theirs"; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("id:video-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	if len(stored(t, s, "Theirs")) != 1 {
		t.Fatal("the other change is lost")
	}
}

func TestCaptionsAndDownloads(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press(launch)
	app.WaitFor("id:caption-en", wait)
	app.Press("id:add-captions")
	app.WaitFor("id:caption-form", wait)
	app.Press("id:caption-form-submit")
	// The video has English ones already.
	app.WaitFor("text:/already exists/", wait)
	app.Press("id:caption-from-file")
	app.Type("id:caption-language", "not a tag")
	app.WaitFor("text:/such as en or zh-Hans/", wait)
	app.Clear("id:caption-language")
	app.Type("id:caption-language", "de")
	app.WaitFor("id:caption-replaces", wait)
	app.Clear("id:caption-language")
	app.Type("id:caption-language", "fr")
	app.WaitForGone("id:caption-replaces", wait)
	f := write(t, "launch.fr.vtt", "WEBVTT\n")
	app.PickFiles = func(nsgotest.FilePick) []core.File { return []core.File{f} }
	app.Press("id:caption-file")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:caption-form-submit") })
	app.Press("id:caption-form-submit")
	app.WaitFor("id:caption-fr", wait)
	app.ScrollIntoView("id:caption-fr")
	app.Press("id:caption-fr >> id:caption-delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:caption-fr", wait)

	app.ScrollIntoView("id:download-audio")
	app.Press("id:download-audio-create")
	app.WaitUntil(time.Minute, func() bool { return app.Exists("label:Copy Audio only (M4A)") })
	app.Press("label:Copy Audio only (M4A)")
	if !strings.HasSuffix(app.Clipboard, "/downloads/audio.m4a") {
		t.Fatalf("copied %q", app.Clipboard)
	}
}

// TestLive creates a live input, shows its keys when asked, gives it new ones and deletes it.
func TestLive(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press("id:tab-live")
	app.WaitFor(studio, wait)
	app.Press("id:add")
	app.Type("id:input-name", "Hall")
	app.Press("id:input-expires")
	app.WaitFor("id:input-days", wait)
	app.Press("id:input-form-submit")
	app.WaitFor("id:input-page", wait)
	app.WaitFor("id:rtmps-key", wait)
	list, _, err := stream.NewClient(s.Session()).Inputs(t.Context(), cftest.AccountID)
	if err != nil || len(list) != 3 || list[0].Name != "Hall" || list[0].KeepDays != 30 {
		t.Fatalf("the inputs are %+v, %v", list, err)
	}
	i, err := stream.NewClient(s.Session()).Input(t.Context(), cftest.AccountID, list[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if app.Exists("text:" + i.RTMPS.Key) {
		t.Fatal("a key shows before anyone asked")
	}
	app.Press("id:reveal")
	app.WaitFor("text:"+i.RTMPS.Key, wait)
	app.Press("id:copy-rtmps-key")
	if app.Clipboard != i.RTMPS.Key {
		t.Fatal("something else is copied")
	}
	app.Press("id:input-page >> id:more")
	app.Press("id:rotate")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("text:"+i.RTMPS.Key, wait)
	app.Press("id:edit")
	app.WaitFor("id:input-form", wait)
	app.Press("id:input-enabled")
	app.Press("id:input-form-submit")
	app.WaitForGone("id:input-form", wait)
	app.WaitFor("id:input-page >> text:Disabled", wait)
	app.Press("id:input-page >> id:more")
	app.Press("id:delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:input-page", wait)
	app.WaitForGone("id:input >> label:/^Hall/", wait)
}

// TestRecordings leads from a live input to what was broadcast to it.
func TestRecordings(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press("id:tab-live")
	app.WaitFor(studio, wait)
	app.Press(studio)
	app.WaitFor("text:Connected", wait)
	app.WaitFor("id:recordings", wait)
	app.ScrollIntoView("id:recordings")
	app.Press("id:recordings >> label:/^Studio A 25 Nov/")
	app.WaitFor("id:video-page", wait)
	app.WaitFor("text:1:30:00", wait)
}

// TestOlder goes on from the hundred broadcasts that one request brings.
func TestOlder(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/stream", func(r *cftest.Request) cftest.Response {
		q := r.URL.Query()
		if q.Get("live_input_id") == "" {
			return cftest.Result([]any{map[string]any{"uid": "other", "meta": map[string]any{"name": "Product launch"}}})
		}
		at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		if q.Get("end") != "" {
			return cftest.Result([]any{map[string]any{"uid": "first", "created": at.Add(-time.Hour)}})
		}
		if q.Get("limit") != "100" {
			t.Errorf("it asks for %q broadcasts", q.Get("limit"))
		}
		list := make([]any, 100)
		for i := range list {
			list[i] = map[string]any{"uid": fmt.Sprint("b", i), "created": at.Add(time.Duration(100-i) * time.Minute)}
		}
		return cftest.Result(list)
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press("id:tab-live")
	app.WaitFor(studio, wait)
	app.Press(studio)
	app.WaitFor("id:older", wait)
	app.ScrollIntoView("id:older")
	app.Press("id:older")
	app.WaitFor("id:recording-first", wait)
	app.WaitForGone("id:older", wait)
}

// TestInputUnsure loads a live input again when the answer to its change is lost, and opens no page of one that was made without an answer.
func TestInputUnsure(t *testing.T) {
	s := cftest.Demo()
	c := stream.NewClient(s.Session())
	// Not every input has a name, and it needs none to be changed.
	bare, err := c.CreateInput(t.Context(), cftest.AccountID, stream.Input{Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor(launch, wait)
	app.Press("id:tab-live")
	app.WaitFor("id:input-"+bare.ID, wait)
	app.Press("id:input-" + bare.ID)
	app.WaitFor("id:input-page >> text:Enabled", wait)
	app.Press("id:edit")
	app.WaitFor("id:input-form", wait)
	app.Press("id:input-enabled")
	s.Handle("PUT /accounts/{account}/stream/live_inputs/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadGateway, 502, "Bad gateway")
	})
	s.Handle("GET /accounts/{account}/stream/live_inputs/{id}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"uid": bare.ID, "enabled": true, "recording": map[string]any{"mode": "off"}, "deleteRecordingAfterDays": 77})
	})
	app.Press("id:input-form-submit")
	app.WaitFor("id:input-form-error", wait)
	app.Press("id:input-form-cancel")
	app.WaitForGone("id:input-form", wait)
	app.WaitFor("text:After 77 days", wait)
	app.Press("id:input-page >> " + back)
	app.WaitForGone("id:input-page", wait)
	s.Handle("POST /accounts/{account}/stream/live_inputs", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	app.Press("id:add")
	app.WaitFor("id:input-form", wait)
	app.Type("id:input-name", "Hall")
	app.Press("id:input-form-submit")
	app.WaitForGone("id:input-form", wait)
	app.Advance(time.Second)
	if app.Exists("id:input-page") {
		t.Error("the page of nothing opens")
	}
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	const list = "GET /accounts/{account}/stream"
	s.Handle(list, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	// An answer with holes in it still shows.
	s.Handle(list, func(*cftest.Request) cftest.Response {
		return cftest.Result([]any{map[string]any{"uid": "bare"}, map[string]any{"uid": "null", "meta": nil, "status": nil, "playback": nil, "input": nil, "allowedOrigins": nil}})
	})
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:video-bare", wait)
	app.WaitFor("id:video-null", wait)
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 360, "zh-Hans", false)
	app.WaitFor(launch, wait)
	if f := app.Find(launch).Frame; f.Origin.X+f.Size.Width > 360 {
		t.Fatalf("a video goes past the edge: %+v", f)
	}
	app.Press(launch)
	app.WaitFor("id:addresses", wait)
	if f := app.Find("text:/^https:.*video.m3u8/").Frame; f.Origin.X+f.Size.Width > 360 {
		t.Fatalf("an address goes past the edge: %+v", f)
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
			app := start(t, cftest.Demo().Session(), look.width, look.locale, look.dark)
			shot := func(of string) {
				app.Advance(time.Second)
				app.Screenshot(name + of)
			}
			app.WaitFor(launch, wait)
			shot("stream")
			app.PickFiles = func(nsgotest.FilePick) []core.File {
				return []core.File{{Name: "annual-meeting.mov", Path: "/a", Size: 1_400_000_000}}
			}
			app.Press("id:add")
			app.Press("id:choose-file")
			app.WaitFor("text:/^annual-meeting.mov/", wait)
			shot("stream-upload")
			app.Press("id:upload-form-cancel")
			app.WaitForGone("id:upload-form", wait)
			app.Press(launch)
			app.WaitFor("id:caption-en", wait)
			app.WaitFor("id:download-video", wait)
			shot("stream-video")
			app.ScrollIntoView("id:download-audio")
			shot("stream-video-files")
			app.Press("id:edit")
			app.WaitFor("id:video-form", wait)
			shot("stream-video-edit")
			app.Press("id:video-form-cancel")
			app.WaitForGone("id:video-form", wait)
			app.Press(back)
			app.WaitForGone("id:video-page", wait)
			app.Press("id:tab-live")
			app.WaitFor(studio, wait)
			shot("stream-inputs")
			app.Press(studio)
			app.WaitFor("id:recordings", wait)
			shot("stream-input")
			app.Press("id:edit")
			app.WaitFor("id:input-form", wait)
			shot("stream-input-edit")
		})
	}
}
