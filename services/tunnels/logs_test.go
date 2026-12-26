package tunnels_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// link is a socket whose messages a test sends; closing the channel drops the connection, for the reason in end if there is one.
type link struct {
	messages chan string
	end      error
	address  *url.URL
	started  atomic.Value
	closed   atomic.Bool
}

func (l *link) Read(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case m, ok := <-l.messages:
		switch {
		case ok:
			return []byte(m), nil
		case l.end != nil:
			return nil, l.end
		}
		return nil, errors.New("connection reset")
	}
}

func (l *link) Write(_ context.Context, message []byte) error {
	l.started.Store(string(message))
	return nil
}

func (l *link) Ping(context.Context) error { return nil }

func (l *link) Close() error { l.closed.Store(true); return nil }

func opened(messages ...string) *link {
	l := &link{messages: make(chan string, len(messages)+8)}
	for _, m := range messages {
		l.messages <- m
	}
	return l
}

func dropped(messages ...string) *link {
	l := opened(messages...)
	close(l.messages)
	return l
}

// links returns a dialer that hands out all, one a connection, then refuses.
func links(all ...*link) tunnels.Dialer {
	var mu sync.Mutex
	return func(_ context.Context, address, protocol string) (tunnels.Socket, error) {
		mu.Lock()
		defer mu.Unlock()
		if len(all) == 0 || protocol != "" {
			return nil, errors.New("connection refused")
		}
		l := all[0]
		all = all[1:]
		l.address, _ = url.Parse(address)
		return l, nil
	}
}

// line is a connector's message with one line.
func line(level, message string) string {
	return `{"type":"logs","logs":[{"time":"2026-12-01T09:30:00Z","level":"` + level + `","message":"` + message + `"}]}`
}

