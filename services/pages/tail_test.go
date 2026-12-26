package pages_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// link is a tail's connection whose messages the test sends; closing the channel drops it.
type link struct {
	messages chan string
	closed   chan struct{}
	said     []string
}

func newLink(messages ...string) *link {
	l := &link{messages: make(chan string, 8), closed: make(chan struct{})}
	for _, m := range messages {
		l.messages <- m
	}
	return l
}

func (l *link) Read(ctx context.Context) ([]byte, error) {
	select {
	case m, ok := <-l.messages:
		if !ok {
			return nil, io.EOF
		}
		return []byte(m), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *link) Write(_ context.Context, m []byte) error {
	l.said = append(l.said, string(m))
	return nil
}
func (l *link) Ping(context.Context) error { return nil }
func (l *link) Close() error               { close(l.closed); return nil }

// links hands out all, one a connection, then refuses.
func links(all ...*link) pages.Dialer {
	return func(_ context.Context, _, protocol string) (pages.Socket, error) {
		if len(all) == 0 || protocol != "trace-v1" {
			return nil, errors.New("connection refused")
		}
		l := all[0]
		all = all[1:]
		return l, nil
	}
}

func ran(path string) string {
	return `{"outcome":"ok","event":{"request":{"url":"https://docs.example.com/` + path + `","method":"GET"},"response":{"status":200}},"logs":[],"exceptions":[]}`
}

// deployed is the ID of a deployment of acme-docs with Functions.
func deployed(t *testing.T, s *cftest.Server) string {
	t.Helper()
	return strings.TrimPrefix(row(t, s, 3), "id:deployment-")
}

// TestTail reads runs, connects again after a drop, and deletes the tails it made.
func TestTail(t *testing.T) {
	s := cftest.Demo()
	c := pages.NewClient(s.Session()).Hurry()
	id := deployed(t, s)
	first := newLink(ran("a"), "pong", `{"outcome":"exception","cpuTime":2.5,"event":{"request":{"url":"https://docs.example.com/b","method":"post"}},"logs":[{"level":"warn","message":["left",{"n":1}],"timestamp":1796117400000}],"exceptions":[{"name":"Error","message":"no","stack":"at b"}]}`)
	close(first.messages)
	second := newLink(`{"outcome":"ok","event":{"message":"Tail is sampling","type":"overload"}}`)
	c.Dial = links(first, second)
	var runs []pages.Run
	var states []pages.TailState
	for r, err := range c.Tail(t.Context(), cftest.AccountID, "acme-docs", id, func(s pages.TailState) { states = append(states, s) }) {
		if err != nil {
			t.Fatal(err)
		}
		if runs = append(runs, r); len(runs) == 3 {
			break
		}
	}
	if b := runs[1]; runs[0].URL != "https://docs.example.com/a" || runs[0].Failed() || b.Method != "POST" || !b.Failed() || b.CPU != 2500*time.Microsecond || len(b.Console) != 1 || b.Console[0].Text != `left {"n":1}` || b.Exceptions[0].Stack != "at b" || runs[2].Notice != "Tail is sampling" {
		t.Errorf("runs = %+v", runs)
	}
	if want := []pages.TailState{pages.TailConnecting, pages.TailLive, pages.TailReconnecting, pages.TailLive}; !slices.Equal(states, want) {
		t.Errorf("states = %v", states)
	}
	if !slices.Equal(second.said, []string{`{"debug":false}`}) {
		t.Errorf("the client said %q", second.said)
	}
	tails := docs + "/deployments/" + id + "/tails"
	if made, deleted := sent(s, "POST "+tails), sent(s, "DELETE "+tails+"/"); made != 2 || deleted != 2 {
		t.Errorf("%d tails made, %d deleted", made, deleted)
	}
}

// TestTailRefused ends with the error of a deployment that is not there, and of an answer without an address.
func TestTailRefused(t *testing.T) {
	s := cftest.Demo()
	c := pages.NewClient(s.Session()).Hurry()
	last := func(id string) (err error) {
		for _, err = range c.Tail(t.Context(), cftest.AccountID, "acme-docs", id, nil) {
		}
		return err
	}
	if err := last("none"); session.KindOf(err) != session.KindNotFound {
		t.Errorf("a deployment that is not there: %v", err)
	}
	s.Handle("POST /accounts/{account}/pages/projects/{project}/deployments/{deployment}/tails", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "t1"})
	})
	if err := last(deployed(t, s)); err == nil || !strings.Contains(err.Error(), "no live log") {
		t.Errorf("an answer without an address: %v", err)
	}
}

// wire is the demo's server with sockets of the test's own.
type wire struct {
	*cftest.Server
	dial pages.Dialer
}

func (w wire) DialSocket(ctx context.Context, url, protocol string) (pages.Socket, error) {
	return w.dial(ctx, url, protocol)
}

