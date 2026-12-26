package workers_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const account = cftest.AccountID

func sent(s *cftest.Server, prefix string) (found []string) {
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, prefix) {
			found = append(found, r)
		}
	}
	return found
}

func TestScripts(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	list, err := c.List(ctx, account)
	if err != nil || len(list) != 6 || list[0].Name != "acme-api" || !slices.Equal(list[0].Handlers, []string{"fetch", "scheduled"}) || list[0].Modified.IsZero() || list[0].UsageModel != "standard" {
		t.Fatalf("List = %+v, %v", list, err)
	}
	settings, err := c.Settings(ctx, account, "acme-api")
	if err != nil || settings.CompatibilityDate != "2026-11-02" || settings.Placement != "smart" || len(settings.Bindings) != 12 {
		t.Fatalf("Settings = %+v, %v", settings, err)
	}
	for _, want := range []workers.Binding{{Name: "UPLOADS", Type: "r2_bucket", Target: "customer-uploads"}, {Name: "LIMITS", Type: "json", Target: `{"burst":20,"perMinute":120}`}, {Name: "AI", Type: "ai"}, {Name: "SESSION_KEY", Type: "secret_text"},
		{Name: "PROFILES", Type: "kv_namespace", Target: "0f2ac74b498b48028cb68387c421e279"}, {Name: "ROOMS", Type: "durable_object_namespace", Target: "8c1f0a77f1b14d6f9a5ad2b1c7e60d11", Class: "ChatRoom"}} {
		if !slices.Contains(settings.Bindings, want) {
			t.Errorf("no binding %+v in %+v", want, settings.Bindings)
		}
	}
	if err := c.Delete(ctx, account, "auth", false); session.KindOf(err) != session.KindOther {
		t.Fatalf("deleting a Worker another is bound to: %v", err)
	}
	if err := c.Delete(ctx, account, "auth", true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Settings(ctx, account, "auth"); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("a deleted Worker's settings: %v", err)
	}
}

// TestPlacement reads the hints a Worker is placed by, which the API gives beside the mode, without it, or in a list.
func TestPlacement(t *testing.T) {
	s := cftest.Demo()
	c := workers.NewClient(s.Session())
	for placement, want := range map[string]string{
		`{}`:                         "",
		`{"mode":"smart"}`:           "smart",
		`{"region":"aws:us-east-1"}`: "aws:us-east-1",
		`{"mode":"targeted","hostname":"api.example.com"}`:           "api.example.com",
		`{"mode":"targeted","target":[{"host":"203.0.113.7:5432"}]}`: "203.0.113.7:5432",
	} {
		s.Handle("GET /accounts/{account}/workers/scripts/{script}/settings", func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"bindings": []any{}, "compatibility_date": "2026-11-02", "placement": json.RawMessage(placement)})
		})
		if got, err := c.Settings(t.Context(), account, "acme-api"); err != nil || got.Placement != want {
			t.Errorf("Placement of %s = %q, %v; want %q", placement, got.Placement, err, want)
		}
	}
}

// TestPreviewDomains tells a domain that leads to the Worker from one that takes its previews alone.
func TestPreviewDomains(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	if err := s.Session().JSON(ctx, http.MethodPut, "accounts/"+account+"/workers/domains", nil, map[string]any{"hostname": "previews.example.com", "service": "acme-api", "zone_id": cftest.ZoneID, "zone_name": "example.com", "enabled": false, "previews_enabled": true}, nil); err != nil {
		t.Fatal(err)
	}
	list, err := c.Domains(ctx, account, "acme-api")
	if err != nil || len(list) != 2 || !list[0].Enabled || list[0].Previews || list[1].Enabled || !list[1].Previews {
		t.Fatalf("Domains = %+v, %v", list, err)
	}
	if d, err := c.AttachDomain(ctx, account, "acme-api", "previews.example.com"); err != nil || !d.Enabled || !d.Previews {
		t.Errorf("a domain for previews leads to the Worker as %+v, %v", d, err)
	}
	if d, err := c.AttachDomain(ctx, account, "acme-api", "app.example.com"); err != nil || !d.Enabled || d.Previews {
		t.Fatalf("AttachDomain = %+v, %v", d, err)
	}
}