func count(s *cftest.Server, prefix string) (n int) {
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func TestParseLines(t *testing.T) {
	got := tunnels.ParseLines(`{"type":"logs","logs":[
		{"time":"2026-12-01T09:30:00Z","message":"200 OK","event":"http","fields":{"connIndex":2,"headers":{"A": ["b"]},"path":"/x","none":null}},
		{"time":"soon","level":"error","fields":{"error":"dial tcp"}}]}`)
	if len(got) != 2 {
		t.Fatalf("%d lines: %+v", len(got), got)
	}
	// cloudflared leaves out the level of the lowest lines, and the event of its own.
	if l := got[0]; l.Level != tunnels.LogDebug || l.Event != "http" || l.Message != "200 OK" || l.Time.Unix() != 1796117400 ||
		!slices.Equal(l.Fields, []tunnels.LogField{{"connIndex", "2"}, {"headers", `{"A":["b"]}`}, {"none", "null"}, {"path", "/x"}}) {
		t.Errorf("the first line = %+v", l)
	}
	if l := got[1]; l.Level != tunnels.LogError || l.Event != "cloudflared" || l.Time.IsZero() || !slices.Equal(l.Fields, []tunnels.LogField{{"error", "dial tcp"}}) {
		t.Errorf("the second line = %+v", l)
	}
	for _, in := range []string{``, `{}`, `pong`, `{"type":"other","logs":[{}]}`} {
		if got := tunnels.ParseLines(in); len(got) != 0 {
			t.Errorf("%q = %+v", in, got)
		}
	}
}

// TestLogs asks for one connector's lines from a level up, and connects again with a new token after a drop.
func TestLogs(t *testing.T) {
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session()).Hurry()
	id := find(t, c, "office-gateway").ID
	first, second := dropped(line("info", "a"), "pong"), opened(line("warn", "b"))
	c.Dial = links(first, second)
	var messages []string
	var states []tunnels.LogState
	for l, err := range c.Logs(t.Context(), cftest.AccountID, id, tunnels.LogOptions{ConnectorID: "c1", Level: tunnels.LogInfo}, func(s tunnels.LogState) { states = append(states, s) }) {
		if err != nil {
			t.Fatal(err)
		}
		if messages = append(messages, l.Message); len(messages) == 2 {
			break
		}
	}
	if !slices.Equal(messages, []string{"a", "b"}) {
		t.Errorf("lines %q", messages)
	}
	if want := []tunnels.LogState{tunnels.LogConnecting, tunnels.LogLive, tunnels.LogReconnecting, tunnels.LogLive}; !slices.Equal(states, want) {
		t.Errorf("states %v", states)
	}
	if !first.closed.Load() || !second.closed.Load() {
		t.Error("a connection stays open")
	}
	if got := first.started.Load(); got != `{"filters":{"level":"info"},"type":"start_streaming"}` {
		t.Errorf("the log starts with %v", got)
	}
	u, q := first.address, first.address.Query()
	if u.Scheme != "wss" || u.Host != "management.argotunnel.com" || u.Path != "/logs" || q.Get("connector_id") != "c1" || q.Get("access_token") == "" {
		t.Errorf("connected to %s", u)
	}
	if q.Get("access_token") == second.address.Query().Get("access_token") {
		t.Error("the second connection takes the first one's token")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestLogsAddress keeps the token out of the error of a connection that failed.
func TestLogsAddress(t *testing.T) {
	s := cftest.Demo()
	id := find(t, tunnels.NewClient(s.Session()), "office-gateway").ID
	logs := func(answer func(*http.Request) (*http.Response, error)) (token string, last error) {
		client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Upgrade") == "" {
				return s.RoundTrip(r)
			}
			if token = r.URL.Query().Get("access_token"); r.Header.Get("Authorization") != "" {
				t.Error("the API's token goes to the connector")
			}
			return answer(r)
		})}
		c := tunnels.NewClient(session.New(session.Credentials{Token: cftest.Token}, session.Config{HTTPClient: client}))
		for _, err := range c.Logs(t.Context(), cftest.AccountID, id, tunnels.LogOptions{}, nil) {
			last = err
		}
		return token, last
	}
	token, err := logs(func(*http.Request) (*http.Response, error) { return nil, errors.New("no route to host") })
	if token == "" || err == nil || strings.Contains(err.Error(), token) || session.KindOf(err) != session.KindOffline || session.Message(err) != "no route to host" {
		t.Errorf("no connection: %v", err)
	}
	status := func(code int) func(r *http.Request) (*http.Response, error) {
		return func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: code, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Body: io.NopCloser(&bytes.Buffer{}), Request: r}, nil
		}
	}
	if _, err := logs(status(530)); !errors.Is(err, tunnels.ErrNoConnector) {
		t.Errorf("a connector that is not there: %v", err)
	}
	if token, err := logs(status(http.StatusBadRequest)); err == nil || errors.Is(err, tunnels.ErrNoConnector) || strings.Contains(err.Error(), token) {
		t.Errorf("a refused connection: %v", err)
	}
}

func TestLogsEnd(t *testing.T) {
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session()).Hurry()
	id := find(t, c, "office-gateway").ID
	management := "POST /accounts/" + cftest.AccountID + "/cfd_tunnel/" + id + "/management"
	logs := func(id string) (n int, last error) {
		for _, err := range c.Logs(t.Context(), cftest.AccountID, id, tunnels.LogOptions{}, nil) {
			n++
			last = err
		}
		return n, last
	}
	busy := dropped()
	busy.end = websocket.CloseError{Code: 4002, Reason: "limit exceeded for streaming sessions"}
	c.Dial = links(busy)
	if n, err := logs(id); n != 1 || !errors.Is(err, tunnels.ErrLogsBusy) || count(s, management) != 1 {
		t.Errorf("a connector someone else follows: %d, %v", n, err)
	}
	if n, err := logs("unknown"); n != 1 || session.KindOf(err) != session.KindNotFound {
		t.Errorf("the log of no tunnel: %d, %v", n, err)
	}
	c.Dial = links(dropped(line("info", "a")))
	if n, err := logs(id); n != 2 || err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("a log that cannot connect again: %d, %v", n, err)
	}
	s.Handle("POST /accounts/{account}/cfd_tunnel/{tunnel}/management", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	if n, err := logs(id); n != 1 || session.KindOf(err) != session.KindForbidden {
		t.Errorf("a log without the permission: %d, %v", n, err)
	}
}

