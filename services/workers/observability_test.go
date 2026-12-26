package workers_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestObservability(t *testing.T) {
	c := workers.NewClient(cftest.Demo().Session())
	all := workers.Recording{Rate: 1, Stored: true}
	for script, want := range map[string]workers.Observability{
		"acme-api":    {Logs: workers.Recording{Enabled: true, Rate: 1, Stored: true}, Invocations: true, Traces: all},
		"auth":        {Logs: workers.Recording{Enabled: true, Rate: .1, Stored: true}, Invocations: true, Traces: workers.Recording{Enabled: true, Rate: .05, Stored: true}},
		"docs-search": {Logs: workers.Recording{Enabled: true, Rate: 1, Destinations: []string{"grafana-logs"}}, Invocations: true, Traces: all},
		// It was never set, which the API answers with null.
		"webhooks": {Logs: all, Invocations: true, Traces: all},
	} {
		got, err := c.Observability(t.Context(), account, script)
		same := func(a, b workers.Recording) bool {
			return a.Enabled == b.Enabled && a.Rate == b.Rate && a.Stored == b.Stored && slices.Equal(a.Destinations, b.Destinations)
		}
		if err != nil || !same(got.Logs, want.Logs) || !same(got.Traces, want.Traces) || got.Invocations != want.Invocations {
			t.Errorf("%s: %+v, %v", script, got, err)
		}
	}
	if _, err := c.Observability(t.Context(), account, "gone"); session.KindOf(err) != session.KindNotFound {
		t.Errorf("a Worker that is not there: %v", err)
	}
}

// TestObservabilityShorthand reads the logs' switch and rate from the object's own, which Wrangler's short form sets.
func TestObservabilityShorthand(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/workers/scripts/{script}/script-settings", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"observability": map[string]any{"enabled": true, "head_sampling_rate": .25}})
	})
	got, err := workers.NewClient(s.Session()).Observability(t.Context(), account, "acme-api")
	if err != nil || !got.Logs.Enabled || got.Logs.Rate != .25 || got.Traces.Enabled || got.Traces.Rate != 1 {
		t.Fatalf("%+v, %v", got, err)
	}
}

// TestSetObservability sends back what it does not change, and none of the nulls it was given.
func TestSetObservability(t *testing.T) {
	s := cftest.Demo()
	var sent map[string]any
	c := workers.NewClient(detour{s, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), "null") {
				t.Errorf("sent %s", body)
			}
			var in struct{ Observability map[string]any }
			if err := json.Unmarshal(body, &in); err != nil {
				t.Error(err)
			}
			sent, r.Body = in.Observability, io.NopCloser(bytes.NewReader(body))
		}
		return s.RoundTrip(r)
	}}.session())
	ctx := t.Context()

	got, err := c.SetObservability(ctx, account, "auth", func(o *workers.Observability) { o.Logs.Enabled, o.Logs.Stored = false, false })
	if err != nil || got.Logs.Enabled || got.Logs.Rate != .1 || !got.Logs.Stored || !got.Traces.Enabled {
		t.Fatalf("SetObservability = %+v, %v", got, err)
	}
	logs := sent["logs"].(map[string]any)
	// The traces go on, which the object's own switch must not end.
	if sent["enabled"] != true || logs["enabled"] != false || logs["persist"] != true || logs["invocation_logs"] != true || sent["redact_query_string"] != true || sent["issues"] == nil {
		t.Errorf("sent %v", sent)
	}
	if again, err := c.Observability(ctx, account, "auth"); err != nil || again.Logs.Enabled || !again.Traces.Enabled {
		t.Errorf("after it: %+v, %v", again, err)
	}

	if _, err := c.SetObservability(ctx, account, "acme-api", func(o *workers.Observability) { o.Traces.Enabled, o.Traces.Rate = true, .5 }); err != nil {
		t.Fatal(err)
	}
	if got, err := c.SetObservability(ctx, account, "webhooks", func(o *workers.Observability) { o.Logs.Enabled = true }); err != nil || !got.Logs.Enabled {
		t.Errorf("a Worker that recorded nothing: %+v, %v", got, err)
	}
	if _, err := c.SetObservability(ctx, account, "acme-api", func(o *workers.Observability) { o.Logs.Rate = 2 }); session.Message(err) == "" {
		t.Errorf("a rate above 1: %v", err)
	}
}

// TestSetObservabilityParts leaves alone what is not on show: a part of the object that is on by itself, and the rate it takes from the object.
func TestSetObservabilityParts(t *testing.T) {
	s := cftest.Demo()
	const path = " /accounts/{account}/workers/scripts/{script}/script-settings"
	agents := true
	s.Handle("GET"+path, func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"observability": map[string]any{"enabled": true, "head_sampling_rate": .5, "agents": map[string]any{"enabled": agents},
			"logs": map[string]any{"enabled": true, "head_sampling_rate": .1, "invocation_logs": true}, "traces": map[string]any{"enabled": false}}})
	})
	var sent struct{ Observability map[string]any }
	s.Handle("PATCH"+path, func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(nil)
	})
	c := workers.NewClient(s.Session())
	set := func(change func(*workers.Observability), on bool, rate float64) {
		t.Helper()
		if _, err := c.SetObservability(t.Context(), account, "acme-api", change); err != nil {
			t.Fatal(err)
		}
		if o := sent.Observability; o["enabled"] != on || o["head_sampling_rate"] != rate {
			t.Errorf("sent %v, want %v and a rate of %v", o, on, rate)
		}
	}
	set(func(o *workers.Observability) { o.Logs.Enabled = false }, true, .5)
	set(func(o *workers.Observability) { o.Logs.Rate = .2 }, true, .2)
	agents = false
	set(func(o *workers.Observability) { o.Logs.Enabled = false }, false, .5)
}

func TestObservabilityFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "image-resizer", "overview")
	app.WaitFor("id:observe-logs", wait)
	if app.Exists("id:log-sampling") || app.Exists("id:observe-invocations") {
		t.Fatal("a Worker that records nothing has a sampling rate")
	}
	app.ScrollIntoView("id:observe-logs")
	app.Press("id:observe-logs")
	app.WaitFor("id:log-sampling >> text:100%", wait)
	app.ScrollIntoView("id:log-sampling")
	app.Press("id:log-sampling")
	app.WaitFor("id:sampling-rate", wait)
	app.Clear("id:sampling-rate")
	app.Type("id:sampling-rate", "120")
	app.WaitFor("text:A number from 0 to 100.", wait)
	if app.Enabled("id:sampling-submit") {
		t.Fatal("120% can be saved")
	}
	app.Clear("id:sampling-rate")
	app.Type("id:sampling-rate", "0,5")
	app.Press("id:sampling-submit")
	app.WaitForGone("id:sampling", wait)
	app.WaitFor("id:log-sampling >> text:0.5%", wait)
	if got := app.Find("id:log-sampling").Props.Label; got != "Log sampling, 0.5%" {
		t.Errorf("the rate reads %q", got)
	}

	app.ScrollIntoView("id:observe-invocations")
	app.Press("id:observe-invocations")
	app.Settle()
	app.ScrollIntoView("id:observe-traces")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:observe-traces") })
	app.Press("id:observe-traces")
	app.WaitFor("id:trace-sampling >> text:100%", wait)
	got, err := workers.NewClient(s.Session()).Observability(t.Context(), account, "image-resizer")
	if err != nil || !got.Logs.Enabled || got.Logs.Rate != .005 || got.Invocations || !got.Traces.Enabled {
		t.Errorf("after it: %+v, %v", got, err)
	}
}

// TestSamplingWaits holds a rate back while a switch is on its way, which the settings sent with the rate would take back.
func TestSamplingWaits(t *testing.T) {
	s, release := cftest.Demo(), make(chan struct{})
	app := show(t, detour{s, func(r *http.Request) (*http.Response, error) {
		if r.Method == http.MethodPatch {
			<-release
		}
		return s.RoundTrip(r)
	}}.session(), 900, desktop)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:observe-traces", wait)
	app.ScrollIntoView("id:observe-traces")
	app.Press("id:observe-traces")
	app.ScrollIntoView("id:log-sampling")
	app.Press("id:log-sampling")
	app.WaitFor("id:sampling-submit", wait)
	if app.Enabled("id:sampling-submit") {
		t.Error("a rate can be saved while a switch is on its way")
	}
	close(release)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:sampling-submit") })
}

// TestExportedLogs says that logs sent elsewhere are not to be found here.
func TestExportedLogs(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "docs-search", "overview")
	app.WaitFor("id:observability >> text:Only sent to grafana-logs", wait)
}

// TestObservabilityFailure says why a switch did not take, which then shows what holds.
func TestObservabilityFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PATCH /accounts/{account}/workers/scripts/{script}/script-settings", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 360)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:observe-traces", wait)
	app.ScrollIntoView("id:observe-traces")
	app.Press("id:observe-traces")
	app.WaitFor("text:/lacks the permission/", wait)
	if app.Exists("id:trace-sampling") {
		t.Fatal("a refused switch shows as on")
	}
	app.ScrollIntoView("id:log-sampling")
	app.Press("id:log-sampling")
	app.WaitFor("id:sampling-submit", wait)
	app.Press("id:sampling-submit")
	app.WaitFor("id:sampling-error", wait)
	if edge := app.Find("id:sampling-submit").WindowFrame(); edge.Origin.X+edge.Size.Width > 360 {
		t.Errorf("the button ends at %v of 360 points", edge.Origin.X+edge.Size.Width)
	}
}

// TestLookObservability saves how the section and its dialog look; only a run on a platform draws.
func TestLookObservability(t *testing.T) {
	for name, width := range map[string]core.Points{"": 960, "phone-": 390} {
		app := start(t, cftest.Demo(), width)
		open(t, app, "auth", "overview")
		app.WaitFor("id:trace-sampling", wait)
		app.WaitFor("id:chart", wait)
		app.ScrollIntoView("id:trace-sampling")
		app.Advance(time.Second)
		app.Screenshot(name + "observability")
		app.Press("id:trace-sampling")
		app.WaitFor("id:sampling-rate", wait)
		app.Advance(time.Second)
		app.Screenshot(name + "dialog-sampling")
	}
}
