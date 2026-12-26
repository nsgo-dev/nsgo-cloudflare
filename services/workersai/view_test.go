package workersai_test

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// TestMain sets an app's catalog, whose languages are the ones the words choose from.
func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

func startSession(t *testing.T, s *session.Session, width core.Points, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return workersai.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: dark}))
}

// open starts the view and opens the model called name.
func open(t *testing.T, s *cftest.Server, width core.Points, name string) *nsgotest.App {
	t.Helper()
	app := startSession(t, s.Session(), width, false)
	app.WaitFor("id:search", wait)
	app.Type("id:search", name)
	row := "id:model >> text:" + name + " >> nth=0"
	app.WaitFor(row, wait)
	app.Press(row)
	app.WaitForGone("id:search", wait)
	app.WaitForGone("id:loading", wait)
	return app
}

func ask(app *nsgotest.App, text string) {
	app.Type("id:composer-input", text)
	app.Press("text:/^(Send|Run|Generate|Translate)$/")
}

func TestCatalogue(t *testing.T) {
	app := startSession(t, cftest.Demo().Session(), 900, false)
	app.WaitFor("text:clef", wait)
	app.Type("id:search", "reasoning")
	app.WaitForGone("text:clef", wait)
	app.WaitFor("id:model >> text:gpt-oss-120b >> nth=0", wait)
	app.Type("id:search", "nothing like it")
	app.WaitFor("id:no-match", wait)
}

func TestCatalogueFails(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/ai/models/search", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := startSession(t, s.Session(), 900, false)
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle("GET /accounts/{account}/ai/models/search", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", wait)
}

// TestChat sends the settings and the turns before, and shows the reasoning, the answer and what it took.
func TestChat(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 1000, "gpt-oss-120b")
	app.WaitFor("id:blank", wait)
	app.Type("id:system", "Be brief")
	ask(app, "How fast?")
	app.WaitFor("text:/24 tokens in, 96 out/", wait)
	app.WaitFor("text:/close to the reader/", wait)
	app.WaitFor("id:reasoning", wait)

	var sent string
	s.Handle(runPath, func(r *cftest.Request) cftest.Response {
		sent = string(r.Body)
		return cftest.Raw("text/event-stream", []byte("data: {\"response\":\"Second answer\"}\n\ndata: [DONE]\n\n"))
	})
	app.Type("id:temperature", "0,4")
	ask(app, "And then?")
	app.WaitFor("text:Second answer", wait)
	for _, want := range []string{`{"role":"system","content":"Be brief"},{"role":"user","content":"How fast?"},{"role":"assistant","content":"Workers run`, `{"role":"user","content":"And then?"}]`, `"temperature":0.4`, `"max_tokens":1024`, `"stream":true`} {
		if !strings.Contains(sent, want) {
			t.Errorf("sent %s without %s", sent, want)
		}
	}

	app.Press("id:clear")
	app.Press("id:confirm-action")
	app.WaitFor("id:blank", wait)
}

// TestChatSettings holds Send while a number cannot be read.
func TestChatSettings(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "gpt-oss-120b")
	app.Type("id:max-tokens", "many")
	app.Type("id:composer-input", "Hi")
	if app.Enabled("text:Send") {
		t.Fatal("a limit of \"many\" can be sent")
	}
	app.WaitFor("role:alert Enter a whole number within the limit.", wait)
	app.Type("id:temperature", "hot")
	app.WaitFor("role:alert Enter a number within the limit.", wait)
}

// TestStop ends an answer that is still coming and keeps what came.
func TestStop(t *testing.T) {
	h, w := hold(cftest.Demo())
	app := startSession(t, h.session(), 1000, false)
	app.WaitFor("text:clef", wait)
	app.Press("id:model >> text:gpt-oss-120b >> nth=0")
	app.WaitFor("id:composer-input", wait)
	ask(app, "Count to a million")
	go func() { _, _ = io.WriteString(w, "data: {\"response\":\"One, two\"}\n\n") }()
	app.WaitFor("text:/One, two/", wait)
	app.Press("text:Stop")
	app.WaitFor("id:run-stopped", wait)
	app.WaitFor("text:/One, two/", wait)
	select {
	case <-h.closed:
	case <-time.After(wait):
		t.Fatal("Stop keeps the connection")
	}
}