// TestDemoLog follows the demo's own connector, whose lines leave out what cloudflared does, and ends without an error.
func TestDemoLog(t *testing.T) {
	c := tunnels.NewClient(cftest.Demo().Session())
	id := find(t, c, "home-lab").ID
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var levels []tunnels.LogLevel
	for l, err := range c.Logs(ctx, cftest.AccountID, id, tunnels.LogOptions{}, nil) {
		if err != nil {
			t.Fatal(err)
		}
		if levels = append(levels, l.Level); len(levels) == 5 {
			cancel()
		}
	}
	if !slices.Contains(levels, tunnels.LogDebug) || !slices.Contains(levels, tunnels.LogError) {
		t.Errorf("levels %q", levels)
	}
	for _, err := range c.Logs(t.Context(), cftest.AccountID, id, tunnels.LogOptions{ConnectorID: "gone"}, nil) {
		if !errors.Is(err, tunnels.ErrNoConnector) {
			t.Errorf("a connector that stopped: %v", err)
		}
	}
}

// wire is the demo's server with sockets of the test's own.
type wire struct {
	*cftest.Server
	dial tunnels.Dialer
}

func (w wire) DialSocket(ctx context.Context, url, protocol string) (tunnels.Socket, error) {
	return w.dial(ctx, url, protocol)
}

