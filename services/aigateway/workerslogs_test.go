package aigateway_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/patient"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway"
)

const (
	loggingState = "GET /accounts/{account}/ai-gateway/logging-state"
	telemetry    = "POST /accounts/{account}/workers/observability/telemetry/"
)

// inWorkersLogs is an account whose logs are in Workers Logs.
func inWorkersLogs() *cftest.Server {
	s := cftest.Demo()
	s.Handle(loggingState, func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"platform": "workers_observability", "migrated_at": nil, "migration_available": false})
	})
	s.Handle("GET "+gateways+"/{id}/logs", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	return s
}

// within checks that each of ids is inside a window of that width, and has a name for a screen reader.
func within(t *testing.T, app *nsgotest.App, width core.Points, ids ...string) {
	t.Helper()
	for _, id := range ids {
		v := app.Find("id:" + id)
		if f := v.WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width+.5 {
			t.Errorf("%s spans %v of %v points", id, f, width)
		}
		if v.Props.Label == "" {
			t.Errorf("%s has no name", id)
		}
	}
}

func TestWorkersLogs(t *testing.T) {
	c, ctx := aigateway.NewClient(inWorkersLogs().Session(), cftest.AccountID), t.Context()
	if moved, err := c.LogsInWorkers(ctx); err != nil || !moved {
		t.Fatalf("LogsInWorkers = %v, %v", moved, err)
	}
	if moved, err := aigateway.NewClient(cftest.Demo().Session(), cftest.AccountID).LogsInWorkers(ctx); err != nil || moved {
		t.Fatalf("LogsInWorkers of an older account = %v, %v", moved, err)
	}
	fields, err := c.LogFields(ctx)
	if err != nil || fields.Gateway != (aigateway.LogField{Key: "gateway", Type: "string"}) || fields.Cached != (aigateway.LogField{Key: "cached", Type: "boolean"}) || fields.Status.Key != "status_code" || !fields.Outcome() {
		t.Fatalf("LogFields = %+v, %v", fields, err)
	}
	seen, last, pages := map[string]bool{}, time.Now(), 0
	for q := (aigateway.LogQuery{Until: time.Now()}); ; pages++ {
		page, err := c.WorkersLogs(ctx, "production", fields, q)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range page.Logs {
			if seen[l.ID] || l.Time.After(last) || l.Model == "" || l.Provider == "" || l.Path == "" || l.Duration == 0 || !json.Valid(l.Event) || page.Next != 0 {
				t.Fatalf("log %+v", l)
			}
			seen[l.ID], last = true, l.Time
		}
		if q.After = page.After; q.After == "" {
			break
		}
	}
	if len(seen) != 130 || pages != 2 {
		t.Fatalf("%d logs after %d more pages", len(seen), pages)
	}
	no, yes := false, true
	for name, q := range map[string]struct {
		aigateway.LogQuery
		fits func(aigateway.Log) bool
	}{
		"failed":   {aigateway.LogQuery{Provider: "openai", Success: &no}, func(l aigateway.Log) bool { return !l.Success && l.Status == 429 && l.Provider == "openai" }},
		"cached":   {aigateway.LogQuery{Cached: &yes}, func(l aigateway.Log) bool { return l.Cached }},
		"model":    {aigateway.LogQuery{Model: "gpt-5-mini", Success: &yes}, func(l aigateway.Log) bool { return l.Success && l.Model == "gpt-5-mini" && l.TokensIn > 0 }},
		"search":   {aigateway.LogQuery{Search: "CHECKOUT"}, func(l aigateway.Log) bool { return l.Metadata == `{"team":"checkout","user":4821}` }},
		"since":    {aigateway.LogQuery{Since: time.Now().Add(-time.Hour)}, func(l aigateway.Log) bool { return time.Since(l.Time) < time.Hour+time.Minute }},
		"too long": {aigateway.LogQuery{Since: time.Now().AddDate(-1, 0, 0)}, func(l aigateway.Log) bool { return true }},
	} {
		page, err := c.WorkersLogs(ctx, "production", fields, q.LogQuery)
		if err != nil || len(page.Logs) == 0 {
			t.Fatalf("%s: %+v, %v", name, page, err)
		}
		for _, l := range page.Logs {
			if !q.fits(l) {
				t.Errorf("%s: %+v", name, l)
			}
		}
	}
	// By the status alone, where the logs do not say whether they succeeded.
	unsaid := fields
	unsaid.Success = aigateway.LogField{}
	if page, err := c.WorkersLogs(ctx, "production", unsaid, aigateway.LogQuery{Success: &no}); err != nil || len(page.Logs) == 0 || page.Logs[0].Success {
		t.Errorf("failed by status: %+v, %v", page, err)
	}
	// A field no log has cannot narrow them, which is not the same as all of them.
	if page, err := c.WorkersLogs(ctx, "production", aigateway.LogFields{}, aigateway.LogQuery{Provider: "openai"}); err != nil || len(page.Logs) != 0 {
		t.Errorf("without the field: %+v, %v", page, err)
	}
	if page, err := c.WorkersLogs(ctx, "no-such-gateway", fields, aigateway.LogQuery{}); err != nil || len(page.Logs) != 0 {
		t.Errorf("another gateway: %+v, %v", page, err)
	}
}