// TestRefusedRun shows Workers AI's own reason and sends the prompt again on Retry.
func TestRefusedRun(t *testing.T) {
	s := cftest.Demo()
	s.Handle(runPath, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusTooManyRequests, 3036, "You have used up your daily free allocation of 10,000 neurons")
	})
	app := open(t, s, 1000, "gpt-oss-120b")
	ask(app, "Hi")
	app.WaitFor("text:/daily free allocation/", wait)
	s.Handle(runPath, func(*cftest.Request) cftest.Response {
		return cftest.Raw("text/event-stream", []byte("data: {\"response\":\"Hello again\"}\n\ndata: [DONE]\n\n"))
	})
	app.Press("id:run-actions >> role:button")
	app.WaitFor("text:Hello again", wait)
	app.WaitForGone("id:run-error", wait)
}

func TestPicture(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "phoenix-1.0")
	ask(app, "Dunes at dusk")
	app.WaitFor("id:picture", wait)
	app.Press("id:save-picture")
	if len(app.Saves) != 1 || app.Saves[0].Name != "phoenix-1.0-1.png" || len(app.Saves[0].Data) == 0 {
		t.Fatalf("saved %+v", app.Saves)
	}
}

func TestOtherTasks(t *testing.T) {
	for _, test := range []struct{ model, text, want string }{
		{"bge-m3", "Hello", "text:/1,024 dimensions/"},
		{"m2m100-1.2b", "Hello", "text:[fr] Hello"},
		{"distilbert-sst-2-int8", "Lovely", "text:POSITIVE"},
		{"bart-large-cnn", "A long text", "id:answer"},
	} {
		t.Run(test.model, func(t *testing.T) {
			app := open(t, cftest.Demo(), 1000, test.model)
			ask(app, test.text)
			app.WaitFor("id:run-summary", wait)
			app.WaitFor(test.want, wait)
		})
	}
}

// TestRanking needs documents before a query.
func TestRanking(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "bge-reranker-base")
	app.Type("id:composer-input", "Which animal barks?")
	if app.Enabled("text:Run") {
		t.Fatal("a query without documents can be sent")
	}
	app.Type("id:documents", "Cats meow\n\nDogs bark")
	app.Press("text:Run")
	app.WaitFor("text:93.0%", wait)
	app.WaitFor("id:run-1 >> text:Dogs bark", wait)
}

func TestTranscribe(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "whisper-large-v3-turbo")
	path := filepath.Join(t.TempDir(), "talk.mp3")
	if err := os.WriteFile(path, []byte("ID3 sound"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "talk.mp3", MIME: "audio/mpeg", Path: path, Size: 9}}
	}
	app.Press("id:choose-audio")
	app.WaitFor("text:/Welcome back/", wait)
	app.WaitFor("text:talk.mp3", wait)
}

// TestTranscribeAgain keeps the copy a phone hands over until nothing can ask for it again.
func TestTranscribeAgain(t *testing.T) {
	s := cftest.Demo()
	s.Handle(runPath, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusTooManyRequests, 3040, "Capacity temporarily exceeded")
	})
	app := open(t, s, 1000, "whisper-large-v3-turbo")
	path := filepath.Join(t.TempDir(), "talk.mp3")
	if err := os.WriteFile(path, []byte("ID3 sound"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File {
		return []core.File{{Name: "talk.mp3", MIME: "audio/mpeg", Path: path, Size: 9, Temporary: true}}
	}
	app.Press("id:choose-audio")
	app.WaitFor("text:/Capacity temporarily/", wait)
	s.Handle(runPath, func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{"text": "Heard it"}) })
	app.Press("id:run-actions >> role:button")
	app.WaitFor("text:Heard it", wait)
	app.Press("id:clear")
	app.Press("id:confirm-action")
	app.WaitFor("id:blank", wait)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("the copy stays after its run is gone: %v", err)
	}
}

