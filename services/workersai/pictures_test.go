package workersai_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai"
)

const (
	phoenix   = "@cf/leonardo/phoenix-1.0"
	vision    = "@cf/meta/llama-3.2-11b-vision-instruct"
	aura      = "@cf/deepgram/aura-2-en"
	moondream = "@cf/moondream/moondream3.1-9B-A2B"
	resnet    = "@cf/microsoft/resnet-50"
)

// dunes is a picture of 320 by 200 with a sun in it.
func dunes(t *testing.T) workersai.Picture {
	t.Helper()
	p, err := client(cftest.Demo()).Image(t.Context(), phoenix, workersai.ImageRequest{Prompt: "Dunes", Width: 1280, Height: 800})
	if err != nil || p.Width != 320 || p.Height != 200 {
		t.Fatalf("%d by %d, %v", p.Width, p.Height, err)
	}
	return p
}

// TestMessageForms sends a message as text alone unless it has pictures, which models without vision would refuse.
func TestMessageForms(t *testing.T) {
	picture := workersai.Picture{Data: []byte("\x89PNG\r\n\x1a\n")}
	for want, m := range map[string]workersai.Message{
		`{"role":"user","content":"Hi"}`: {Role: "user", Content: "Hi"},
		`{"role":"user","content":[{"type":"text","text":"What?"},{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}`: {Role: "user", Content: "What?", Pictures: []workersai.Picture{picture}},
		`{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORw0KGgo="}}]}`:                                {Role: "user", Pictures: []workersai.Picture{picture}},
	} {
		if got, err := json.Marshal(m); err != nil || string(got) != want {
			t.Errorf("%s, %v, want %s", got, err, want)
		}
	}
}

func TestChatWithPicture(t *testing.T) {
	var said strings.Builder
	for chunk, err := range client(cftest.Demo()).Chat(t.Context(), vision, workersai.ChatRequest{Messages: []workersai.Message{{Role: "user", Content: "What is it?", Pictures: []workersai.Picture{dunes(t)}}}}) {
		if err != nil {
			t.Fatal(err)
		}
		said.WriteString(chunk.Text)
	}
	if !strings.Contains(said.String(), "Sand dunes") {
		t.Fatalf("answered %q", said.String())
	}
}

func TestSpeak(t *testing.T) {
	s := cftest.Demo()
	got, err := client(s).Speak(t.Context(), aura, "Good morning", "")
	if err != nil || got.ContentType != "audio/wav" || !bytes.HasPrefix(got.Data, []byte("RIFF")) {
		t.Fatalf("%d bytes of %s, %v", len(got.Data), got.ContentType, err)
	}
	var body string
	answer := cftest.Raw("audio/mpeg", []byte("ID3 speech"))
	s.Handle(runPath, func(r *cftest.Request) cftest.Response { body = string(r.Body); return answer })
	if got, err = client(s).Speak(t.Context(), aura, "Good morning", "zeus"); err != nil || got.ContentType != "audio/mpeg" || string(got.Data) != "ID3 speech" || body != `{"speaker":"zeus","text":"Good morning"}` {
		t.Fatalf("sent %s, got %+v, %v", body, got, err)
	}
	for _, answer = range []cftest.Response{cftest.Raw("audio/mpeg", nil), cftest.Result(nil), cftest.Result(map[string]any{})} {
		if got, err := client(s).Speak(t.Context(), aura, "Good morning", ""); err == nil {
			t.Errorf("an answer without speech is read as %+v", got)
		}
	}
	answer = cftest.Refuse(http.StatusTooManyRequests, 3040, "Capacity temporarily exceeded, please try again.")
	if _, err := client(s).Speak(t.Context(), aura, "Good morning", ""); err == nil || !strings.Contains(err.Error(), "Capacity") {
		t.Errorf("refused with %v", err)
	}
}

func TestClassifyPicture(t *testing.T) {
	s := cftest.Demo()
	picture := dunes(t)
	labels, err := client(s).ClassifyPicture(t.Context(), resnet, picture)
	if err != nil || len(labels) != 5 || labels[0].Name != "SANDBAR" {
		t.Fatalf("%+v, %v", labels, err)
	}
	s.Handle(runPath, func(r *cftest.Request) cftest.Response {
		if !bytes.Equal(r.Body, picture.Data) || r.Header.Get("Content-Type") != "application/octet-stream" {
			t.Errorf("sent %d bytes of %s", len(r.Body), r.Header.Get("Content-Type"))
		}
		return cftest.Result([]map[string]any{{"label": "B", "score": 0.1}, {"label": "A", "score": 0.9}})
	})
	if labels, err := client(s).ClassifyPicture(t.Context(), resnet, picture); err != nil || labels[0].Name != "A" {
		t.Fatalf("%+v, %v", labels, err)
	}
}

func TestLookAtPicture(t *testing.T) {
	s, picture := cftest.Demo(), dunes(t)
	look := func(task workersai.LookTask, text string) (workersai.Look, error) {
		return client(s).Look(t.Context(), moondream, workersai.LookRequest{Task: task, Picture: picture, Text: text})
	}
	if got, err := look(workersai.LookAsk, "What time is it?"); err != nil || !strings.HasPrefix(got.Text, "Sand dunes") || got.Reasoning == "" || got.Usage.Total != 770 {
		t.Errorf("asked: %+v, %v", got, err)
	}
	if got, err := look(workersai.LookDescribe, ""); err != nil || !strings.HasPrefix(got.Text, "Sand dunes") {
		t.Errorf("described: %+v, %v", got, err)
	}
	if got, err := look(workersai.LookFind, "sun"); err != nil || !slices.Equal(got.Boxes, []workersai.Box{{Left: 0.59, Top: 0.27, Right: 0.77, Bottom: 0.57}}) {
		t.Errorf("found: %+v, %v", got, err)
	}
	if got, err := look(workersai.LookPoint, "sun"); err != nil || !slices.Equal(got.Points, []workersai.Point{{X: 0.68, Y: 0.42}}) {
		t.Errorf("pointed: %+v, %v", got, err)
	}

	// Pixels are read as the parts of the picture they are, and what lies outside it is cut.
	var sent map[string]any
	var answer any = map[string]any{"objects": []map[string]any{{"x_min": 32, "y_min": 50, "x_max": 160, "y_max": 210}}}
	s.Handle(runPath, func(r *cftest.Request) cftest.Response { sent = nil; r.Decode(&sent); return cftest.Result(answer) })
	if got, err := look(workersai.LookFind, "dune"); err != nil || !slices.Equal(got.Boxes, []workersai.Box{{Left: 0.1, Top: 0.25, Right: 0.5, Bottom: 1}}) {
		t.Errorf("in pixels: %+v, %v", got, err)
	}
	if sent["task"] != "detect" || sent["target"] != "dune" || sent["question"] != nil || !strings.HasPrefix(sent["image"].(string), "data:image/png;base64,") {
		t.Errorf("sent %v", sent)
	}
	answer = map[string]any{"objects": []any{}}
	if got, err := look(workersai.LookFind, "camel"); err != nil || len(got.Boxes) != 0 {
		t.Errorf("nothing found: %+v, %v", got, err)
	}
	for _, answer = range []any{nil, map[string]any{}, map[string]any{"objects": nil, "points": nil, "answer": nil, "reasoning": nil, "metrics": nil}} {
		for _, task := range []workersai.LookTask{workersai.LookAsk, workersai.LookDescribe, workersai.LookFind, workersai.LookPoint} {
			if got, err := look(task, "sun"); err == nil {
				t.Errorf("%s: %v is read as %+v", task, answer, got)
			}
		}
	}
}
