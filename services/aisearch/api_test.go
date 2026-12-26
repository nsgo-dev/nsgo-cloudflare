package aisearch_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aisearch"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const instancePath = "/accounts/{account}/ai-search/namespaces/{namespace}/instances"

var docs = aisearch.Ref{Namespace: aisearch.DefaultNamespace, ID: "acme-docs"}

func TestClient(t *testing.T) {
	ctx, c := t.Context(), aisearch.NewClient(cftest.Demo().Session())
	namespaces, err := c.Namespaces(ctx, cftest.AccountID)
	if err != nil || len(namespaces) != 2 || namespaces[0].Name != "default" || namespaces[1].Description == "" {
		t.Fatalf("namespaces %+v, %v", namespaces, err)
	}
	list, err := c.Instances(ctx, cftest.AccountID, "default")
	if err != nil || len(list) != 3 {
		t.Fatalf("instances %+v, %v", list, err)
	}
	if i := list[0]; i.Ref != docs || i.Type != aisearch.Website || i.Discovery != aisearch.Sitemap || i.Interval != 24*time.Hour || i.Off || i.Paused || i.Created.IsZero() {
		t.Fatalf("the website's instance is %+v", i)
	}
	if i := list[1]; i.Type != "" || i.Source != "" || i.Model != "" {
		t.Fatalf("the instance of uploads is %+v", i)
	}
	if i := list[2]; !i.Paused || i.Type != aisearch.R2 || i.Source != "acme-assets" || i.Jurisdiction != "" {
		t.Fatalf("the bucket's instance is %+v", i)
	}
	held, err := c.Get(ctx, cftest.AccountID, aisearch.Ref{Namespace: "customers", ID: "northwind"})
	if err != nil || held.Jurisdiction != "eu" {
		t.Fatalf("the customer's instance is %+v, %v", held, err)
	}
	stats, err := c.Stats(ctx, cftest.AccountID, docs)
	if err != nil || stats.Failed != 2 || stats.Indexed != 57 || stats.Outdated != 1 || stats.Unknown {
		t.Fatalf("stats %+v, %v", stats, err)
	}
}

// TestItems reads a list by pages, those that failed, and what happened to one.
func TestItems(t *testing.T) {
	ctx, c := t.Context(), aisearch.NewClient(cftest.Demo().Session())
	first, err := c.Items(ctx, cftest.AccountID, docs, aisearch.ItemQuery{}, 1)
	if err != nil || len(first.Items) != 50 || first.Total != 60 {
		t.Fatalf("%d of %d items, %v", len(first.Items), first.Total, err)
	}
	rest, err := c.Items(ctx, cftest.AccountID, docs, aisearch.ItemQuery{}, 2)
	if err != nil || len(rest.Items) != 10 || rest.Items[0].ID == first.Items[0].ID {
		t.Fatalf("the second page has %d items, %v", len(rest.Items), err)
	}
	failed, err := c.Items(ctx, cftest.AccountID, docs, aisearch.ItemQuery{Status: aisearch.Failed, Search: "sign"}, 1)
	if err != nil || failed.Total != 1 || failed.Items[0].Problem != "blocked_by_turnstile" || failed.Items[0].Chunks != 0 {
		t.Fatalf("failed %+v, %v", failed, err)
	}
	log, err := c.Log(ctx, cftest.AccountID, docs, failed.Items[0].ID)
	if err != nil || len(log) != 2 || log[0].Problem != "blocked_by_turnstile" || !log[0].At.After(log[1].At) {
		t.Fatalf("log %+v, %v", log, err)
	}
	if err := c.Reindex(ctx, cftest.AccountID, docs, failed.Items[0].ID); err != nil {
		t.Fatal(err)
	}
	if queued, err := c.Items(ctx, cftest.AccountID, docs, aisearch.ItemQuery{Status: aisearch.Queued}, 1); err != nil || queued.Total != 1 {
		t.Fatalf("queued %+v, %v", queued, err)
	}
}

// TestLogPages follows the log's cursor, and ends where the API keeps giving the same one.
func TestLogPages(t *testing.T) {
	s := cftest.New()
	asked := 0
	s.Handle("GET "+instancePath+"/{instance}/items/{item}/logs", func(r *cftest.Request) cftest.Response {
		asked++
		return cftest.Raw("application/json", []byte(`{"success":true,"result":[{"action":"INDEX","timestamp":"2026-12-0`+string(rune('0'+asked))+`T00:00:00Z","message":null}],"result_info":{"cursor":"next","truncated":true}}`))
	})
	log, err := aisearch.NewClient(s.Session()).Log(t.Context(), "a", docs, "i")
	if err != nil || len(log) != 2 || log[0].At.Day() != 2 {
		t.Fatalf("log %+v, %v", log, err)
	}
}

