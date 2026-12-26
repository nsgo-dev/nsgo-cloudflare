package workersai_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workersai"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	llama   = "@cf/meta/llama-3.3-70b-instruct-fp8-fast"
	gptOSS  = "@cf/openai/gpt-oss-120b"
	runPath = "POST /accounts/{account}/ai/run/{model...}"
)

func client(s *cftest.Server) *workersai.Client {
	return workersai.NewClient(s.Session(), cftest.AccountID)
}

func TestModels(t *testing.T) {
	models, err := client(cftest.Demo()).Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(models, func(m workersai.Model) bool { return m.Name == llama })
	if i < 0 {
		t.Fatalf("%s is missing", llama)
	}
	m := models[i]
	if m.Short() != "llama-3.3-70b-instruct-fp8-fast" || m.Vendor() != "meta" || m.ContextWindow != 24000 || !m.FunctionCalling || !m.Batch || m.Vision {
		t.Fatalf("read as %+v", m)
	}
	if len(m.Prices) != 2 || m.Prices[1].Amount != 2.253 || m.Created.Year() != 2024 {
		t.Fatalf("prices %+v, created %v", m.Prices, m.Created)
	}
	if !slices.IsSortedFunc(models, func(a, b workersai.Model) int { return b.Created.Compare(a.Created) }) {
		t.Fatal("not newest first")
	}
}

// TestModelsPages asks for pages until one brings nothing new, whatever size the API gives them.
func TestModelsPages(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/ai/models/search", func(r *cftest.Request) cftest.Response {
		page := map[string][]map[string]any{"1": {{"id": "a", "name": "@cf/x/a"}, {"id": "b", "name": "@cf/x/b"}}, "2": {{"id": "c", "name": "@cf/x/c"}}}[r.URL.Query().Get("page")]
		return cftest.Result(page)
	})
	models, err := client(s).Models(t.Context())
	if err != nil || len(models) != 3 {
		t.Fatalf("%d models, %v", len(models), err)
	}
}

func TestUseOf(t *testing.T) {
	c := client(cftest.Demo())
	models, err := c.Models(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]workersai.Use{
		"gpt-oss-120b": workersai.UseChat, "llama-3.3-70b-instruct-fp8-fast": workersai.UseChat, "clef": workersai.UseOther, "flux-1-schnell": workersai.UseImage,
		"flux-2-klein-9b": workersai.UseImage, "bge-m3": workersai.UseEmbed, "embeddinggemma-2": workersai.UseEmbed, "m2m100-1.2b": workersai.UseTranslate,
		"indictrans2-en-indic-1B": workersai.UseTranslate, "distilbert-sst-2-int8": workersai.UseClassify, "bge-reranker-base": workersai.UseRank, "bart-large-cnn": workersai.UseSummarize,
		"whisper-large-v3-turbo": workersai.UseTranscribe, "nova-3": workersai.UseTranscribe, "flux": workersai.UseOther, "aura-2-en": workersai.UseSpeak,
		"moondream3.1-9B-A2B": workersai.UseLook, "resnet-50": workersai.UseClassifyPicture, "llama-3.2-11b-vision-instruct": workersai.UseChat,
	}
	for _, m := range models {
		schema, err := c.Schema(t.Context(), m.Name)
		if err != nil {
			t.Fatal(err)
		}
		if w, ok := want[m.Short()]; ok && workersai.UseOf(m, schema) != w {
			t.Errorf("%s has use %d, want %d", m.Name, workersai.UseOf(m, schema), w)
		}
	}
	// A model without a schema has the use its task says.
	if got := workersai.UseOf(workersai.Model{Task: "Text Generation"}, workersai.Schema{}); got != workersai.UseChat {
		t.Errorf("without a schema the use is %d", got)
	}
}

