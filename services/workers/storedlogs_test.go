package workers_test

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
)

const telemetry = "POST /accounts/" + account + "/workers/observability/telemetry/query"

// openStored opens the stored logs of the script name.
func openStored(t *testing.T, app *nsgotest.App, name string) {
	t.Helper()
	open(t, app, name, "logs")
	app.WaitFor("id:show-stored", wait)
	app.Press("id:show-stored")
	app.WaitFor("id:log-period", wait)
}

func TestStoredLogFlow(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	openStored(t, app, "acme-api")
	any := func(selector string) {
		t.Helper()
		app.WaitUntil(wait, func() bool { return app.Exists(selector) })
	}
	any("id:stored >> text:GET api.example.com/v1/orders")
	any("id:stored >> text:/digest queued/")

	choose := func(id, option string) {
		t.Helper()
		app.Press("id:" + id)
		app.WaitFor("id:"+option, wait)
		app.Press("id:" + option)
	}
	choose("log-outcome", "log-outcome-exception")
	app.WaitForGone("id:stored >> text:/digest queued/", wait)
	any("id:stored >> text:POST api.example.com/v1/orders")
	app.Press("id:stored >> text:POST api.example.com/v1/orders >> nth=0")
	app.WaitFor("id:stored-run >> text:/createOrder/", wait)
	app.WaitFor("id:stored-run >> text:retrying after 250 ms", wait)
	app.WaitFor("id:stored-run >> text:Ray ID", wait)
	app.Press("id:stored-run-close")
	app.WaitForGone("id:stored-run", wait)

	choose("log-outcome", "log-outcome-all")
	choose("log-trigger", "log-trigger-scheduled")
	any("id:stored >> text:Cron */30 * * * *")
	app.WaitForGone("id:stored >> text:/v1/", wait)
	choose("log-level", "log-level-error")
	app.WaitFor("id:no-match", wait)
	choose("log-trigger", "log-trigger-all")
	any("id:stored >> text:Error: D1_ERROR: database is locked")

	choose("log-level", "log-level-all")
	any("id:stored >> text:/digest queued/")
	asked := len(sent(s, telemetry))
	app.Type("id:stored-search", "c_0193")
	app.Settle()
	if got := len(sent(s, telemetry)); got != asked {
		t.Errorf("each letter is a query: %d", got-asked)
	}
	app.Submit("id:stored-search")
	app.WaitForGone("id:stored >> text:/c_4821/", wait)
	any("id:stored >> text:/c_0193/")
}

// TestStoredPages loads the older lines as the end of the list comes near, and lets a new filter begin anew.
func TestStoredPages(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	openStored(t, app, "acme-api")
	app.WaitUntil(wait, func() bool { return app.Exists("id:stored >> text:/orders/") })
	// A row is 40 points high, and a page is 100.
	height := func() core.Points {
		if !app.Exists("id:stored") {
			return 0
		}
		return app.Find("id:stored").Children[0].Content.Height
	}
	app.Scroll("id:stored", 5000)
	app.WaitUntil(wait, func() bool { return height() > 4000 })
	if got := len(sent(s, telemetry)); got != 2 {
		t.Errorf("%d queries for two pages", got)
	}

	app.Type("id:stored-search", "c_0193")
	app.Submit("id:stored-search")
	app.WaitUntil(wait, func() bool { h := height(); return h > 0 && h < 4000 })
}