func TestCreate(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	up := workers.Upload{Name: "hello", File: "hello.mjs", Source: []byte("export default { fetch: () => new Response('hi') }"), CompatibilityDate: "2026-12-01"}
	if err := c.Create(ctx, account, up); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(ctx, account, up); !errors.Is(err, workers.ErrExists) {
		t.Fatalf("a second Create = %v", err)
	}
	modules, err := c.Source(ctx, account, "hello")
	if err != nil || len(modules) != 1 || modules[0].Name != "hello.mjs" || !modules[0].Main || string(modules[0].Content) != string(up.Source) {
		t.Fatalf("Source = %+v, %v", modules, err)
	}
	if s, err := c.Settings(ctx, account, "hello"); err != nil || s.CompatibilityDate != "2026-12-01" {
		t.Fatalf("Settings = %+v, %v", s, err)
	}
	up.Name, up.Source = "broken", []byte("syntax error")
	if err := c.Create(ctx, account, up); err == nil || !strings.Contains(session.Message(err), "SyntaxError") {
		t.Fatalf("Create of broken code = %v", err)
	}
}

func TestSecrets(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	if err := c.AddSecret(ctx, account, "acme-api", "API_TOKEN", "hush"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteSecret(ctx, account, "acme-api", "SESSION_KEY"); err != nil {
		t.Fatal(err)
	}
	// Nobody could read back a value that was replaced by mistake.
	s := cftest.Demo()
	if err := workers.NewClient(s.Session()).AddSecret(ctx, account, "acme-api", "STRIPE_SECRET", "other"); !errors.Is(err, workers.ErrSecretExists) || len(sent(s, "PUT ")) != 0 {
		t.Fatalf("AddSecret of a name in use = %v, sent %v", err, s.Requests())
	}
	list, err := c.Secrets(ctx, account, "acme-api")
	if want := []workers.Secret{{"API_TOKEN", "secret_text"}, {"STRIPE_SECRET", "secret_text"}}; err != nil || !slices.Equal(list, want) {
		t.Fatalf("Secrets = %+v, %v", list, err)
	}
}

func TestVersions(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	first, more, err := c.Versions(ctx, account, "acme-api", 1)
	if err != nil || !more || len(first) != 25 || first[0].Number != 31 || first[10].TriggeredBy != "secret" {
		t.Fatalf("Versions = %+v, %v, %v", first, more, err)
	}
	rest, more, err := c.Versions(ctx, account, "acme-api", 2)
	if err != nil || more || len(rest) != 6 || rest[5].Number != 1 {
		t.Fatalf("the last Versions = %+v, %v, %v", rest, more, err)
	}
	v, err := c.Version(ctx, account, "acme-api", first[0].ID)
	if err != nil || v.Number != 31 || len(v.Bindings) != 12 || v.CompatibilityDate == "" || !slices.Contains(v.Handlers, "scheduled") {
		t.Fatalf("Version = %+v, %v", v, err)
	}
	deployments, more, err := c.Deployments(ctx, account, "acme-api", 1)
	if err != nil || !more || len(deployments[0].Shares) != 2 || deployments[0].Shares[0] != (workers.Share{VersionID: first[1].ID, Percentage: 90}) {
		t.Fatalf("Deployments = %+v, %v, %v", deployments, more, err)
	}
	if err := c.Deploy(ctx, account, "acme-api", []workers.Share{{VersionID: first[2].ID, Percentage: 100}}, "Back to 29", false); err != nil {
		t.Fatal(err)
	}
	if now, _, err := c.Deployments(ctx, account, "acme-api", 1); err != nil || now[0].Message != "Back to 29" || now[0].Shares[0].VersionID != first[2].ID {
		t.Fatalf("Deployments after Deploy = %+v, %v", now, err)
	}
	old := []workers.Share{{VersionID: rest[0].ID, Percentage: 100}}
	if err := c.Deploy(ctx, account, "acme-api", old, "", false); !workers.SecretsChanged(err) {
		t.Fatalf("Deploy of a version from before a secret = %v", err)
	}
	if err := c.Deploy(ctx, account, "acme-api", old, "", true); err != nil {
		t.Fatal(err)
	}
}

func TestTriggers(t *testing.T) {
	s := cftest.Demo()
	c, ctx := workers.NewClient(s.Session()), t.Context()
	dev, err := c.WorkersDev(ctx, account, "acme-api")
	if err != nil || dev.Host("acme-api") != "acme-api.acme-labs.workers.dev" || !dev.Enabled {
		t.Fatalf("WorkersDev = %+v, %v", dev, err)
	}
	on, off := true, false
	if _, err := c.SetWorkersDev(ctx, account, "acme-api", nil, &on); err != nil {
		t.Fatal(err)
	}
	if set, err := c.SetWorkersDev(ctx, account, "acme-api", &off, nil); err != nil || set.Enabled || !set.Previews || set.Subdomain != "acme-labs" {
		t.Fatalf("SetWorkersDev = %+v, %v", set, err)
	}
	if dev, _ := c.WorkersDev(ctx, account, "acme-api"); dev.Enabled || !dev.Previews {
		t.Fatalf("WorkersDev after a change = %+v", dev)
	}

	d, err := c.AttachDomain(ctx, account, "acme-api", " https://V2.api.Example.com./ ")
	if err != nil || d.Hostname != "v2.api.example.com" || d.Zone != "example.com" {
		t.Fatalf("AttachDomain = %+v, %v", d, err)
	}
	if _, err := c.AttachDomain(ctx, account, "acme-api", "api.example.org"); !errors.Is(err, workers.ErrNoZone) {
		t.Fatalf("AttachDomain of another's = %v", err)
	}
	if err := c.DetachDomain(ctx, account, d.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := c.Domains(ctx, account, "acme-api"); err != nil || len(list) != 1 || list[0].Hostname != "api.example.com" {
		t.Fatalf("Domains = %+v, %v", list, err)
	}

	if err := c.AddRoute(ctx, account, "acme-api", "*.example.com/v2/*"); err != nil {
		t.Fatal(err)
	}
	routes, err := c.Routes(ctx, account, "acme-api")
	if err != nil || len(routes) != 2 || routes[0].Pattern != "*.example.com/v2/*" {
		t.Fatalf("Routes = %+v, %v", routes, err)
	}
	if err := c.DeleteRoute(ctx, account, routes[0]); err != nil {
		t.Fatal(err)
	}
	if routes, _ := c.Routes(ctx, account, "acme-api"); len(routes) != 1 {
		t.Fatalf("Routes after a delete = %+v", routes)
	}

	if err := c.ReplaceCron(ctx, account, "acme-api", "0 6 * * MON", "0  7 * * MON"); err != nil {
		t.Fatal(err)
	}
	if err := c.ReplaceCron(ctx, account, "acme-api", "", "every day"); err == nil || !strings.Contains(session.Message(err), "invalid cron") {
		t.Fatalf("a cron of nonsense = %v", err)
	}
	if crons, err := c.Crons(ctx, account, "acme-api"); err != nil || !slices.Equal(crons, []string{"*/30 * * * *", "0 7 * * MON"}) {
		t.Fatalf("Crons = %v, %v", crons, err)
	}
	// None left is an empty list to the API, not a missing one.
	body := ""
	s.Handle("PUT /accounts/{account}/workers/scripts/{script}/schedules", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Result(map[string]any{"schedules": []any{}})
	})
	if err := c.SetCrons(ctx, account, "acme-api", nil); err != nil || strings.TrimSpace(body) != "[]" {
		t.Fatalf("SetCrons of none sent %q, %v", body, err)
	}
}

// TestLostAnswer sends once what would do its work twice, and takes a deletion whose answer was lost for done when the next one finds nothing.
func TestLostAnswer(t *testing.T) {
	s, ctx := cftest.Demo(), t.Context()
	c := workers.NewClient(s.Session())
	lost := cftest.Refuse(http.StatusBadGateway, 0, "Bad gateway")
	for pattern, call := range map[string]func() error{
		"POST /zones/{zone}/workers/routes": func() error { return c.AddRoute(ctx, account, "acme-api", "example.com/x/*") },
		"POST /accounts/{account}/workers/scripts/{script}/deployments": func() error {
			return c.Deploy(ctx, account, "acme-api", []workers.Share{{VersionID: "v", Percentage: 100}}, "", false)
		},
	} {
		n := 0
		s.Handle(pattern, func(*cftest.Request) cftest.Response { n++; return lost })
		if err := call(); err == nil || n != 1 {
			t.Errorf("%s was sent %d times: %v", pattern, n, err)
		}
	}
	for pattern, call := range map[string]func() error{
		"DELETE /accounts/{account}/workers/scripts/{script}":                  func() error { return c.Delete(ctx, account, "acme-api", false) },
		"DELETE /accounts/{account}/workers/scripts/{script}/secrets/{secret}": func() error { return c.DeleteSecret(ctx, account, "acme-api", "X") },
		"DELETE /accounts/{account}/workers/domains/{domain}":                  func() error { return c.DetachDomain(ctx, account, "x") },
		"DELETE /zones/{zone}/workers/routes/{route}":                          func() error { return c.DeleteRoute(ctx, account, workers.Route{ID: "x", Pattern: "example.com/*"}) },
	} {
		n := 0
		s.Handle(pattern, func(*cftest.Request) cftest.Response {
			if n++; n == 1 {
				return lost
			}
			return cftest.Refuse(http.StatusNotFound, 10007, "not found")
		})
		if err := call(); err != nil || n != 2 {
			t.Errorf("%s was sent %d times: %v", pattern, n, err)
		}
	}
}

func TestMetrics(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	for period, points := range map[workers.Period]int{workers.Last24Hours: 24, workers.Last7Days: 7, workers.Last30Days: 30} {
		m, err := c.Metrics(ctx, account, "acme-api", period)
		if err != nil || len(m.Requests.Values) != points || len(m.Requests.Times) != points || m.Requests.Values[0] == 0 || m.Requests.Values[points-1] == 0 || m.CPUP50.Total != 2.14 || m.WallP99.Total != 412 || m.WallP50.Values[0] == 0 || m.Errors.Total == 0 {
			t.Fatalf("Metrics = %+v, %v", m, err)
		}
		for name, s := range map[string]workers.Series{"requests": m.Requests, "errors": m.Errors, "subrequests": m.Subrequests} {
			total := 0.0
			for _, v := range s.Values {
				total += v
			}
			if total != s.Total {
				t.Errorf("the %s add up to %v of %v", name, total, s.Total)
			}
		}
		runs := 0
		for _, o := range m.Outcomes {
			runs += o.Runs
		}
		if len(m.Outcomes) != 4 || m.Outcomes[0].Status != "success" || float64(runs) != m.Requests.Total {
			t.Errorf("Outcomes = %+v of %v", m.Outcomes, m.Requests.Total)
		}
	}
	if m, err := c.Metrics(ctx, account, "unknown", workers.Last7Days); err != nil || m.Requests.Total != 0 || len(m.Requests.Values) != 7 || len(m.Outcomes) != 0 {
		t.Fatalf("Metrics of a Worker nobody asked = %+v, %v", m, err)
	}
}

func TestSource(t *testing.T) {
	c := workers.NewClient(cftest.Demo().Session())
	modules, err := c.Source(t.Context(), account, "acme-api")
	if err != nil || len(modules) != 4 {
		t.Fatalf("Source = %+v, %v", modules, err)
	}
	if m := modules[0]; m.Name != "index.js" || !m.Main || !strings.Contains(string(m.Content), "export default") {
		t.Errorf("the main module is %+v", m)
	}
	if m := modules[1]; m.Name != "lib/auth.js" || m.Main {
		t.Errorf("the second module is %q", m.Name)
	}
	if m := modules[3]; m.Name != "resize.wasm" || m.IsText() {
		t.Errorf("the last module is %q, text: %v", m.Name, m.IsText())
	}
	// A script in the service worker syntax is one file without a form.
	if m, err := workers.ParseSource("application/javascript", "", strings.NewReader("addEventListener()")); err != nil || len(m) != 1 || !m[0].Main || !m[0].IsText() {
		t.Errorf("a service worker's source = %+v, %v", m, err)
	}
	if m, err := workers.ParseSource("multipart/form-data; boundary=x", "a.js", strings.NewReader("--x\r\nContent-Disposition: form-data; name=\"a.js\"\r\n\r\ncut")); err == nil {
		t.Errorf("a source cut short = %+v", m)
	}
}

func TestEvents(t *testing.T) {
	for name, test := range map[string]struct {
		in   string
		want func(workers.Event) bool
	}{
		"request": {`{"outcome":"ok","eventTimestamp":1796117400000,"event":{"request":{"url":"https://a.example.com/x","method":"get"},"response":{"status":201}},"logs":[{"level":"log","message":["n",3,{"a": [1]},null,true],"timestamp":1796117400001}],"exceptions":[]}`,
			func(e workers.Event) bool {
				return e.Trigger == workers.TriggerRequest && e.Method == "GET" && e.Status == 201 && !e.Failed() && e.Logs[0].Text == `n 3 {"a":[1]} null true` && e.Time.Unix() == 1796117400
			}},
		"exception": {`{"outcome":"exception","event":{"request":{"url":"https://a.example.com/","method":"POST"}},"exceptions":[{"name":"TypeError","message":"x is undefined","stack":"at a","timestamp":1}],"logs":[]}`,
			func(e workers.Event) bool {
				return e.Failed() && e.Status == 0 && e.Exceptions[0].Name == "TypeError" && e.Exceptions[0].Message == "x is undefined"
			}},
		"canceled": {`{"outcome":"canceled","event":{"request":{"url":"https://a.example.com/","method":"GET"}}}`, func(e workers.Event) bool { return !e.Failed() }},
		"cron": {`{"outcome":"exceededCpu","event":{"cron":"* * * * *","scheduledTime":1796117400000}}`, func(e workers.Event) bool {
			return e.Trigger == workers.TriggerCron && e.Subject == "* * * * *" && e.Failed()
		}},
		"alarm": {`{"outcome":"ok","event":{"scheduledTime":"2026-12-01T09:30:00Z"}}`, func(e workers.Event) bool { return e.Trigger == workers.TriggerAlarm }},
		"queue": {`{"outcome":"ok","event":{"queue":"jobs","batchSize":4}}`, func(e workers.Event) bool { return e.Trigger == workers.TriggerQueue && e.Subject == "jobs" }},
		"email": {`{"outcome":"ok","event":{"mailFrom":"a@example.com","rcptTo":"b@example.com","rawSize":3}}`, func(e workers.Event) bool { return e.Trigger == workers.TriggerEmail && e.Subject == "b@example.com" }},
		"rpc":   {`{"outcome":"ok","entrypoint":"Admin","event":{"rpcMethod":"list"}}`, func(e workers.Event) bool { return e.Trigger == workers.TriggerRPC && e.Subject == "Admin.list" }},
		"notice": {`{"event":{"type":"overload","message":"Tail is sampling."}}`, func(e workers.Event) bool {
			return e.Trigger == workers.TriggerNotice && e.Subject == "Tail is sampling." && !e.Failed()
		}},
		"nothing": {`{"outcome":"ok","event":null}`, func(e workers.Event) bool { return e.Trigger == workers.TriggerOther && !e.Time.IsZero() }},
	} {
		if e, ok := workers.ParseEvent(test.in); !ok || !test.want(e) {
			t.Errorf("%s = %+v, %v", name, e, ok)
		}
	}
	for _, in := range []string{`{}`, `pong`, ``} {
		if e, ok := workers.ParseEvent(in); ok {
			t.Errorf("%q = %+v", in, e)
		}
	}
}

// link is a socket whose messages a test sends; closing the channel drops the connection.
type link struct {
	messages chan string
	deaf     bool
	closed   atomic.Bool
}

func (l *link) Read(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case m, ok := <-l.messages:
		if !ok {
			return nil, errors.New("connection reset")
		}
		return []byte(m), nil
	}
}