// TestRunPath sends the model's name with its slashes as they are, as the API's route has them.
func TestRunPath(t *testing.T) {
	s := cftest.Demo()
	out, err := client(s).Run(t.Context(), llama, map[string]any{"messages": []workersai.Message{{Role: "user", Content: "Hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	var answer struct {
		Response string `json:"response"`
	}
	if err := out.Decode(&answer); err != nil || answer.Response == "" {
		t.Fatalf("answered %s, %v", out.Result, err)
	}
	if want := "POST /accounts/" + cftest.AccountID + "/ai/run/" + llama; !slices.Contains(s.Requests(), want) {
		t.Fatalf("sent %v, want %s", s.Requests(), want)
	}
	if _, err := client(s).Run(t.Context(), "@cf/no/such", nil); err == nil || !strings.Contains(session.Message(err), "No route for that URI") {
		t.Fatalf("an unknown model gives %v", err)
	}
}

// collect reads a stream to its end.
func collect(c *workersai.Client, model string) (text, reasoning, finish string, usage *workersai.Usage, err error) {
	for chunk, e := range c.Chat(context.Background(), model, workersai.ChatRequest{Messages: []workersai.Message{{Role: "user", Content: "Hi"}}, MaxTokens: 500}) {
		if e != nil {
			err = e
			break
		}
		text += chunk.Text
		reasoning += chunk.Reasoning
		if chunk.Finish != "" {
			finish = chunk.Finish
		}
		if chunk.Usage != nil {
			usage = chunk.Usage
		}
	}
	return text, reasoning, finish, usage, err
}

// TestStreamForms reads both forms models stream in.
func TestStreamForms(t *testing.T) {
	c := client(cftest.Demo())
	text, reasoning, _, usage, err := collect(c, llama)
	if err != nil || !strings.HasPrefix(text, "Workers run **close") || !strings.HasSuffix(text, "```\n") || reasoning != "" || usage == nil || usage.Completion != 96 {
		t.Fatalf("Cloudflare's form: %q, %q, %+v, %v", text, reasoning, usage, err)
	}
	other, reasoning, finish, usage, err := collect(c, gptOSS)
	if err != nil || other != text || !strings.HasPrefix(reasoning, "The user asks") || finish != "stop" || usage == nil || usage.Prompt != 24 {
		t.Fatalf("OpenAI's form: %q, %q, %q, %+v, %v", other, reasoning, finish, usage, err)
	}
}

func TestStreamEdges(t *testing.T) {
	events := func(body string) func(*cftest.Request) cftest.Response {
		return func(*cftest.Request) cftest.Response {
			return cftest.Raw("text/event-stream; charset=utf-8", []byte(body))
		}
	}
	for _, test := range []struct {
		name, body, text, err string
	}{
		{"a number for a token", "data: {\"response\":\"n = \"}\n\ndata: {\"response\":42}\n\ndata: [DONE]\n\n", "n = 42", ""},
		{"null and an empty choice list", "data: {\"response\":null}\n\ndata: {\"choices\":[]}\n\ndata: {\"response\":\"ok\"}\n\ndata: [DONE]\n\n", "ok", ""},
		{"carriage returns, comments and no space", ": ping\r\n\r\ndata:{\"response\":\"ok\"}\r\n\r\ndata:[DONE]\r\n\r\n", "ok", ""},
		{"no end", "data: {\"response\":\"half\"}\n\n", "half", workersai.ErrCutOff.Error()},
		{"a finish without DONE", "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n", "ok", ""},
		{"no blank line at the end", "data: {\"response\":\"ok\"}\n\ndata: [DONE]", "ok", ""},
		{"an error in the stream", "data: {\"response\":\"so\"}\n\ndata: {\"error\":{\"message\":\"out of memory\"}}\n\n", "so", "out of memory"},
		{"an error as the API writes them", "data: {\"errors\":[{\"code\":3040,\"message\":\"Capacity temporarily exceeded\"}]}\n\n", "", "Capacity temporarily exceeded"},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := cftest.New()
			s.Handle(runPath, events(test.body))
			text, _, _, _, err := collect(client(s), llama)
			said := ""
			if err != nil {
				said = err.Error()
			}
			if text != test.text || said != test.err {
				t.Fatalf("%q, error %q; want %q, %q", text, said, test.text, test.err)
			}
		})
	}
}

// TestStreamWithoutStreaming takes a whole JSON answer to a request for a stream, and asks again when it is empty.
func TestStreamWithoutStreaming(t *testing.T) {
	s := cftest.New()
	s.Handle(runPath, func(r *cftest.Request) cftest.Response {
		if bytes.Contains(r.Body, []byte(`"stream":true`)) {
			return cftest.Result(map[string]any{"response": ""})
		}
		return cftest.Result(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": "whole"}, "finish_reason": "stop"}}})
	})
	text, _, _, _, err := collect(client(s), gptOSS)
	if err != nil || text != "whole" || len(s.Requests()) != 2 {
		t.Fatalf("%q, %v after %v", text, err, s.Requests())
	}
}

// held is a transport whose runs write what the test sends, for a stream that has not ended.
type held struct {
	*cftest.Server
	body   *io.PipeReader
	closed chan struct{}
}

func hold(s *cftest.Server) (*held, *io.PipeWriter) {
	r, w := io.Pipe()
	return &held{Server: s, body: r, closed: make(chan struct{})}, w
}

func (h *held) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := h.Server.RoundTrip(r)
	if err != nil || !strings.Contains(r.URL.Path, "/ai/run/") {
		return resp, err
	}
	// net/http's own transport ends a body's reads when the request's context ends.
	context.AfterFunc(r.Context(), func() { _ = h.body.CloseWithError(r.Context().Err()) })
	resp.Body = heldBody{h}
	return resp, nil
}

func (h *held) session() *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: h}})
}

