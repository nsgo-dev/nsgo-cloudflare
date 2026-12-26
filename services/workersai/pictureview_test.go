package workersai_test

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
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai"
)

// openIn is open in an environment of its own, which plays audio.
func openIn(t *testing.T, s *cftest.Server, width core.Points, name string, env core.Environment) *nsgotest.App {
	t.Helper()
	env.OS, env.Idiom, env.Audio = core.OSMacOS, core.IdiomDesktop, true
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return workersai.View{Session: s.Session(), AccountID: cftest.AccountID}
	}, nsgotest.Size(width, 700), nsgotest.Environment(env))
	app.WaitFor("id:search", wait)
	app.Type("id:search", name)
	row := "id:model >> text:" + name + " >> nth=0"
	app.WaitFor(row, wait)
	app.Press(row)
	app.WaitForGone("id:search", wait)
	app.WaitForGone("id:loading", wait)
	return app
}

// chooses has the file dialog hand over files of these contents.
func chooses(t *testing.T, app *nsgotest.App, temporary bool, contents ...[]byte) []string {
	t.Helper()
	var files []core.File
	var paths []string
	for i, data := range contents {
		path := filepath.Join(t.TempDir(), string(rune('a'+i))+".png")
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
		files = append(files, core.File{Name: filepath.Base(path), MIME: "image/png", Path: path, Size: int64(len(data)), Temporary: temporary})
	}
	app.PickFiles = func(nsgotest.FilePick) []core.File { return files }
	return paths
}

// TestPicturesInChat sends the pictures with their message and with each turn after it, and shows them over the prompt.
func TestPicturesInChat(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 360, "llama-3.2-11b-vision-instruct")
	picture := dunes(t).Data
	paths := chooses(t, app, true, picture, picture)
	app.Press("id:add-picture")
	app.WaitFor("label:Remove picture 2", wait)
	for _, path := range paths {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("the copy the phone made stays: %v", err)
		}
	}
	app.Press("label:Remove picture 2")
	app.WaitForGone("label:Remove picture 2", wait)
	ask(app, "What is it?")
	app.WaitFor("text:/Sand dunes at dusk/", wait)
	app.WaitFor("id:run-1 >> id:asked-picture", wait)
	if app.Exists("label:Remove picture 1") {
		t.Error("the picture stays beside the next message")
	}

	var body string
	s.Handle(runPath, func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Raw("text/event-stream", []byte("data: {\"response\":\"At dusk\"}\n\ndata: [DONE]\n\n"))
	})
	ask(app, "And when?")
	app.WaitFor("text:At dusk", wait)
	if n := strings.Count(body, `"image_url":{"url":"data:image/png;base64,`); n != 1 || !strings.Contains(body, `{"role":"user","content":"And when?"}]`) {
		t.Errorf("sent %d pictures", n)
	}
	// A picture is a message without a word.
	chooses(t, app, true, picture, picture)
	app.Press("id:add-picture")
	app.WaitFor("label:Remove picture 1", wait)
	app.WaitFor("label:Remove picture 2", wait)
	app.Press("text:Send")
	app.WaitFor("id:run-3 >> text:At dusk", wait)
	if n := strings.Count(body, `"image_url":{"url"`); n != 3 {
		t.Errorf("sent %d pictures", n)
	}
}

// TestNotAPicture says what is wrong with a file and attaches nothing.
func TestNotAPicture(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "llama-3.2-11b-vision-instruct")
	chooses(t, app, false, dunes(t).Data, []byte("GIF89a and the rest"))
	app.Press("id:add-picture")
	app.WaitFor("text:/not a PNG or JPEG/", wait)
	chooses(t, app, false, make([]byte, 20<<20+1))
	app.Press("id:add-picture")
	app.WaitFor("text:/20 MB/", wait)
	if app.Exists("label:Remove picture 1") {
		t.Error("something is attached")
	}
	if open(t, cftest.Demo(), 1000, "gpt-oss-120b").Exists("id:add-picture") {
		t.Error("a model without vision takes pictures")
	}
}