func (w wire) start(t *testing.T, width core.Points) *nsgotest.App {
	s := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: w}})
	return nsgotest.Start(t, func(*core.Scope) core.Node { return tunnels.View{Session: s, AccountID: cftest.AccountID} }, nsgotest.Size(width, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
}

// openLog shows the live log of the tunnel called name.
func openLog(app *nsgotest.App, name string) {
	app.WaitFor("text:"+name, 5*time.Second)
	app.Press("text:" + name)
	app.WaitFor("id:tab-log", 5*time.Second)
	app.Press("id:tab-log")
}

func TestLiveLog(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	first, second, third := opened(), opened(), opened()
	app := wire{s, links(first, second, third)}.start(t, 900)
	openLog(app, "office-gateway")
	app.WaitFor("id:log-waiting", wait)
	first.messages <- line("info", "Registered tunnel connection")
	first.messages <- `{"type":"logs","logs":[{"time":"2026-12-01T09:30:00Z","level":"error","event":"http","fields":{"error":"dial tcp 127.0.0.1:8443: connection refused","originService":"https://localhost:8443"}}]}`
	app.WaitFor("text:Registered tunnel connection", wait)
	app.WaitFor("text:originService=https://localhost:8443", wait)
	if label := app.Find("id:log-row >> nth=1").Props.Label; !strings.Contains(label, "Error, dial tcp 127.0.0.1:8443: connection refused, originService=") {
		t.Errorf("the row reads %q", label)
	}
	app.Press("text:dial tcp 127.0.0.1:8443: connection refused")
	app.WaitFor("id:log-details >> text:https://localhost:8443", wait)
	if app.Exists("id:log-details >> text:dial tcp 127.0.0.1:8443: connection refused") {
		t.Error("the error stands in the details too")
	}
	app.Press("id:log-line-close")
	app.WaitForGone("id:log-line", wait)

	app.Type("id:search", "registered")
	app.WaitForGone("text:dial tcp 127.0.0.1:8443: connection refused", wait)
	app.Clear("id:search")
	app.Press("id:log-pause")
	first.messages <- line("info", "Updated to new configuration")
	app.WaitFor("text:Paused, 1 new", wait)
	app.Press("id:log-pause")
	app.WaitFor("text:Updated to new configuration", wait)

	// Another level is another connection to the same connector, beside what came before.
	app.Press("id:log-level")
	app.Press("role:option >> text:Errors")
	app.WaitUntil(wait, func() bool { return first.closed.Load() && second.started.Load() != nil })
	if got := second.started.Load().(string); !strings.Contains(got, `"level":"error"`) {
		t.Errorf("the log starts with %s", got)
	}
	app.Find("text:Registered tunnel connection")
	// Another connector starts an empty log.
	app.Press("id:log-connector")
	app.Press("role:option >> text:/^203.0.113.21/")
	app.WaitUntil(wait, func() bool { return second.closed.Load() && third.started.Load() != nil })
	if was, is := second.address.Query().Get("connector_id"), third.address.Query().Get("connector_id"); was == is || was != first.address.Query().Get("connector_id") {
		t.Errorf("connector %q, then %q", was, is)
	}
	app.WaitFor("id:log-waiting", wait)

	// Leaving the tab lets go of the connector.
	app.Press("id:tab-hostnames")
	app.WaitUntil(wait, third.closed.Load)
}

// TestLogFailure says why there is no log, and connects again when asked to.
func TestLogFailure(t *testing.T) {
	const wait = 5 * time.Second
	busy := dropped()
	busy.end = websocket.CloseError{Code: 4002, Reason: "limit exceeded for streaming sessions"}
	app := wire{cftest.Demo(), links(busy, opened(line("info", "Registered tunnel connection")))}.start(t, 900)
	openLog(app, "home-lab")
	app.WaitFor("text:/Someone else is following/", wait)
	app.Find("text:Disconnected")
	if app.Exists("id:log-connector") {
		t.Error("the only connector can be picked")
	}
	app.Press("id:retry")
	app.WaitFor("text:Registered tunnel connection", wait)
	app.Find("id:log-state >> text:Live")
}

func TestNoLog(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	openLog(app, "ci-runner")
	app.WaitFor("id:no-connectors", 5*time.Second)
}

// TestPhoneLog keeps the log's controls inside a narrow window, with room to read what is searched for.
func TestPhoneLog(t *testing.T) {
	app := start(t, cftest.Demo(), 360, nsgotest.Size(360, 640))
	openLog(app, "office-gateway")
	app.WaitFor("id:log-row >> nth=0", 5*time.Second)
	app.Press("id:log-pause")
	app.WaitFor("text:/Paused, .* new/", 15*time.Second)
	app.Advance(time.Second)
	for _, id := range []string{"id:tab-log", "id:search", "id:log-level", "id:log-connector", "id:log-state", "id:log-pause", "id:log-clear"} {
		if f := app.Find(id).WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
			t.Errorf("%s stands at %v, past a window of 360 points", id, f)
		}
	}
	if w := app.Find("id:search").Frame.Size.Width; w < 140 {
		t.Errorf("the search field is %v wide", w)
	}
	app.Screenshot("phone-live-log")
	app.Press("id:log-row >> nth=0")
	app.WaitFor("id:log-details", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("phone-log-line")
}

// TestLookLog saves how the live log looks; only a run on a platform draws.
func TestLookLog(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	openLog(app, "office-gateway")
	app.WaitFor("text:/Unable to reach the origin service/", 5*time.Second)
	// The new connection sends the lines from just before once more, which would stand under those that came.
	app.Press("id:log-clear")
	app.Press("id:log-level")
	app.Press("role:option >> text:All levels")
	app.WaitFor("text:/GET https:/", 5*time.Second)
	app.WaitFor("text:/Unable to reach the origin service/", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("live-log")
	app.Press("text:/Unable to reach the origin service/ >> nth=0")
	app.WaitFor("id:log-details", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("log-line")
}
