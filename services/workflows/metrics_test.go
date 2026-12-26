package workflows_test

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows"
)

func TestRuns(t *testing.T) {
	c := workflows.NewClient(cftest.Demo().Session())
	for period, points := range map[workflows.Period]int{workflows.Last24Hours: 24, workflows.Last7Days: 7, workflows.Last30Days: 30} {
		r, err := c.Runs(t.Context(), account, "order-fulfilment", period)
		if err != nil || len(r.Started.Values) != points || len(r.Duration.Times) != points || r.Started.Total == 0 || r.Ended != r.Completed.Total+r.Errored.Total+r.Terminated.Total || r.Duration.Total < 60 || r.ErrorRate.Total < 0 || r.ErrorRate.Total >= 1 {
			t.Fatalf("period %d: got %+v, %v", period, r, err)
		}
	}
	if r, err := c.Runs(t.Context(), account, "onboarding", workflows.Last7Days); err != nil || r.Ended != 0 || r.Duration.Total != 0 || len(r.ErrorRate.Values) != 7 {
		t.Fatalf("a workflow that never ran got %+v, %v", r, err)
	}
}

// TestRates counts the wall time of every event for the instances that ended, and none of an hour in which none did.
func TestRates(t *testing.T) {
	s := cftest.New()
	hour := time.Now().UTC().Truncate(time.Hour)
	group := func(ago int, event string, count, wall float64) map[string]any {
		return map[string]any{"count": count, "sum": map[string]any{"wallTime": wall}, "dimensions": map[string]any{"time": hour.Add(-time.Duration(ago) * time.Hour).Format(time.RFC3339), "eventType": event}}
	}
	body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": []any{
		group(0, "WORKFLOW_START", 9, 0), group(0, "WORKFLOW_SUCCESS", 6, 60), group(0, "WORKFLOW_FAILURE", 1, 5), group(0, "WORKFLOW_TERMINATED", 1, 5), group(0, "STEP_SUCCESS", 20, 10),
		group(2, "STEP_SUCCESS", 3, 40), group(40, "WORKFLOW_FAILURE", 7, 7),
	}}}}}})
	s.HandleGraphQL("workflowsAdaptiveGroups", func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", body) })
	r, err := workflows.NewClient(s.Session()).Runs(t.Context(), account, "w", workflows.Last24Hours)
	if err != nil {
		t.Fatal(err)
	}
	if r.Started.Total != 9 || r.Ended != 8 || r.ErrorRate.Values[23] != 0.125 || r.ErrorRate.Total != 0.125 || r.Duration.Values[23] != 10 || r.Duration.Values[21] != 0 || r.Duration.Total != 15 {
		t.Fatalf("got %+v", r)
	}
	if math.IsNaN(r.ErrorRate.Values[0]) || math.IsNaN(r.Duration.Values[0]) {
		t.Fatal("an hour without instances is not a number")
	}
}

func TestNoAnalytics(t *testing.T) {
	for _, body := range []string{`{"data":{"viewer":{"accounts":[]}},"errors":null}`, `{"data":null}`} {
		s := cftest.New()
		s.HandleGraphQL("workflowsAdaptiveGroups", func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", []byte(body)) })
		if _, err := workflows.NewClient(s.Session()).Runs(t.Context(), account, "w", workflows.Last7Days); err == nil {
			t.Errorf("%s reads as no instances", body)
		}
	}
}

// tile is what one of the numbers says.
func tile(app *nsgotest.App, id string) string { return app.Find("id:metric-" + id).Props.Label }

func TestMetrics(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	open(app, "order-fulfilment")
	if n := sent(s, "POST /graphql"); n != 0 {
		t.Fatalf("asked for the metrics %d times before anybody looked", n)
	}
	press(app, "id:tab-metrics")
	app.WaitUntil(wait, func() bool { return app.Exists("id:chart") && !strings.HasSuffix(tile(app, "started"), "—") })
	if got := tile(app, "duration"); !strings.HasPrefix(got, "Average duration, min, ") && !strings.HasPrefix(got, "Average duration, hr, ") {
		t.Fatalf("the duration says %q", got)
	}
	before := tile(app, "started")
	app.Press("id:period-week")
	app.WaitUntil(wait, func() bool { l := tile(app, "started"); return l != before && !strings.HasSuffix(l, "—") })
	for id, title := range map[string]string{"complete": "Complete, highest ", "errored": "Errored, highest ", "error-rate": "Error rate, highest ", "duration": "Average duration, "} {
		app.Press("id:metric-" + id)
		app.WaitUntil(wait, func() bool {
			return app.Exists("id:chart") && strings.HasPrefix(app.Find("id:chart").Props.Label, title)
		})
	}
	if got := tile(app, "error-rate"); !strings.HasSuffix(got, "%") {
		t.Fatalf("the error rate says %q", got)
	}
	// Back on the tab, the period is the one chosen, and nothing is asked again.
	asked := sent(s, "POST /graphql")
	press(app, "id:tab-versions")
	press(app, "id:tab-metrics")
	app.WaitFor("id:chart", wait)
	if n := sent(s, "POST /graphql"); n != asked {
		t.Fatalf("asked %d times, then %d", asked, n)
	}
	press(app, "id:refresh")
	app.WaitUntil(wait, func() bool { return sent(s, "POST /graphql") == asked+1 })
}

func TestMetricsRefused(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL("workflowsAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"not authorized for that account"}]}`))
	})
	app := start(t, s, 900)
	open(app, "order-fulfilment")
	press(app, "id:tab-metrics")
	app.WaitFor("id:failure", wait)
	see(app, "text:/not authorized/")
	press(app, "id:tab-instances")
	app.WaitFor("id:instance-order-A-20398", wait)
}

func TestMetricsNarrow(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(app, "order-fulfilment")
	press(app, "id:tab-metrics")
	app.WaitFor("id:chart", wait)
	for _, id := range []string{"tab-details", "metric-started", "metric-duration", "period-month", "chart"} {
		if b := app.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
			t.Errorf("%s is at %+v", id, b)
		}
	}
}

func TestLookMetrics(t *testing.T) {
	for name, width := range map[string]core.Points{"metrics": 900, "phone-metrics": 360} {
		app := start(t, cftest.Demo(), width)
		open(app, "order-fulfilment")
		press(app, "id:tab-metrics")
		press(app, "id:period-month")
		press(app, "id:metric-duration")
		app.WaitFor("id:chart", wait)
		app.Advance(time.Second)
		app.Screenshot(name)
	}
	app := start(t, cftest.Demo(), 900, func(e *core.Environment) { e.Locale = "zh-Hans" })
	open(app, "image-pipeline")
	press(app, "id:tab-metrics")
	press(app, "id:metric-error-rate")
	app.WaitFor("id:chart", wait)
	app.Screenshot("chinese-metrics")
}