func TestSync(t *testing.T) {
	ctx, c := t.Context(), aisearch.NewClient(cftest.Demo().Session())
	jobs, err := c.Jobs(ctx, cftest.AccountID, docs)
	if err != nil || len(jobs) != 6 || !jobs[0].Scheduled || jobs[0].Active || !jobs[0].Started.After(jobs[1].Started) || jobs[0].Reason == "" {
		t.Fatalf("jobs %+v, %v", jobs, err)
	}
	made, err := c.Sync(ctx, cftest.AccountID, docs)
	if err != nil || made.ID == "" || !made.Active || made.Scheduled || made.Started.IsZero() {
		t.Fatalf("made %+v, %v", made, err)
	}
	if now, err := c.Job(ctx, cftest.AccountID, docs, made.ID); err != nil || now != made {
		t.Fatalf("the job is %+v, %v", now, err)
	}
	if _, err := c.Sync(ctx, cftest.AccountID, docs); !aisearch.TooSoon(err) {
		t.Fatalf("a second sync at once gave %v", err)
	}
}

// TestJobTimes reads the times of jobs in the forms a database writes, as the API promises none, and has one that waits come first.
func TestJobTimes(t *testing.T) {
	s := cftest.New()
	s.Handle("GET "+instancePath+"/{instance}/jobs", func(*cftest.Request) cftest.Response {
		return cftest.Result([]map[string]any{{"id": "a", "source": "user", "started_at": "2026-12-01 09:30:00", "ended_at": "2026-12-01T09:31:00.250Z"}, {"id": "b", "source": "schedule", "ended_at": nil}, {"id": "c", "source": "schedule", "started_at": "soon", "ended_at": "2026-12-01 09:00:00"}})
	})
	jobs, err := aisearch.NewClient(s.Session()).Jobs(t.Context(), "a", docs)
	if err != nil || len(jobs) != 3 || jobs[0].ID != "b" || !jobs[0].Active || !jobs[0].Started.IsZero() || jobs[1].Ended.Sub(jobs[1].Started) != time.Minute+250*time.Millisecond || !jobs[2].Started.IsZero() || jobs[2].Active {
		t.Fatalf("jobs %+v, %v", jobs, err)
	}
}

// TestCreate sends what each source needs and nothing that Cloudflare should decide.
func TestCreate(t *testing.T) {
	s := cftest.New()
	var body string
	s.Handle("POST "+instancePath, func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Result(map[string]any{"id": "docs"})
	})
	c := aisearch.NewClient(s.Session())
	for want, i := range map[string]aisearch.Instance{
		`{"id":"docs"}`: {},
		`{"id":"docs","source":"files","type":"r2"}`:                                                                                  {Type: aisearch.R2, Source: "files"},
		`{"id":"docs","source":"files","source_params":{"r2_jurisdiction":"eu"},"type":"r2"}`:                                         {Type: aisearch.R2, Source: "files", Jurisdiction: "eu"},
		`{"id":"docs","source":"https://example.com","source_params":{"web_crawler":{"parse_type":"discover"}},"type":"web-crawler"}`: {Type: aisearch.Website, Source: "https://example.com", Discovery: aisearch.Discover},
	} {
		i.Ref = aisearch.Ref{Namespace: "customers", ID: "docs"}
		made, err := c.Create(t.Context(), "a", i)
		if err != nil || made.Ref != i.Ref || body != want {
			t.Errorf("sent %s, not %s: %+v, %v", body, want, made, err)
		}
	}
	s.Handle("POST "+instancePath, func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if made, err := c.Create(t.Context(), "a", aisearch.Instance{Ref: docs}); err != nil || made.Ref != docs {
		t.Errorf("an answer without the instance gives %+v, %v", made, err)
	}
}

func TestDelete(t *testing.T) {
	ctx, c := t.Context(), aisearch.NewClient(cftest.Demo().Session())
	for range 2 {
		if err := c.Delete(ctx, cftest.AccountID, docs); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Get(ctx, cftest.AccountID, docs); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("a deleted instance gives %v", err)
	}
}

func TestValidID(t *testing.T) {
	for id, valid := range map[string]bool{"docs": true, "my_docs-2": true, "_x": true, "": false, "Docs": false, "a--b": false, "-a": false, "a-": false, "a b": false, strings.Repeat("a", 64): true, strings.Repeat("a", 65): false} {
		if aisearch.ValidID(id) != valid {
			t.Errorf("%q is valid: %v", id, !valid)
		}
	}
}

func TestSearch(t *testing.T) {
	c := aisearch.NewClient(cftest.Demo().Session())
	found, err := c.Search(t.Context(), cftest.AccountID, docs, "How do returns work?")
	if err != nil || len(found) != 2 || found[0].Key != "https://docs.example.com/returns" || found[0].Score < found[1].Score || found[0].Text == "" {
		t.Fatalf("found %+v, %v", found, err)
	}
	if found, err := c.Search(t.Context(), cftest.AccountID, docs, "xyzzy"); err != nil || len(found) != 0 {
		t.Fatalf("found %+v, %v", found, err)
	}
}