// TestStoredPageFailure keeps the lines there are beside why no more came, and tries again.
func TestStoredPageFailure(t *testing.T) {
	s, fail := cftest.Demo(), atomic.Bool{}
	asked := atomic.Int32{}
	app := show(t, detour{s, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/telemetry/query") && asked.Add(1) > 1 && fail.Load() {
			return nil, http.ErrHandlerTimeout
		}
		return s.RoundTrip(r)
	}}.session(), 900, desktop)
	fail.Store(true)
	openStored(t, app, "acme-api")
	app.WaitUntil(wait, func() bool { return app.Exists("id:stored >> text:/orders/") })
	app.Scroll("id:stored", 5000)
	app.WaitFor("id:trouble", wait)
	// The table asks once for as many rows, and a longer period begins with the same ones: what failed goes on there.
	fail.Store(false)
	app.Press("id:log-period")
	app.WaitFor("id:log-period-168h0m0s", wait)
	app.Press("id:log-period-168h0m0s")
	app.WaitForGone("id:trouble", wait)
	height := func() core.Points { return app.Find("id:stored").Children[0].Content.Height }
	app.WaitUntil(wait, func() bool { return height() > 6000 })

	fail.Store(true)
	app.Scroll("id:stored", 5000)
	app.WaitFor("id:trouble", wait)
	fail.Store(false)
	app.Press("id:try-again")
	app.WaitForGone("id:trouble", wait)
	app.WaitUntil(wait, func() bool { return height() > 8000 })
}

func TestStoredLogsFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/workers/observability/telemetry/query", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Forbidden")
	})
	app := start(t, s, 900)
	openStored(t, app, "acme-api")
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle("POST /accounts/{account}/workers/observability/telemetry/query", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"events": map[string]any{"events": []any{}}})
	})
	app.Press("id:retry")
	app.WaitFor("id:no-logs", wait)
}

// TestLogsOff offers to turn on what a Worker never recorded, and says where the logs of another go.
func TestLogsOff(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	openStored(t, app, "webhooks")
	app.WaitFor("id:logs-off", wait)
	app.Press("id:turn-on")
	app.WaitFor("id:no-logs", wait)
	if o, err := workers.NewClient(s.Session()).Observability(t.Context(), account, "webhooks"); err != nil || !o.Logs.Enabled || o.Traces.Enabled {
		t.Errorf("after it: %+v, %v", o, err)
	}

	app = start(t, cftest.Demo(), 900)
	openStored(t, app, "docs-search")
	app.WaitFor("id:logs-exported >> text:Only sent to grafana-logs", wait)
}

// TestStoredPhone has the filters and the rows within a narrow phone's width, and each row read as it shows.
func TestStoredPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	openStored(t, app, "acme-api")
	app.WaitUntil(wait, func() bool { return app.Exists("id:stored >> text:POST /v1/orders") })
	for _, id := range []string{"stored-search", "log-period", "log-level", "log-trigger", "log-outcome", "stored"} {
		v := app.Find("id:" + id)
		if f := v.WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 {
			t.Errorf("%s spans %v of 360 points", id, f)
		}
		if v.Props.Label == "" {
			t.Errorf("%s has no name", id)
		}
	}
	if !app.Exists("label:/POST \\/v1\\/orders, .*500/") {
		t.Error("a row is not read with how its run ended")
	}
	app.Press("id:stored >> text:POST /v1/orders >> nth=0")
	app.WaitFor("id:stored-run >> text:/createOrder/", wait)
	app.Advance(time.Second)
	if f := app.Find("id:stored-run-close").WindowFrame(); f.Origin.X+f.Size.Width > 360 || f.Origin.Y+f.Size.Height > 760 {
		t.Errorf("the dialog's button is at %v", f)
	}
}

// TestLookStoredLogs saves how the stored logs look; only a run on a platform draws.
func TestLookStoredLogs(t *testing.T) {
	for name, width := range map[string]core.Points{"": 960, "phone-": 390} {
		app := start(t, cftest.Demo(), width)
		shot := func(what string) {
			app.Advance(time.Second)
			app.Screenshot(name + what)
		}
		openStored(t, app, "acme-api")
		app.WaitUntil(wait, func() bool { return app.Exists("id:stored >> text:/orders/") })
		shot("stored-logs")
		app.Press("id:stored >> text:/^POST .*orders/ >> nth=0")
		app.WaitFor("id:stored-run >> text:/createOrder/", wait)
		shot("dialog-stored-run")

		app = start(t, cftest.Demo(), width)
		openStored(t, app, "webhooks")
		app.WaitFor("id:logs-off", wait)
		shot("stored-logs-off")
	}
}
