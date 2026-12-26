package workers_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
)

// TestPeriods asks for the period chosen, and keeps the number whose chart shows.
func TestPeriods(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(t, app, "acme-api", "overview")
	app.WaitFor("label:/^Requests, [0-9,]+/", wait)
	for _, name := range []string{"Errors", "Error rate", "Subrequests", "CPU, median", "CPU, 99th percentile", "Duration, median", "Duration, 99th percentile"} {
		if !app.Exists("label:/^" + name + ", [0-9]/") {
			t.Errorf("%s has no number", name)
		}
	}
	day := app.Find("id:metric-requests").Props.Label
	app.Press("id:metric-wall-p99")
	app.WaitFor("label:/Duration, 99th percentile.* ms/ >> nth=0", wait)
	app.Press("id:period-month")
	app.WaitUntil(wait, func() bool { return app.Find("id:metric-requests").Props.Label != day })
	app.WaitFor("id:chart", wait)
	app.Hover("id:chart")
	app.WaitFor("text:/ UTC$/", wait)
	app.WaitFor("id:reading >> nth=0", wait)
	for _, name := range []string{"Succeeded", "Exception", "Exceeded limits", "Canceled"} {
		if !app.Exists("id:outcomes >> text:" + name) {
			t.Errorf("no row for runs that ended as %s", name)
		}
	}
}

// TestQuietWorker has no numbers for a Worker nobody asked, and no outcomes.
func TestQuietWorker(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL("workersInvocationsAdaptive", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":{"viewer":{"accounts":[{"total":[],"parts":null}]}}}`))
	})
	app := start(t, s, 360)
	open(t, app, "acme-api", "overview")
	app.WaitFor("id:no-data", wait)
	app.WaitFor("label:Requests, 0", wait)
	app.WaitFor("label:/^CPU, median, —/", wait)
	if app.Exists("id:outcomes") {
		t.Error("runs that never were have outcomes")
	}
}

// TestLookMetrics saves how the numbers look over a month.
func TestLookMetrics(t *testing.T) {
	looks(func(prefix string, width core.Points, env core.Environment) {
		app := show(t, cftest.Demo().Session(), width, env)
		open(t, app, "webhooks", "overview")
		app.WaitFor("id:chart", wait)
		for i, id := range []string{"requests", "error-rate", "wall-p99"} {
			app.Press("id:metric-" + id)
			if i == 1 {
				app.Press("id:period-month")
			}
			app.WaitFor("id:chart", wait)
			app.Advance(time.Second)
			app.Screenshot(fmt.Sprint(prefix, "metrics-", id))
		}
	})
}