type heldBody struct{ h *held }

func (b heldBody) Read(p []byte) (int, error) { return b.h.body.Read(p) }

func (b heldBody) Close() error {
	select {
	case <-b.h.closed:
	default:
		close(b.h.closed)
	}
	return b.h.body.Close()
}

// TestStreamStops yields each chunk as it arrives, and closes the connection when the loop ends or the context does.
func TestStreamStops(t *testing.T) {
	ask := workersai.ChatRequest{Messages: []workersai.Message{{Role: "user", Content: "Hi"}}}
	h, w := hold(cftest.Demo())
	go func() { _, _ = io.WriteString(w, "data: {\"response\":\"first\"}\n\n") }()
	for chunk, err := range workersai.NewClient(h.session(), cftest.AccountID).Chat(t.Context(), llama, ask) {
		if err != nil || chunk.Text != "first" {
			t.Fatalf("%+v, %v", chunk, err)
		}
		break
	}
	select {
	case <-h.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("leaving the loop keeps the connection")
	}

	h, w = hold(cftest.Demo())
	go func() { _, _ = io.WriteString(w, "data: {\"response\":\"first\"}\n\n") }()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var last error
	for _, err := range workersai.NewClient(h.session(), cftest.AccountID).Chat(ctx, llama, ask) {
		cancel()
		last = err
	}
	if !errors.Is(last, context.Canceled) {
		t.Fatalf("a canceled stream ends with %v", last)
	}
}

func TestImage(t *testing.T) {
	c := client(cftest.Demo())
	for _, model := range []string{"@cf/black-forest-labs/flux-1-schnell", "@cf/black-forest-labs/flux-2-klein-9b", "@cf/leonardo/phoenix-1.0"} {
		p, err := c.Image(t.Context(), model, workersai.ImageRequest{Prompt: "Dunes", Width: 640, Height: 400, Steps: 4, Seed: 7, Without: "people"})
		if err != nil || p.ContentType != "image/png" || !bytes.HasPrefix(p.Data, []byte("\x89PNG")) {
			t.Errorf("%s: %d bytes of %s, %v", model, len(p.Data), p.ContentType, err)
		}
	}
}

