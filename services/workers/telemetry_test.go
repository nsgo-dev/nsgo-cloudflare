package workers_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// lately is a query of a script's last stretch of time.
func lately(length time.Duration, filters ...workers.LogFilter) workers.LogQuery {
	now := time.Now()
	return workers.LogQuery{From: now.Add(-length), To: now, Script: "acme-api", Filters: filters}
}

func TestStoredLogs(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	seen, after, pages := map[string]bool{}, "", 0
	last := time.Now()
	for {
		page, err := c.StoredLogs(ctx, account, lately(24*time.Hour), 50, after)
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, l := range page.Lines {
			if seen[l.ID] || l.Time.After(last) || l.Script != "acme-api" || l.Request == "" || l.Text == "" || len(l.Raw) == 0 {
				t.Fatalf("line %+v", l)
			}
			seen[l.ID], last = true, l.Time
		}
		if after = page.Next; after == "" {
			break
		}
	}
	if pages < 3 || len(seen) < 100 {
		t.Fatalf("%d lines on %d pages", len(seen), pages)
	}

	failed, err := c.StoredLogs(ctx, account, lately(24*time.Hour, workers.LogFilter{Key: "$workers.outcome", Operation: "eq", Value: "exception"}), 1, "")
	if err != nil || len(failed.Lines) != 1 || failed.Next == "" {
		t.Fatalf("failed runs: %+v, %v", failed, err)
	}
	line := failed.Lines[0]
	if !line.Run || line.Event.Trigger != workers.TriggerRequest || line.Event.Method != "POST" || line.Event.Status != 500 || line.Event.CPU != 6*time.Millisecond || line.Ray == "" || line.Version == "" {
		t.Errorf("a run's own line = %+v", line)
	}
	run, err := c.StoredRun(ctx, account, line)
	if err != nil || run.Outcome != "exception" || run.Request != line.Request || len(run.Logs) != 2 || run.Logs[0].Text != "retrying after 250 ms" || run.Logs[1].Level != "error" ||
		len(run.Exceptions) != 1 || run.Exceptions[0].Name != "Error" || !strings.Contains(run.Exceptions[0].Stack, "createOrder") {
		t.Errorf("StoredRun = %+v, %v", run, err)
	}

	q := lately(24 * time.Hour)
	q.Search = "DATABASE is locked"
	if page, err := c.StoredLogs(ctx, account, q, 100, ""); err != nil || len(page.Lines) == 0 || slices.ContainsFunc(page.Lines, func(l workers.StoredLog) bool { return l.Run }) {
		t.Errorf("a search = %+v, %v", page, err)
	}
	if _, err := c.StoredLogs(ctx, account, lately(8*24*time.Hour), 100, ""); session.Message(err) == "" {
		t.Errorf("more than seven days: %v", err)
	}
}

func TestLogKeys(t *testing.T) {
	c, ctx := workers.NewClient(cftest.Demo().Session()), t.Context()
	keys, err := c.LogKeys(ctx, account, lately(time.Hour), 1000)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(keys, func(k workers.LogKey) bool { return k.Name == "$workers.eventType" })
	if i < 0 || keys[i].Type != "string" || time.Since(keys[i].LastSeen) > time.Hour {
		t.Fatalf("LogKeys = %+v", keys)
	}
	values, err := c.LogValues(ctx, account, lately(6*time.Hour), keys[i], 10)
	if err != nil || !slices.Contains(values, any("fetch")) || !slices.Contains(values, any("cron")) || len(values) != 2 {
		t.Errorf("LogValues = %v, %v", values, err)
	}
}

