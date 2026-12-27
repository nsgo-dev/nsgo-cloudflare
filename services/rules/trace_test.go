package rules_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules"
)

func TestTraceClient(t *testing.T) {
	for text, want := range map[string]string{"example.com": "https://example.com/", " http://example.com/a?b=c ": "http://example.com/a?b=c", "https://example.com:8443": "https://example.com:8443/", "": "", "ftp://example.com": "", "https://": "", "https://exa mple.com": ""} {
		if got, ok := rules.TraceURL(text); got != want || ok != (want != "") {
			t.Errorf("TraceURL(%q) = %q, %v", text, got, ok)
		}
	}
	s := cftest.Demo()
	var sent map[string]any
	s.Handle("POST /accounts/{account}/request-tracer/trace", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Raw("application/json", []byte(`{"success":true,"result":{"trace":[{"type":"ruleset","step_name":"http_request_dynamic_redirect","matched":true,"trace":[{"type":"rule","step_name":"r1","action":"redirect","matched":true,"trace":null}]},{"step_name":"workers"}]}}`))
	})
	got, err := rules.NewClient(s.Session()).Trace(t.Context(), cftest.AccountID, rules.Trace{URL: "example.com/old", Method: http.MethodDelete, Country: "jp"})
	if err != nil || got.Status != 0 || len(got.Steps) != 2 || !got.Steps[0].Matched || len(got.Steps[0].Steps) != 1 || got.Steps[0].Steps[0].Action != "redirect" || got.Steps[1].ID != "workers" {
		t.Fatalf("Trace = %+v, %v", got, err)
	}
	// Whatever the method, nothing is to happen at the origin.
	if body, _ := json.Marshal(sent); string(body) != `{"context":{"geoloc":{"iso_code":"JP"}},"method":"DELETE","skip_response":true,"url":"https://example.com/old"}` {
		t.Errorf("sent %s", body)
	}
	s.Handle("POST /accounts/{account}/request-tracer/trace", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	if got, err := rules.NewClient(s.Session()).Trace(t.Context(), cftest.AccountID, rules.Trace{URL: "example.com", Method: http.MethodGet}); err != nil || len(got.Steps) != 0 {
		t.Errorf("Trace without a result = %+v, %v", got, err)
	}
}

// openTrace starts the view of a zone that knows its account at the trace.
func openTrace(t *testing.T, s *cftest.Server, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return rules.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID}
	}, nsgotest.Size(width, 760), nsgotest.Environment(env))
	app.WaitFor("text:Careers moved", wait)
	app.Press("id:more")
	app.WaitFor("id:trace-request", wait)
	app.Press("id:trace-request")
	app.WaitFor("id:trace-url", wait)
	app.Advance(time.Second)
	return app
}

func TestTrace(t *testing.T) {
	for _, width := range []core.Points{desk, 360} {
		s := cftest.Demo()
		app := openTrace(t, s, width, mac("en-US", false))
		if app.Find("id:trace-url").Text != "https://example.com/" {
			t.Errorf("it starts at %q", app.Find("id:trace-url").Text)
		}
		app.Clear("id:trace-url")
		if app.Enabled("id:trace-run") {
			t.Error("nothing can be traced")
		}
		app.Type("id:trace-url", "example.com/jobs")
		app.Type("id:trace-country", "Japan")
		if app.Enabled("id:trace-run") {
			t.Error("a country's name can be sent")
		}
		app.Clear("id:trace-country")
		app.Press("id:trace-run")
		app.WaitFor("id:trace-step >> text:Careers moved", wait)
		app.Find("id:trace-step >> text:Redirect")
		app.Find("id:trace-group >> text:Request headers")
		if app.Exists("text:Old shop to the new one") || app.Exists("text:Lost pages") {
			t.Error("rules that did not match show")
		}
		app.ScrollIntoView("id:trace-all")
		app.Press("id:trace-all")
		app.WaitFor("text:Old shop to the new one", wait)
		app.WaitFor("text:Logins from abroad", wait)
		app.ScrollIntoView("text:Careers moved")
		app.Press("text:Careers moved")
		app.WaitFor("id:rule-page", wait)
		if got := app.Find("id:rule-page >> id:form-name").Text; got != "Careers moved" {
			t.Errorf("it opened %q", got)
		}
	}
}

// TestTraceAgain shows the steps of the second request, not those of the first in their places.
func TestTraceAgain(t *testing.T) {
	s := cftest.Demo()
	steps := func(phase, rule string) string {
		return `{"success":true,"result":{"status_code":200,"trace":[{"type":"ruleset","step_name":"` + phase + `","matched":true,"trace":[{"type":"rule","step_name":"r","description":"` + rule + `","action":"rewrite","matched":true}]}]}}`
	}
	s.Handle("POST /accounts/{account}/request-tracer/trace", func(r *cftest.Request) cftest.Response {
		var in struct{ URL string }
		if r.Decode(&in); strings.HasSuffix(in.URL, "/two") {
			return cftest.Raw("application/json", []byte(steps("http_request_cache_settings", "Second rule")))
		}
		return cftest.Raw("application/json", []byte(steps("http_request_dynamic_redirect", "First rule")))
	})
	app := openTrace(t, s, desk, mac("en-US", false))
	app.Press("id:trace-run")
	app.WaitFor("id:trace-step >> text:First rule", wait)
	app.Find("id:trace-group >> text:Redirects")
	app.Clear("id:trace-url")
	app.Type("id:trace-url", "https://example.com/two")
	app.Press("id:trace-run")
	app.WaitFor("id:trace-step >> text:Second rule", wait)
	if app.Exists("text:First rule") || app.Exists("id:trace-group >> text:Redirects") {
		t.Error("the first trace still shows")
	}
}

// TestTraceRefused says why a trace failed, and keeps the result before it.
func TestTraceRefused(t *testing.T) {
	app := openTrace(t, cftest.Demo(), desk, mac("en-US", false))
	app.Press("id:trace-run")
	app.WaitFor("id:trace-status >> text:200", wait)
	app.Clear("id:trace-url")
	app.Type("id:trace-url", "https://example.net/")
	app.Press("id:trace-run")
	app.WaitFor("text:/does not belong to the account/", wait)
	app.Find("id:trace-status")
}

// TestNoTrace leaves the trace out where the view does not know the account.
func TestNoTrace(t *testing.T) {
	app := open(t, cftest.Demo(), cftest.ZoneID, "managed")
	app.WaitFor("id:menu", wait)
	if app.Exists("id:more") {
		t.Error("there is a trace without an account")
	}
}

func TestLookTrace(t *testing.T) {
	for prefix, look := range map[string]struct {
		width core.Points
		env   core.Environment
	}{"": {desk, mac("en-US", false)}, "phone-": {360, mac("en-US", false)}, "zh-": {desk, mac("zh-Hans", false)}} {
		app := openTrace(t, cftest.Demo(), look.width, look.env)
		app.Clear("id:trace-url")
		app.Type("id:trace-url", "https://example.com/jobs")
		app.Press("id:trace-run")
		app.WaitFor("id:trace-step >> text:Careers moved", wait)
		app.Advance(time.Second)
		app.Screenshot(prefix + "trace")
	}
}