// openLive shows the live log of a deployment in a window of width points.
func openLive(t *testing.T, w wire, width core.Points, locale string) *nsgotest.App {
	t.Helper()
	at := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: w}})
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return pages.View{Session: at, AccountID: cftest.AccountID, Project: "acme-docs"}
	}, nsgotest.Size(width, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale}))
	id := row(t, w.Server, 3)
	app.WaitFor(id, 5*time.Second)
	app.Press(id)
	app.WaitFor("id:live-log-row", 5*time.Second)
	app.ScrollIntoView("id:live-log-row")
	app.Press("id:live-log-row")
	return app
}

// TestLiveLog follows, filters, pauses and clears on a phone's width, and lets go of the tail with the page.
func TestLiveLog(t *testing.T) {
	s := cftest.Demo()
	first, second := newLink(), newLink()
	app := openLive(t, wire{s, links(first, second)}, 360, "en-US")
	app.WaitFor("id:waiting", 5*time.Second)
	first.messages <- ran("one")
	first.messages <- `{"outcome":"exception","event":{"request":{"url":"https://docs.example.com/two?token=x","method":"POST"},"response":{"status":500}},"logs":[{"level":"log","message":["before it",7]}],"exceptions":[{"name":"TypeError","message":"no such thing","stack":"at two (index.js:1:2)"}]}`
	app.WaitFor("text:TypeError: no such thing", 5*time.Second)
	if got := app.Find("id:run >> nth=1").Props.Label; !strings.Contains(got, "500, POST /two?token=x, before it 7, TypeError: no such thing") {
		t.Errorf("the row is read as %q", got)
	}
	app.Press("id:status-filter")
	app.Press("text:Failed")
	app.WaitForGone("text:GET /one", 5*time.Second)
	app.Press("id:run >> nth=0")
	app.WaitFor("text:/at two/", 5*time.Second)
	app.Press("id:run-info-close")
	app.WaitForGone("id:run-info", 5*time.Second)
	app.Press("id:status-filter")
	app.Press("text:All")
	app.Type("id:search", "nowhere")
	app.WaitFor("id:no-match", 5*time.Second)
	app.Clear("id:search")

	app.Press("id:pause")
	first.messages <- ran("three")
	app.WaitFor("text:Paused, 1 new", 5*time.Second)
	if app.Exists("text:GET /three") {
		t.Fatal("a paused log goes on")
	}
	if got := app.Find("id:pause").Props.Label; got != "Resume" {
		t.Errorf("the button is called %q", got)
	}
	app.Press("id:pause")
	app.WaitFor("text:GET /three", 5*time.Second)

	close(first.messages)
	second.messages <- ran("four")
	app.WaitFor("text:GET /four", 5*time.Second)
	app.Press("id:clear")
	app.WaitFor("id:waiting", 5*time.Second)
	app.Press("id:live-page >> label:Back")
	app.WaitForGone("id:live-page", 5*time.Second)
	select {
	case <-second.closed:
	case <-time.After(5 * time.Second):
		t.Fatal("the connection outlives its page")
	}
}

// TestLiveLogFails says why, in Chinese, and connects when asked again.
func TestLiveLogFails(t *testing.T) {
	i18n.SetApp(locales.Catalog)
	t.Cleanup(func() { i18n.SetApp(nil) })
	s := cftest.Demo()
	ready := newLink(ran("one"))
	all := []*link{nil, ready}
	app := openLive(t, wire{s, func(context.Context, string, string) (pages.Socket, error) {
		l := all[0]
		all = all[1:]
		if l == nil {
			return nil, errors.New("no route to host")
		}
		return l, nil
	}}, 900, "zh-Hans")
	app.WaitFor("text:/no route to host/", 5*time.Second)
	app.WaitFor("text:已断开", 5*time.Second)
	app.Press("id:retry")
	app.WaitFor("text:GET /one", 5*time.Second)
}

// TestNoLiveLog offers none for a deployment without Functions, or one that failed.
func TestNoLiveLog(t *testing.T) {
	s := cftest.Demo()
	for project, shown := range map[string]string{"status-page": "id:stage-deploy-success", "acme-storefront": "id:stage-build-failure"} {
		got, err := pages.NewClient(s.Session()).Deployments(t.Context(), cftest.AccountID, project, "", 1)
		if err != nil || got.Deployments[0].NoFunctions != (project == "status-page") {
			t.Fatalf("%s: %+v, %v", project, got.Deployments[0], err)
		}
		app := start(t, s, 900, project)
		id := "id:deployment-" + got.Deployments[0].ID
		app.WaitFor(id, 5*time.Second)
		app.Press(id)
		app.WaitFor(shown, 5*time.Second)
		if app.Exists("id:live-log-row") {
			t.Errorf("%s offers a live log", project)
		}
	}
}
