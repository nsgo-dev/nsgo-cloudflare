package queues_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/queues"
)

// answer gives a dataset these groups.
func answer(s *cftest.Server, dataset string, groups ...map[string]any) {
	s.HandleGraphQL(dataset, func(*cftest.Request) cftest.Response {
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"accounts": []any{map[string]any{"groups": groups}}}}})
		return cftest.Raw("application/json", body)
	})
}

func TestHistory(t *testing.T) {
	s := cftest.Demo()
	c, ctx := queues.NewClient(s.Session()), t.Context()
	orders, idle := find(t, c, "orders").ID, find(t, c, "newsletter").ID
	for period, points := range map[queues.Period]int{queues.Last24Hours: 24, queues.Last7Days: 7, queues.Last30Days: 30} {
		backlog, err := c.Backlog(ctx, cftest.AccountID, orders, period)
		if err != nil || len(backlog.Values) != points || len(backlog.Times) != points || !backlog.Measured || backlog.Total <= slices.Min(backlog.Values) || backlog.Total >= slices.Max(backlog.Values) {
			t.Fatalf("period %d: Backlog = %+v, %v", period, backlog, err)
		}
		running, err := c.Concurrency(ctx, cftest.AccountID, orders, period)
		if err != nil || len(running.Values) != points || running.Total <= 1 {
			t.Fatalf("period %d: Concurrency = %+v, %v", period, running, err)
		}
		o, err := c.Outcomes(ctx, cftest.AccountID, orders, period)
		if err != nil || len(o.Retries.Times) != points || slices.Contains(o.Delivered.Values, 0) || o.Failed.Total != 0 || o.Retries.Total <= 0 || o.Retries.Total >= 5 {
			t.Fatalf("period %d: Outcomes = %+v, %v", period, o, err)
		}
	}
	if o, err := c.Outcomes(ctx, cftest.AccountID, idle, queues.Last7Days); err != nil || o.Delivered.Measured || len(o.Delivered.Values) != 7 {
		t.Fatalf("an idle queue's Outcomes = %+v, %v", o, err)
	}
	if b, err := c.Backlog(ctx, cftest.AccountID, idle, queues.Last7Days); err != nil || b.Measured || b.Total != 0 {
		t.Fatalf("an idle queue's Backlog = %+v, %v", b, err)
	}
}

// TestRetriesWeighed counts each average for as many messages as it is of, and leaves out what is not of the period.
func TestRetriesWeighed(t *testing.T) {
	s := cftest.New()
	hour := time.Now().UTC().Truncate(time.Hour)
	group := func(ago int, outcome string, count, retries float64) map[string]any {
		return map[string]any{"count": count, "avg": map[string]any{"retryCount": retries}, "dimensions": map[string]any{"time": hour.Add(-time.Duration(ago) * time.Hour).Format(time.RFC3339), "outcome": outcome}}
	}
	answer(s, "queueMessageOperationsAdaptiveGroups", group(0, "success", 90, 0), group(0, "dlq", 10, 5), group(1, "fail", 100, 2), group(30, "success", 1000, 9))
	o, err := queues.NewClient(s.Session()).Outcomes(t.Context(), "a", "q", queues.Last24Hours)
	if err != nil {
		t.Fatal(err)
	}
	if r := o.Retries; r.Values[23] != 0.5 || r.Values[22] != 2 || r.Total != 1.25 || o.Delivered.Total != 90 || o.DeadLettered.Values[23] != 10 || o.Failed.Total != 100 {
		t.Fatalf("got %+v", o)
	}
}

// TestNoAnalytics does not take an answer without the account, or one with nothing in it, for an idle queue.
func TestNoAnalytics(t *testing.T) {
	for _, body := range []string{`{"data":{"viewer":{"accounts":[]}},"errors":null}`, `{"data":null}`, `{"data":{"viewer":{"accounts":null}}}`} {
		s := cftest.New()
		s.HandleGraphQL("queue", func(*cftest.Request) cftest.Response { return cftest.Raw("application/json", []byte(body)) })
		c := queues.NewClient(s.Session())
		if _, err := c.Backlog(t.Context(), "a", "q", queues.Last7Days); err == nil {
			t.Errorf("%s reads as no backlog", body)
		}
		if _, err := c.Outcomes(t.Context(), "a", "q", queues.Last7Days); err == nil {
			t.Errorf("%s reads as no messages", body)
		}
	}
	// A reading that is null is none.
	s := cftest.New()
	answer(s, "queueBacklog", map[string]any{"dimensions": map[string]any{"time": time.Now().UTC().Format(time.DateOnly)}, "avg": nil})
	if b, err := queues.NewClient(s.Session()).Backlog(t.Context(), "a", "q", queues.Last7Days); err != nil || b.Total != 0 {
		t.Errorf("Backlog = %+v, %v", b, err)
	}
}

// tile is what one of the numbers says.
func tile(app *nsgotest.App, id string) string { return app.Find("id:metric-" + id).Props.Label }

func TestShowHistory(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	open(t, app, "orders")
	known := func() bool {
		for _, id := range []string{"backlog", "delivered", "dead", "failed", "retries", "concurrency"} {
			if !app.Exists("id:metric-"+id) || strings.HasSuffix(tile(app, id), "—") {
				return false
			}
		}
		return true
	}
	app.WaitUntil(5*time.Second, known)
	chart := func(title string) func() bool {
		return func() bool {
			return app.Exists("id:chart") && strings.HasPrefix(app.Find("id:chart").Props.Label, title+", highest ")
		}
	}
	app.WaitUntil(5*time.Second, chart("Average backlog"))
	before := tile(app, "delivered")
	app.Press("id:period-month")
	app.WaitUntil(5*time.Second, func() bool { return known() && tile(app, "delivered") != before })
	for id, title := range map[string]string{"delivered": "Delivered", "dead": "To dead letter queue", "retries": "Retries per message", "concurrency": "Average concurrency"} {
		app.Press("id:metric-" + id)
		app.WaitUntil(5*time.Second, chart(title))
	}
	app.Press("id:metric-failed")
	app.WaitFor("id:no-data", 5*time.Second)
}

// TestHistoryRefused keeps the queue, and the other numbers, when the token may not read one of the datasets.
func TestHistoryRefused(t *testing.T) {
	s := cftest.Demo()
	s.HandleGraphQL("queueMessageOperationsAdaptiveGroups", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"data":null,"errors":[{"message":"not authorized for that account"}]}`))
	})
	app := start(t, s, 900)
	open(t, app, "orders")
	app.WaitFor("id:chart", 5*time.Second)
	app.Press("id:metric-delivered")
	app.WaitFor("id:failure", 5*time.Second)
	if !strings.HasSuffix(tile(app, "delivered"), "—") || strings.HasSuffix(tile(app, "backlog"), "—") {
		t.Fatalf("the tiles say %q and %q", tile(app, "delivered"), tile(app, "backlog"))
	}
	app.Press("id:metric-concurrency")
	app.WaitFor("id:chart", 5*time.Second)
}

// TestHistoryNarrow keeps the numbers and the chart within the narrowest phone.
func TestHistoryNarrow(t *testing.T) {
	app := start(t, cftest.Demo(), 360)
	open(t, app, "orders")
	app.WaitFor("id:chart", 5*time.Second)
	for _, id := range []string{"metric-backlog", "metric-delivered", "metric-concurrency", "period-month", "chart"} {
		if b := app.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360.5 {
			t.Errorf("%s is at %+v", id, b)
		}
	}
}