// TestStoredForms reads what the demo has no example of: a structured line, a line outside a run, an alarm, and fields of other types than Cloudflare describes.
func TestStoredForms(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/workers/observability/telemetry/query", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"result":{"events":{"events":[
			{"timestamp":1000,"source":{"message":"order","level":"info","order":7,"customer":{"id":"c_1"}},"$metadata":{"id":"a","type":"cf-worker-log","message":"order"}},
			{"timestamp":2000,"source":{"user_id":123},"$metadata":{"id":"b","level":"log","message":""}},
			{"timestamp":3000,"source":"plain <text>","$metadata":{"id":"c","level":"log","statusCode":"odd"}},
			{"timestamp":4000,"source":{"message":"2026-12-24T00:00:00.000Z"},"$metadata":{"id":"d","type":"cf-worker-event","message":"2026-12-24T00:00:00.000Z"},"$workers":{"eventType":"alarm","outcome":"ok","cpuTimeMs":1.5,"event":{}}},
			{"timestamp":5000,"source":{"message":"*/5 * * * *"},"$metadata":{"id":"e","type":"cf-worker-event","message":"*/5 * * * *"},"$workers":{"eventType":"scheduled","event":{"scheduledTime":5000}}},
			{"timestamp":6000,"source":{"exception":{"name":"TypeError","message":"x is not a function","stack":"at y"}},"$metadata":{"id":"f","level":"error","error":"TypeError: x is not a function"}}
		]}}}`))
	})
	page, err := workers.NewClient(s.Session()).StoredLogs(t.Context(), account, lately(time.Hour), 100, "")
	if err != nil || len(page.Lines) != 6 || page.Next != "" {
		t.Fatalf("%+v, %v", page, err)
	}
	l := page.Lines
	if got := l[0].Event.Logs[0].Text; l[0].Text != "order" || got != `order {"customer":{"id":"c_1"},"order":7}` {
		t.Errorf("a structured line: %q, whole %q", l[0].Text, got)
	}
	if l[1].Text != `{"user_id":123}` || l[1].Event.Logs[0].Text != l[1].Text {
		t.Errorf("a line of fields alone: %+v", l[1])
	}
	if l[2].Text != "plain <text>" || l[2].ID != "c" {
		t.Errorf("a line with an odd field: %+v", l[2])
	}
	if e := l[3].Event; e.Trigger != workers.TriggerAlarm || e.CPU != 1500*time.Microsecond {
		t.Errorf("an alarm: %+v", e)
	}
	if e := l[4].Event; e.Trigger != workers.TriggerCron || e.Subject != "*/5 * * * *" || e.Outcome != "" {
		t.Errorf("a scheduled run: %+v", e)
	}
	if x := l[5].Event.Exceptions; len(x) != 1 || x[0].Name != "TypeError" || !x[0].Time.Equal(l[5].Time) || l[5].Text != "TypeError: x is not a function" {
		t.Errorf("an exception: %+v", l[5])
	}
}

// TestLogRequest sends what Cloudflare documents: times in milliseconds, a list as one text, and each value with its type.
func TestLogRequest(t *testing.T) {
	s := cftest.Demo()
	var body map[string]any
	s.Handle("POST /accounts/{account}/workers/observability/telemetry/query", func(r *cftest.Request) cftest.Response {
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Error(err)
		}
		return cftest.Result(map[string]any{"events": nil})
	})
	q := lately(time.Hour, workers.LogFilter{Key: "$workers.outcome", Operation: "in", Value: "ok,exception"}, workers.LogFilter{Key: "$workers.cpuTimeMs", Operation: "gt", Value: 10}, workers.LogFilter{Key: "admin", Operation: "eq", Value: false}, workers.LogFilter{Key: "user_id", Operation: "exists"})
	if page, err := workers.NewClient(s.Session()).StoredLogs(t.Context(), account, q, 9999, "last"); err != nil || len(page.Lines) != 0 {
		t.Fatalf("%+v, %v", page, err)
	}
	when, filters := body["timeframe"].(map[string]any), body["parameters"].(map[string]any)["filters"].([]any)
	if when["from"] != float64(q.From.UnixMilli()) || when["to"] != float64(q.To.UnixMilli()) || body["limit"] != 2000.0 || body["offset"] != "last" || body["view"] != "events" || body["dry"] != true || body["queryId"] == "" {
		t.Errorf("sent %v", body)
	}
	for i, want := range []map[string]any{{"key": "$metadata.service", "operation": "eq", "type": "string", "value": "acme-api"}, {"key": "$workers.outcome", "operation": "in", "type": "string", "value": "ok,exception"},
		{"key": "$workers.cpuTimeMs", "operation": "gt", "type": "number", "value": 10.0}, {"key": "admin", "operation": "eq", "type": "boolean", "value": false}, {"key": "user_id", "operation": "exists", "type": "string"}} {
		got := filters[i].(map[string]any)
		same := len(got) == len(want)
		for k, v := range want {
			same = same && got[k] == v
		}
		if !same {
			t.Errorf("filter %d = %v, want %v", i, got, want)
		}
	}
}

func TestStoredLogsRefused(t *testing.T) {
	s := cftest.Demo()
	s.Handle("POST /accounts/{account}/workers/observability/telemetry/query", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Forbidden")
	})
	c := workers.NewClient(s.Session())
	if _, err := c.StoredLogs(t.Context(), account, lately(time.Hour), 10, ""); session.KindOf(err) != session.KindForbidden {
		t.Errorf("StoredLogs: %v", err)
	}
	if _, err := c.StoredRun(t.Context(), account, workers.StoredLog{Request: "r", Time: time.Now()}); session.KindOf(err) != session.KindForbidden {
		t.Errorf("StoredRun: %v", err)
	}
}