// TestOtherEvents reads events of forms the fake's do not have: Cloudflare does not say which it uses.
func TestOtherEvents(t *testing.T) {
	s := inWorkersLogs()
	c := aigateway.NewClient(s.Session(), cftest.AccountID)
	for name, x := range map[string]struct {
		event string
		want  aigateway.Log
	}{
		"Logpush's names": {`{"timestamp":1700000000000,"$metadata":{"id":"a","statusCode":500},"$aiGateway":{"Provider":"openai","Model":"gpt-5","Endpoint":"responses","Cached":true,"StatusCode":200,"Metrics":{"cost":0.5,"durationMs":12.5}}}`,
			aigateway.Log{ID: "a", Provider: "openai", Model: "gpt-5", Path: "responses", Cached: true, Success: true, Status: 200, Cost: .5, Duration: 12500 * time.Microsecond}},
		"metadata alone": {`{"timestamp":1700000000000,"$metadata":{"id":"b","statusCode":502,"provider":"cloudflare","duration":3}}`, aigateway.Log{ID: "b", Status: 502}},
		"an error":       {`{"timestamp":1700000000000,"$metadata":{"id":"c","error":"no answer"},"source":"text"}`, aigateway.Log{ID: "c"}},
		"a request's own names": {`{"timestamp":1700000000000,"$metadata":{"id":"d"},"source":{"metadata":{"model":"mine","success":false}}}`,
			aigateway.Log{ID: "d", Success: true, Metadata: `{"model":"mine","success":false}`}},
		"a long number": {`{"timestamp":1700000000000,"$metadata":{"id":"e"},"source":{"metadata":{"user":1234567890123456789},"cost":0.25}}`,
			aigateway.Log{ID: "e", Success: true, Cost: .25, Metadata: `{"user":1234567890123456789}`}},
		"other types": {`{"timestamp":"now","$metadata":"none","source":{"model":5,"success":"false","tokens_in":"7","cost":null}}`, aigateway.Log{Time: time.UnixMilli(0)}},
	} {
		s.Handle(telemetry+"query", func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"events": map[string]any{"events": []any{json.RawMessage(x.event)}}})
		})
		page, err := c.WorkersLogs(t.Context(), "production", aigateway.LogFields{}, aigateway.LogQuery{})
		if err != nil || len(page.Logs) != 1 {
			t.Fatalf("%s: %+v, %v", name, page, err)
		}
		got := page.Logs[0]
		if x.want.Time.IsZero() {
			x.want.Time = time.UnixMilli(1700000000000)
		}
		if got.ID != x.want.ID || !got.Time.Equal(x.want.Time) || got.Provider != x.want.Provider || got.Model != x.want.Model || got.Path != x.want.Path || got.Success != x.want.Success || got.Cached != x.want.Cached || got.Status != x.want.Status ||
			got.Duration != x.want.Duration || got.TokensIn != 0 || got.Cost != x.want.Cost || got.Metadata != x.want.Metadata || len(got.Event) == 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for name, answer := range map[string]any{"null": nil, "no events": map[string]any{}, "null events": map[string]any{"events": nil}, "a null event": map[string]any{"events": map[string]any{"events": []any{nil}}}} {
		s.Handle(telemetry+"query", func(*cftest.Request) cftest.Response { return cftest.Result(answer) })
		if page, err := c.WorkersLogs(t.Context(), "production", aigateway.LogFields{}, aigateway.LogQuery{}); err == nil && len(page.Logs) > 1 {
			t.Errorf("%s: %+v", name, page)
		}
	}
}