func (l *link) Write(context.Context, []byte) error { return nil }

func (l *link) Ping(ctx context.Context) error {
	if l.deaf {
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (l *link) Close() error { l.closed.Store(true); return nil }

func request(path string) string {
	return `{"outcome":"ok","event":{"request":{"url":"https://a.example.com/` + path + `","method":"GET"},"response":{"status":200}},"logs":[],"exceptions":[]}`
}

// links returns a dialer that hands out all, one a connection, then refuses.
func links(all ...*link) workers.Dialer {
	return func(_ context.Context, _, protocol string) (workers.Socket, error) {
		if len(all) == 0 || protocol != "trace-v1" {
			return nil, errors.New("connection refused")
		}
		l := all[0]
		all = all[1:]
		return l, nil
	}
}

func opened(messages ...string) *link {
	l := &link{messages: make(chan string, len(messages))}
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

const tails = "/accounts/" + account + "/workers/scripts/acme-api/tails"

// TestTail connects again after a drop and a link that no longer answers, skips what is no event, and deletes every tail it made.
func TestTail(t *testing.T) {
	s := cftest.Demo()
	c := workers.NewClient(s.Session()).Hurry()
	deaf := opened(request("b"))
	deaf.deaf = true
	last := opened(request("c"))
	c.Dial = links(dropped(request("a"), "pong"), deaf, last)
	var paths []string
	var states []workers.TailState
	for e, err := range c.Tail(t.Context(), account, "acme-api", func(s workers.TailState) { states = append(states, s) }) {
		if err != nil {
			t.Fatal(err)
		}
		paths = append(paths, strings.TrimPrefix(e.URL, "https://a.example.com/"))
		if len(paths) == 3 {
			break
		}
	}
	if !slices.Equal(paths, []string{"a", "b", "c"}) {
		t.Errorf("events %v", paths)
	}
	if want := []workers.TailState{workers.TailConnecting, workers.TailLive, workers.TailReconnecting, workers.TailLive, workers.TailReconnecting, workers.TailLive}; !slices.Equal(states, want) {
		t.Errorf("states %v", states)
	}
	if made, deleted := len(sent(s, "POST "+tails)), len(sent(s, "DELETE "+tails)); made != 3 || deleted != 3 {
		t.Errorf("%d tails made, %d deleted", made, deleted)
	}
	if !last.closed.Load() {
		t.Error("the last connection stays open")
	}
}

// TestTailAddress keeps a tail's address, which is all it takes to listen, out of the error of a connection that failed.
func TestTailAddress(t *testing.T) {
	s := cftest.Demo()
	var address string
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Upgrade") != "" {
			address = r.URL.Host + r.URL.Path
			return nil, errors.New("no route to host")
		}
		return s.RoundTrip(r)
	})}
	c := workers.NewClient(session.New(session.Credentials{Token: cftest.Token}, session.Config{HTTPClient: client}))
	for _, err := range c.Tail(t.Context(), account, "acme-api", nil) {
		if address == "" || strings.Contains(err.Error(), address) || session.KindOf(err) != session.KindOffline || session.Message(err) != "no route to host" {
			t.Errorf("connecting to %q: kind %d, %v", address, session.KindOf(err), err)
		}
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTailGivesUp(t *testing.T) {
	s := cftest.Demo()
	c := workers.NewClient(s.Session()).Hurry()
	tail := func(script string) (n int, last error) {
		for _, err := range c.Tail(t.Context(), account, script, nil) {
			n++
			last = err
		}
		return n, last
	}
	c.Dial = links()
	if n, err := tail("acme-api"); n != 1 || err == nil || len(sent(s, "POST "+tails)) != 1 {
		t.Errorf("a tail that never connects: %d, %v", n, err)
	}
	if n, err := tail("unknown"); n != 1 || session.KindOf(err) != session.KindNotFound {
		t.Errorf("a tail of no Worker: %d, %v", n, err)
	}
	c.Dial = links(dropped(request("a")))
	if n, err := tail("acme-api"); n != 2 || err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("a tail that cannot connect again: %d, %v", n, err)
	}
	// A Worker deleted meanwhile is not asked for again and again.
	c.Dial = func(context.Context, string, string) (workers.Socket, error) {
		s.Handle("POST /accounts/{account}/workers/scripts/{script}/tails", func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusNotFound, 10007, "This Worker does not exist on your account.")
		})
		return dropped(), nil
	}
	before := len(sent(s, "POST "+tails))
	if n, err := tail("acme-api"); n != 1 || session.KindOf(err) != session.KindNotFound || len(sent(s, "POST "+tails)) != before+2 {
		t.Errorf("a tail of a deleted Worker: %d, %v", n, err)
	}
}