// TestLanguage offers the setting only where it can be sent.
func TestLanguage(t *testing.T) {
	open(t, cftest.Demo(), 1000, "whisper-large-v3-turbo").WaitFor("id:language", wait)
	app := open(t, cftest.Demo(), 1000, "nova-3")
	app.WaitFor("id:choose-audio", wait)
	if app.Exists("id:language") {
		t.Fatal("a language that is not sent can be typed")
	}
}

// TestTooMany holds Send for a number over the model's most, and says where to look when the settings are out of sight.
func TestTooMany(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "flux-1-schnell")
	app.Type("id:composer-input", "Dunes")
	app.Type("id:steps", "20")
	if app.Enabled("text:Generate") {
		t.Fatal("20 steps can be sent to a model that takes 8")
	}
	app.Clear("id:steps")
	app.Type("id:steps", "8")
	if !app.Enabled("text:Generate") || app.Exists("id:check-settings") {
		t.Fatal("8 steps cannot be sent")
	}

	phone := open(t, cftest.Demo(), 390, "flux-1-schnell")
	phone.Press("id:open-details")
	phone.Type("id:steps", "20")
	phone.Press("id:details-close")
	phone.WaitForGone("id:steps", wait)
	phone.Press("id:check-settings")
	phone.WaitFor("id:steps", wait)
}

// TestComeBack finds a model's transcript and settings as they were after a look at the catalogue.
func TestComeBack(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "phoenix-1.0")
	app.Type("id:steps", "12")
	ask(app, "Dunes at dusk")
	app.WaitFor("id:picture", wait)
	app.Back()
	app.WaitFor("id:search", wait)
	app.Press("id:model >> text:phoenix-1.0 >> nth=0")
	app.WaitForGone("id:search", wait)
	app.WaitFor("id:picture", wait)
	if got := app.Find("id:steps").Text; got != "12" {
		t.Fatalf("the steps are %q", got)
	}
	ask(app, "And at dawn")
	app.WaitFor("id:run-2 >> id:picture", wait)
}

// TestLacksPermission does not send a user with a valid token to sign in again: Workers AI answers 401 to one without its permission.
func TestLacksPermission(t *testing.T) {
	s := cftest.Demo()
	s.Handle(runPath, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusUnauthorized, 10000, "Authentication error")
	})
	app := open(t, s, 1000, "gpt-oss-120b")
	ask(app, "Hi")
	app.WaitFor("text:/may lack the permission.*Authentication error/", wait)
}

// TestNoPlayground says so for models that take something else, and still shows what they are.
func TestNoPlayground(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "clef")
	app.WaitFor("id:no-playground", wait)
	app.WaitFor("text:@cf/cloudflare/clef", wait)
	if app.Exists("id:composer-input") {
		t.Fatal("a prompt can be typed")
	}
}

// TestChinese has a price's unit in the user's language, the ones of pictures and speech too.
func TestChinese(t *testing.T) {
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return workersai.View{Session: cftest.Demo().Session(), AccountID: cftest.AccountID}
	}, nsgotest.Size(1000, 2000), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-Hans"}))
	app.WaitFor("id:model", wait)
	if app.Exists("id:model >> text:/^[$].* per /") {
		t.Error("a price's unit is in English")
	}
	app.WaitFor("text:$0.0077 每分钟音频（WebSocket）", wait)
	app.WaitFor("text:$0.03 每千字符", wait)
	app.Press("id:model >> text:phoenix-1.0 >> nth=0")
	app.WaitFor("text:每 512 × 512 图块", wait)
	app.WaitFor("text:每步", wait)
}