// ask collects what a chat yields until it ends.
func ask(ctx context.Context, s *session.Session) (text string, chunks []aisearch.Chunk, last error) {
	for piece, err := range aisearch.NewClient(s).Chat(ctx, cftest.AccountID, docs, []aisearch.Message{{Role: "user", Content: "How do returns work?"}}) {
		text += piece.Text
		if piece.Chunks != nil {
			chunks = piece.Chunks
		}
		last = err
	}
	return text, chunks, last
}

func TestChat(t *testing.T) {
	text, chunks, err := ask(t.Context(), cftest.Demo().Session())
	if err != nil || !strings.HasPrefix(text, "**In short:** Returns are free") || len(chunks) != 2 {
		t.Fatalf("%q from %+v, %v", text, chunks, err)
	}
}

// TestChatForms reads the answers that are not a stream which ends well.
func TestChatForms(t *testing.T) {
	const word = `data: {"choices":[{"delta":{"content":"Yes"}}]}` + "\n\n"
	for name, c := range map[string]struct {
		contentType, body, text, fails string
		chunks                         int
	}{
		"whole":          {"application/json", `{"chunks":[{"id":"1","text":"t","item":{"key":"k"}}],"choices":[{"message":{"content":"Yes"}}]}`, "Yes", "", 1},
		"no done":        {"text/event-stream", word, "Yes", aisearch.ErrCutOff.Error(), 0},
		"finished":       {"text/event-stream", `data: {"choices":[{"delta":{"content":"Yes"},"finish_reason":"stop"}]}`, "Yes", "", 0},
		"error":          {"text/event-stream", word + `data: {"error":{"message":"out of capacity"}}` + "\n\n", "Yes", "out of capacity", 0},
		"refusal":        {"text/event-stream", `data: {"success":false,"errors":[{"code":7001,"message":"internal_error"}]}` + "\n\n", "", "internal_error", 0},
		"windows' lines": {"text/event-stream", "event: chunks\r\ndata: [{\"id\":\"1\"}]\r\n\r\ndata: {\"choices\":[{\"delta\":{\"content\":\"Yes\"}}]}\r\n\r\ndata: [DONE]\r\n\r\n", "Yes", "", 1},
		"nulls":          {"text/event-stream", "event: chunks\ndata: null\n\ndata: {\"choices\":[{\"delta\":{\"content\":null}}],\"error\":null}\n\ndata: [DONE]\n\n", "", "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.New()
			s.Handle("POST "+instancePath+"/{instance}/chat/completions", func(*cftest.Request) cftest.Response { return cftest.Raw(c.contentType, []byte(c.body)) })
			text, chunks, err := ask(t.Context(), s.Session())
			if text != c.text || len(chunks) != c.chunks || (err == nil) != (c.fails == "") || err != nil && !strings.Contains(err.Error(), c.fails) {
				t.Fatalf("%q from %d, %v", text, len(chunks), err)
			}
		})
	}
}

// held is a server whose chats answer with what is written to its pipe.
type held struct {
	*cftest.Server
	body   *io.PipeReader
	closed chan struct{}
}

func hold(s *cftest.Server) (*session.Session, *held, *io.PipeWriter) {
	r, w := io.Pipe()
	h := &held{Server: s, body: r, closed: make(chan struct{})}
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: h}}), h, w
}

func (h *held) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := h.Server.RoundTrip(r)
	if err != nil || !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		return resp, err
	}
	// net/http's own transport ends a body's reads when the request's context ends.
	context.AfterFunc(r.Context(), func() { _ = h.body.CloseWithError(r.Context().Err()) })
	resp.Body = heldBody{h}
	return resp, nil
}

type heldBody struct{ *held }

func (b heldBody) Read(p []byte) (int, error) { return b.body.Read(p) }

func (b heldBody) Close() error {
	close(b.closed)
	return b.body.Close()
}

// TestChatStops yields each piece as it arrives, and closes the connection when the context ends.
func TestChatStops(t *testing.T) {
	s, h, w := hold(cftest.Demo())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"One\"}}]}\n\n") }()
	var last error
	for piece, err := range aisearch.NewClient(s).Chat(ctx, cftest.AccountID, docs, []aisearch.Message{{Role: "user", Content: "Count"}}) {
		if err == nil && piece.Text != "One" {
			t.Fatalf("got %+v", piece)
		}
		cancel()
		last = err
	}
	if !errors.Is(last, context.Canceled) {
		t.Fatalf("a canceled chat ends with %v", last)
	}
	<-h.closed
}