func TestSpeech(t *testing.T) {
	s := cftest.Demo()
	app := openIn(t, s, 360, "aura-2-en", core.Environment{Locale: "en-US"})
	speech, err := client(s).Speak(t.Context(), aura, "Hello", "")
	if err != nil {
		t.Fatal(err)
	}
	app.AudioDurations = map[string]time.Duration{string(speech.Data): 3 * time.Second}
	app.Press("id:open-details")
	app.WaitFor("id:voice >> text:Luna", wait)
	app.Press("id:details-close")
	app.WaitForGone("id:voice", wait)
	app.Type("id:composer-input", "Good morning")
	app.Press("text:Speak")
	app.WaitFor("text:0:00 / 0:03", wait)
	app.Press("label:Play")
	app.WaitFor("label:Pause", wait)
	app.Advance(2 * time.Second)
	app.WaitFor("text:0:02 / 0:03", wait)
	app.Press("label:Pause")
	app.WaitFor("label:Play", wait)
	if len(app.Players) != 1 || app.Players[0].Playing || app.Players[0].Session != core.AudioSessionPlayback {
		t.Fatalf("players %+v", app.Players)
	}
	app.Press("label:Play")
	app.WaitFor("label:Pause", wait)
	app.Advance(2 * time.Second)
	app.WaitFor("label:Play", wait)
	app.Press("id:save-speech")
	if len(app.Saves) != 1 || app.Saves[0].Name != "aura-2-en-1.wav" || len(app.Saves[0].Data) != len(speech.Data) {
		t.Fatalf("saved %+v", app.Saves)
	}
	app.Press("id:clear")
	app.Press("id:confirm-action")
	app.WaitFor("id:blank", wait)
	if !app.Players[0].Closed {
		t.Error("the player outlives its answer")
	}
}

// TestVoice sends the voice that is chosen.
func TestVoice(t *testing.T) {
	s := cftest.Demo()
	app := openIn(t, s, 1000, "aura-2-en", core.Environment{Locale: "en-US"})
	app.Press("id:voice")
	app.Press("text:Zeus")
	app.WaitFor("id:voice >> text:Zeus", wait)
	var body string
	s.Handle(runPath, func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Raw("audio/mpeg", []byte("not sound"))
	})
	app.Type("id:composer-input", "Good morning")
	app.Press("text:Speak")
	app.WaitFor("id:run-summary", wait)
	if body != `{"speaker":"zeus","text":"Good morning"}` {
		t.Errorf("sent %s", body)
	}
	// What cannot be played says so, and can be saved.
	app.WaitFor("id:play-error", wait)
	app.WaitFor("id:save-speech", wait)
}

// TestCannotPlay leaves saving where the platform plays no audio.
func TestCannotPlay(t *testing.T) {
	app := open(t, cftest.Demo(), 1000, "aura-2-en")
	app.Type("id:composer-input", "Good morning")
	app.Press("text:Speak")
	app.WaitFor("text:/Save it to listen/", wait)
	app.WaitFor("id:save-speech", wait)
	if app.Exists("id:play") {
		t.Error("it can be played")
	}
}

func TestPictureClasses(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 360, "resnet-50")
	chooses(t, app, false, dunes(t).Data)
	app.Press("id:choose-picture")
	app.WaitFor("text:SANDBAR", wait)
	app.WaitFor("text:61.3%", wait)
	app.WaitFor("id:asked-picture", wait)
	s.Handle(runPath, func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 3010, "Invalid data: the image cannot be decoded")
	})
	app.Press("id:choose-picture")
	app.WaitFor("text:/cannot be decoded/", wait)
}