func TestWorkersLogsFlow(t *testing.T) {
	s := inWorkersLogs()
	app := open(t, s, 900, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	if app.Exists("id:all-gateways") {
		t.Fatal("logs that name their gateway pass for those of all gateways")
	}
	app.WaitUntil(wait, func() bool {
		patient.ScrollOn(app, "id:log", 5000)
		return len(requested(s, telemetry+"query")) >= 3
	})
	if n := len(requested(s, telemetry+"query")); n != 3 {
		t.Fatalf("the pages took %d queries", n)
	}
	app.Press("id:status-filter")
	app.Press("role:option >> text:Failed")
	app.WaitForGone("id:log >> text:Success", wait)
	app.WaitFor("id:log >> text:429 >> nth=0", wait)
	app.Press("id:status-filter")
	app.Press("role:option >> text:Any status")
	app.Press("id:period-filter")
	if app.Exists("role:option >> text:Any time") {
		t.Fatal("logs older than a week are offered")
	}
	app.Press("role:option >> text:Last hour")
	app.Type("id:log-search", "checkout")
	before := len(requested(s, telemetry+"query"))
	app.Submit("id:log-search")
	app.WaitUntil(wait, func() bool {
		return len(app.Query("id:log >> text:gpt-5-mini")) == 1 && !app.Exists("id:log >> text:claude-sonnet-4-5")
	})
	if n := len(requested(s, telemetry+"query")); n != before+1 {
		t.Errorf("a search took %d queries", n-before)
	}
	app.Press("id:log >> text:gpt-5-mini")
	app.WaitFor(`id:event >> text:/"tokens_in": 1204/`, wait)
	app.WaitFor(`id:facts >> text:/"team":"checkout"/`, wait)
	if app.Exists("id:request") || app.Exists("id:response") {
		t.Error("the page looks for bodies where there are none")
	}
}

// requested are the requests s had for pattern, a method and a path's end.
func requested(s *cftest.Server, pattern string) []string {
	method, path, _ := strings.Cut(pattern, " ")
	path = path[strings.LastIndex(path, "}")+1:]
	var all []string
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, method+" ") && strings.Contains(r, path) {
			all = append(all, r)
		}
	}
	return all
}

// TestWorkersLogsUnnamed says so where the logs do not name their gateway, and offers no filter they have no field for.
func TestWorkersLogsUnnamed(t *testing.T) {
	s := inWorkersLogs()
	s.Handle(telemetry+"keys", func(*cftest.Request) cftest.Response {
		return cftest.Result([]map[string]any{{"key": "$metadata.id", "type": "string", "lastSeenAt": 1}, {"key": "$metadata.statusCode", "type": "number", "lastSeenAt": 1}, {"key": "$metadata.provider", "type": "string", "lastSeenAt": 1}, {"key": "metadata.model", "type": "string", "lastSeenAt": 1}})
	})
	app := open(t, s, 900, "production")
	app.WaitFor("id:all-gateways", wait)
	app.WaitFor("id:status-filter", wait)
	for _, id := range []string{"model-filter", "provider-filter", "cache-filter"} {
		if app.Exists("id:" + id) {
			t.Errorf("%s is there", id)
		}
	}
}

// TestWorkersLogWithoutID opens the event of a log that lacks its ID, and not the gateway once more.
func TestWorkersLogWithoutID(t *testing.T) {
	s := inWorkersLogs()
	s.Handle(telemetry+"query", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"events": map[string]any{"events": []any{map[string]any{"timestamp": 1700000000000, "source": map[string]any{"model": "nameless"}}}}})
	})
	app := open(t, s, 900, "production")
	app.WaitFor("id:log >> text:nameless", wait)
	app.Press("id:log >> text:nameless")
	app.WaitFor("id:event-text", wait)
}