// TestTailCanceled ends without an error, and still deletes the tail.
func TestTailCanceled(t *testing.T) {
	s := cftest.Demo()
	c := workers.NewClient(s.Session())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	n := 0
	for e, err := range c.Tail(ctx, account, "acme-api", nil) {
		if err != nil {
			t.Fatal(err)
		}
		if n++; n == 1 && (e.Trigger != workers.TriggerRequest || !strings.HasPrefix(e.URL, "https://api.example.com/")) {
			t.Errorf("the demo's first event is %+v", e)
		}
		cancel()
	}
	if n == 0 || len(sent(s, "DELETE "+tails)) != 1 {
		t.Errorf("%d events, requests %v", n, s.Requests())
	}
}

// TestSecretDots deletes no script for the name of a secret: "secrets/.." is the script itself.
func TestSecretDots(t *testing.T) {
	var asked []string
	s := session.New(session.Credentials{Token: "t"}, session.Config{HTTPClient: &http.Client{Transport: recorded{&asked}}})
	for _, name := range []string{"..", "."} {
		if err := workers.NewClient(s).DeleteSecret(t.Context(), account, "acme-api", name); err == nil {
			t.Errorf("the secret %q is deleted", name)
		}
	}
	if len(asked) > 0 {
		t.Errorf("sent %q", asked)
	}
}

type recorded struct{ asked *[]string }

func (r recorded) RoundTrip(req *http.Request) (*http.Response, error) {
	*r.asked = append(*r.asked, req.Method+" "+req.URL.EscapedPath())
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"success":true,"result":null}`)), Request: req}, nil
}

// TestRefusedWithOK takes an answer for the refusal it says it is, though its status is that of a success.
func TestRefusedWithOK(t *testing.T) {
	s := faulty.New(cftest.Demo())
	c, ctx := workers.NewClient(s.Session()), t.Context()
	no := faulty.Answer(http.StatusOK, "application/json", `{"success":false,"errors":[{"code":10013,"message":"Not today"}],"messages":[],"result":null}`)
	s.Fail(faulty.At(http.MethodPut, "/scripts/hello"), no)
	if err := c.Create(ctx, account, workers.Upload{Name: "hello", File: "hello.mjs", Source: []byte("export default {}")}); session.Message(err) != "Not today (10013)" {
		t.Errorf("Create = %v", err)
	}
	s.Fail(faulty.At(http.MethodGet, "/versions"), no)
	if list, _, err := c.Versions(ctx, account, "acme-api", 1); session.Message(err) != "Not today (10013)" {
		t.Errorf("Versions = %v, %v", list, err)
	}
}