func TestLookPlayground(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 1000, "moondream3.1-9B-A2B")
	app.Type("id:composer-input", "What time of day is it?")
	if app.Enabled("text:Run") {
		t.Fatal("a question without a picture can be sent")
	}
	chooses(t, app, false, dunes(t).Data)
	app.Press("id:add-picture")
	app.WaitFor("label:Remove picture 1", wait)
	app.Press("text:Run")
	app.WaitFor("id:run-1 >> text:/Sand dunes at dusk/", wait)
	app.WaitFor("text:/742 tokens in, 28 out/", wait)

	task := func(name string) {
		app.Press("id:look-task")
		app.Press("role:option >> text:" + name)
		app.WaitFor("id:look-task >> text:"+name, wait)
	}
	// The picture stays for the next one, and what a description does not need is not lost.
	task("Describe")
	app.Type("id:composer-input", "sun")
	app.Press("text:Run")
	app.WaitFor("id:run-2 >> text:Describe", wait)
	app.WaitFor("id:run-2 >> id:run-summary", wait)
	task("Find")
	app.Press("text:Run")
	app.WaitFor("id:run-3 >> text:Find: sun", wait)
	app.WaitFor("id:run-3 >> text:/1 found/", wait)
	picture, box := app.Find("id:run-3 >> id:picture").Bounds(), app.Find("id:run-3 >> id:found").Bounds()
	if left := (box.Origin.X - picture.Origin.X) / picture.Size.Width; left < 0.58 || left > 0.6 {
		t.Errorf("the box starts at %v of the picture", left)
	}
	if bottom := (box.Origin.Y + box.Size.Height - picture.Origin.Y) / picture.Size.Height; bottom < 0.56 || bottom > 0.58 {
		t.Errorf("the box ends at %v of the picture", bottom)
	}
	task("Point at")
	if app.Enabled("text:Run") {
		t.Error("nothing to point at can be sent")
	}
	app.Type("id:composer-input", "sun")
	app.Press("text:Run")
	app.WaitFor("id:run-4 >> id:found", wait)

	s.Handle(runPath, func(*cftest.Request) cftest.Response { return cftest.Result(map[string]any{"points": []any{}}) })
	app.Type("id:composer-input", "camel")
	app.Press("text:Run")
	app.WaitFor("id:run-5 >> text:/Nothing found/", wait)
	s.Handle(runPath, func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	app.Type("id:composer-input", "camel")
	app.Press("text:Run")
	app.WaitFor("id:run-6 >> id:run-error", wait)
}

// TestLookPictures saves how models of pictures and speech look; only a run on a platform draws.
func TestLookPictures(t *testing.T) {
	for _, look := range []struct {
		prefix string
		width  core.Points
		env    core.Environment
	}{{"", 1000, core.Environment{Locale: "en-US"}}, {"phone-", 360, core.Environment{Locale: "en-US"}}, {"zh-", 1000, core.Environment{Locale: "zh-Hans"}}, {"dark-", 1000, core.Environment{Locale: "en-US", Dark: true}}} {
		save := func(app *nsgotest.App, name string) {
			app.WaitFor("id:run-summary", wait)
			app.Advance(time.Second)
			app.Screenshot(look.prefix + name)
		}
		send := "text:/^(Send|Run|Speak|发送|运行|朗读)$/"

		chat := openIn(t, cftest.Demo(), look.width, "llama-3.2-11b-vision-instruct", look.env)
		chooses(t, chat, false, dunes(t).Data)
		chat.Press("id:add-picture")
		chat.WaitFor("role:image", wait)
		chat.Type("id:composer-input", "What time of day is it?")
		chat.Advance(time.Second)
		chat.Screenshot(look.prefix + "vision-attached")
		chat.Press(send)
		save(chat, "vision")

		s := cftest.Demo()
		speak := openIn(t, s, look.width, "aura-2-en", look.env)
		speech, err := client(s).Speak(t.Context(), aura, "Hello", "")
		if err != nil {
			t.Fatal(err)
		}
		speak.AudioDurations = map[string]time.Duration{string(speech.Data): 3 * time.Second}
		speak.Type("id:composer-input", "Good morning. Your deployment went live a minute ago.")
		speak.Press(send)
		speak.WaitFor("id:play", wait)
		save(speak, "speech")

		find := openIn(t, cftest.Demo(), look.width, "moondream3.1-9B-A2B", look.env)
		chooses(t, find, false, dunes(t).Data)
		find.Press("id:add-picture")
		find.WaitFor("role:image", wait)
		find.Press("id:look-task")
		find.Press("role:option >> text:/^(Find|查找)$/")
		find.Type("id:composer-input", "sun")
		find.Press(send)
		save(find, "found")

		classes := openIn(t, cftest.Demo(), look.width, "resnet-50", look.env)
		chooses(t, classes, false, dunes(t).Data)
		classes.Press("id:choose-picture")
		save(classes, "picture-classes")
	}
}