func TestWorkersLogsRefused(t *testing.T) {
	for name, status := range map[string]int{"forbidden": http.StatusForbidden, "unauthorized": http.StatusUnauthorized} {
		t.Run(name, func(t *testing.T) {
			s := inWorkersLogs()
			s.Handle(telemetry+"keys", func(*cftest.Request) cftest.Response { return cftest.Refuse(status, 10000, "Authentication error") })
			app := open(t, s, 900, "production")
			app.WaitFor("id:logs-locked >> text:/Workers Observability: Read/", wait)
		})
	}
	t.Run("a failure", func(t *testing.T) {
		s := inWorkersLogs()
		s.Handle(telemetry+"query", func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusBadRequest, 1, "The query is too large")
		})
		app := open(t, s, 900, "production")
		app.WaitFor("text:/The query is too large/", wait)
	})
}

// TestLoggingStateUnread looks where Cloudflare says an account's logs are when its answer to that is missing.
func TestLoggingStateUnread(t *testing.T) {
	refused := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusServiceUnavailable, 1, "Try later")
	}
	old := cftest.Demo()
	old.Handle(loggingState, refused)
	open(t, old, 900, "production").WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	if len(requested(old, telemetry+"keys")) > 0 {
		t.Error("an old account's logs are looked for in Workers Logs")
	}

	fresh := inWorkersLogs()
	fresh.Handle(loggingState, refused)
	fresh.Handle("GET "+gateways, func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{{"id": "production", "collect_logs": true, "authentication": true, "created_at": "2026-10-01 00:00:00"}})
	})
	open(t, fresh, 900, "production").WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
}

// TestLogSearch narrows the logs Cloudflare keeps with the gateway by text and time.
func TestLogSearch(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s, 900, "production")
	app.Type("id:log-search", " checkout ")
	app.Submit("id:log-search")
	app.WaitUntil(wait, func() bool {
		return len(app.Query("id:log >> text:gpt-5-mini")) == 1 && !app.Exists("id:log >> text:claude-sonnet-4-5")
	})
	app.Clear("id:log-search")
	app.WaitFor("id:log >> text:claude-sonnet-4-5 >> nth=0", wait)
	app.Press("id:period-filter")
	app.Press("role:option >> text:Last hour")
	// The fake's logs are of its own time.
	app.WaitFor("id:no-match", wait)
	requests := requested(s, "GET /logs")
	if last := requests[len(requests)-1]; !strings.Contains(last, "start_date=") || strings.Contains(last, "search=") {
		t.Errorf("asked %s", last)
	}
	if first := requested(s, "GET search=checkout"); len(first) != 1 {
		t.Errorf("the search went out as %q", first)
	}
}

func TestLogFiltersPhone(t *testing.T) {
	app := open(t, inWorkersLogs(), 360, "production")
	app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
	within(t, app, 360, "log-search", "period-filter", "model-filter", "provider-filter", "status-filter", "cache-filter", "log")
	app.Press("id:log >> text:gpt-5-mini >> nth=0")
	app.WaitFor("id:event-text", wait)
	if f := app.Find("id:event-text").WindowFrame(); f.Origin.X+f.Size.Width > 360 {
		t.Errorf("the event spans %v of 360 points", f)
	}
}

// TestLookWorkersLogs saves how the logs in Workers Logs look; only a run on a platform draws.
func TestLookWorkersLogs(t *testing.T) {
	for name, width := range map[string]core.Points{"": 1000, "-phone": 390} {
		app := open(t, inWorkersLogs(), width, "production")
		app.WaitFor("id:log >> text:gpt-5-mini >> nth=0", wait)
		app.Advance(time.Second)
		app.Screenshot("workers-logs" + name)
		app.Press("id:log >> text:gpt-5-mini >> nth=0")
		app.WaitFor("id:event-text", wait)
		app.Advance(time.Second)
		app.Screenshot("workers-log" + name)

		s := inWorkersLogs()
		s.Handle(telemetry+"keys", func(*cftest.Request) cftest.Response {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		})
		locked := open(t, s, width, "production")
		locked.WaitFor("id:logs-locked", wait)
		locked.Screenshot("logs-locked" + name)
	}
}