// TestImageFields sends only what the model takes, under the names it takes them.
func TestImageFields(t *testing.T) {
	s := cftest.Demo()
	var body string
	s.Handle(runPath, func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Raw("image/jpeg", []byte("\xff\xd8\xff"))
	})
	r := workersai.ImageRequest{Prompt: "Dunes", Width: 640, Height: 400, Steps: 4, Seed: 7, Without: "people"}
	for model, want := range map[string]string{
		"@cf/black-forest-labs/flux-1-schnell": `{"prompt":"Dunes","steps":4}`,
		"@cf/leonardo/phoenix-1.0":             `{"height":400,"negative_prompt":"people","num_steps":4,"prompt":"Dunes","seed":7,"width":640}`,
	} {
		if _, err := client(s).Image(t.Context(), model, r); err != nil || body != want {
			t.Errorf("%s: sent %s, %v", model, body, err)
		}
	}
}

func TestTasks(t *testing.T) {
	c, ctx := client(cftest.Demo()), t.Context()
	if v, err := c.Embed(ctx, "@cf/baai/bge-m3", "one", "two"); err != nil || len(v) != 2 || len(v[0]) != 1024 {
		t.Errorf("Embed: %d vectors, %v", len(v), err)
	}
	if v, err := c.Embed(ctx, "@cf/google/embeddinggemma-2", "one"); err != nil || len(v) != 1 || len(v[0]) != 768 {
		t.Errorf("Embed in OpenAI's form: %d vectors, %v", len(v), err)
	}
	if got, err := c.Translate(ctx, "@cf/meta/m2m100-1.2b", "Hello", "en", "fr"); err != nil || got != "[fr] Hello" {
		t.Errorf("Translate: %q, %v", got, err)
	}
	if got, err := c.Translate(ctx, "@cf/ai4bharat/indictrans2-en-indic-1B", "Hello", "", "tam_Taml"); err != nil || got != "[tam_Taml] Hello" {
		t.Errorf("Translate by target_language: %q, %v", got, err)
	}
	if got, err := c.Classify(ctx, "@cf/huggingface/distilbert-sst-2-int8", "Lovely"); err != nil || len(got) != 2 || got[0].Name != "POSITIVE" {
		t.Errorf("Classify: %+v, %v", got, err)
	}
	if got, err := c.Rank(ctx, "@cf/baai/bge-reranker-base", "Which?", []string{"a", "b", "c"}); err != nil || len(got) != 3 || got[0].Index != 2 {
		t.Errorf("Rank: %+v, %v", got, err)
	}
	if got, err := c.Summarize(ctx, "@cf/facebook/bart-large-cnn", "A long text", 0); err != nil || got == "" {
		t.Errorf("Summarize: %q, %v", got, err)
	}
	if got, err := c.Transcribe(ctx, "@cf/openai/whisper-large-v3-turbo", []byte("RIFF"), "audio/wav", "en"); err != nil || !strings.HasPrefix(got.Text, "Welcome") || got.Language != "en" || got.VTT == "" {
		t.Errorf("Transcribe: %+v, %v", got, err)
	}
	if got, err := c.Transcribe(ctx, "@cf/deepgram/nova-3", []byte("RIFF"), "audio/wav", ""); err != nil || !strings.HasPrefix(got.Text, "Welcome") {
		t.Errorf("Transcribe in Deepgram's form: %+v, %v", got, err)
	}
}

// TestRefusedWithOK takes an answer for the refusal or the web page it is, though its status is that of a success, rather than for an empty one to ask for again.
func TestRefusedWithOK(t *testing.T) {
	s := faulty.New(cftest.Demo())
	for want, answer := range map[string]faulty.Fault{
		"Not today (10013)": faulty.Refused(http.StatusOK, 10013, "Not today"),
		"Cloudflare's answer cannot be read: it is a web page": faulty.Answer(http.StatusOK, "text/html; charset=utf-8", "<html><body>Sign in to the hotel's network</body></html>"),
	} {
		rule := s.Fail(faulty.Writes, answer)
		var got error
		for _, err := range workersai.NewClient(s.Session(), cftest.AccountID).Chat(t.Context(), llama, workersai.ChatRequest{Messages: []workersai.Message{{Role: "user", Content: "hi"}}}) {
			got = err
		}
		if got == nil || session.Message(got) != want || rule.Hits() != 1 {
			t.Errorf("Chat = %v after %d requests, want %s", got, rule.Hits(), want)
		}
	}
}