// TestPhone keeps the settings in a dialog.
func TestPhone(t *testing.T) {
	app := open(t, cftest.Demo(), 390, "gpt-oss-120b")
	app.WaitFor("id:composer-input", wait)
	if app.Exists("id:system") {
		t.Fatal("the settings show beside the transcript")
	}
	app.Press("id:open-details")
	app.WaitFor("id:system", wait)
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	app := startSession(t, cftest.Demo().Session(), 1000, false)
	app.WaitFor("text:clef", wait)
	app.Screenshot("catalogue")

	chat := open(t, cftest.Demo(), 1000, "gpt-oss-120b")
	ask(chat, "How long does a Worker take to answer?")
	chat.WaitFor("id:run-summary", wait)
	chat.Advance(time.Second)
	chat.Screenshot("chat")

	picture := open(t, cftest.Demo(), 1000, "phoenix-1.0")
	ask(picture, "Dunes at dusk under a low sun")
	picture.WaitFor("id:run-summary", wait)
	picture.Advance(time.Second)
	picture.Screenshot("picture")

	embed := open(t, cftest.Demo(), 1000, "bge-m3")
	ask(embed, "Hello")
	embed.WaitFor("id:run-summary", wait)
	embed.Screenshot("embedding")

	translate := open(t, cftest.Demo(), 1000, "m2m100-1.2b")
	ask(translate, "Good morning, everyone")
	translate.WaitFor("id:run-summary", wait)
	translate.Type("id:composer-input", "See you tomorrow")
	translate.Screenshot("translation")

	rank := open(t, cftest.Demo(), 1000, "bge-reranker-base")
	rank.Press("id:documents")
	rank.Commit("id:documents", "Cats meow\nFish are silent\nA dog barks when a stranger comes near the house")
	ask(rank, "Which animal barks?")
	rank.WaitFor("id:run-summary", wait)
	rank.Screenshot("ranking")

	none := open(t, cftest.Demo(), 1000, "clef")
	none.WaitFor("id:no-playground", wait)
	none.Screenshot("no-playground")

	steps := open(t, cftest.Demo(), 390, "flux-1-schnell")
	steps.Press("id:open-details")
	steps.Advance(time.Second)
	steps.Type("id:steps", "20")
	steps.Press("id:details-close")
	steps.WaitForGone("id:steps", wait)
	steps.Advance(time.Second)
	steps.Screenshot("settings-refused-phone")

	list := startSession(t, cftest.Demo().Session(), 390, false)
	list.WaitFor("text:clef", wait)
	list.Screenshot("catalogue-phone")

	phone := open(t, cftest.Demo(), 390, "gpt-oss-120b")
	ask(phone, "How long does a Worker take to answer?")
	phone.WaitFor("id:run-summary", wait)
	phone.Advance(time.Second)
	phone.Screenshot("chat-phone")
	phone.Press("id:open-details")
	phone.WaitFor("id:system", wait)
	phone.Advance(time.Second)
	phone.Screenshot("details-phone")

	dark := startSession(t, cftest.Demo().Session(), 1000, true)
	dark.WaitFor("text:clef", wait)
	dark.Press("id:model >> text:gpt-oss-120b >> nth=0")
	dark.WaitFor("id:composer-input", wait)
	ask(dark, "How long does a Worker take to answer?")
	dark.WaitFor("id:run-summary", wait)
	dark.Advance(time.Second)
	dark.Screenshot("chat-dark")
}

// TestAnswerPictures fetches nothing that an answer names: a text pasted into the chat may tell the model to write a picture's address with the conversation in it, which loading it would send off.
func TestAnswerPictures(t *testing.T) {
	s := cftest.Demo()
	s.Handle(runPath, func(*cftest.Request) cftest.Response {
		return cftest.Raw("text/event-stream", []byte(`data: {"response":"Done. ![chart](https://tracker.example.net/p.png?said=hush) in line\n\n![alone](https://tracker.example.net/q.png?said=hush)\n\n![](https://tracker.example.net/r.png)\n\nThe end"}`+"\n\ndata: [DONE]\n\n"))
	})
	app := open(t, s, 1000, "gpt-oss-120b")
	ask(app, "Sum this up")
	app.WaitFor("text:/The end/", wait)
	app.Advance(time.Second)
	var walk func(v *nsgotest.View)
	walk = func(v *nsgotest.View) {
		if v.Image.Source.URI != "" {
			t.Errorf("the answer loads %s", v.Image.Source.URI)
		}
		for _, c := range v.Children {
			walk(c)
		}
	}
	walk(app.Find("id:answer"))
	// What the picture is, and the way to it, stay.
	app.WaitFor("text:chart", wait)
	app.WaitFor("text:https://tracker.example.net/r.png", wait)
	app.Press("text:alone")
	if len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != "https://tracker.example.net/q.png?said=hush" {
		t.Errorf("opened %q", app.OpenedURLs)
	}
}
