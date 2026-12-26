package cftest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// workersStored are the stored log lines of a script over the last seven days, the newest first: the runs the tail tells of, one every 25 minutes.
func workersStored(s *Server, script, host, version string, runs []func(host string) map[string]any) []map[string]any {
	const runsKept, every = 400, 25 * time.Minute
	lines, now := []map[string]any{}, time.Now().Truncate(time.Second)
	for i := runsKept - 1; i >= 0; i-- {
		run, at := runs[i%len(runs)](host), now.Add(-time.Duration(i)*every-40*time.Second)
		event, request := run["event"].(map[string]any), s.ID()
		about := map[string]any{"scriptName": script, "requestId": request, "eventType": "fetch", "executionModel": "stateless", "truncated": false, "scriptVersion": map[string]any{"id": version}, "event": event}
		message, ray := "", ""
		if cron, ok := event["cron"].(string); ok {
			about["eventType"], message = "cron", cron
			event["scheduledTime"] = at.UnixMilli()
		} else {
			r := event["request"].(map[string]any)
			message, ray = fmt.Sprint(r["method"], " ", r["url"]), request[16:]
		}
		line := func(typ, level, text string, source any, more map[string]any) {
			meta := map[string]any{"id": s.ID(), "requestId": request, "service": script, "level": level, "message": text, "type": typ, "account": AccountID, "origin": about["eventType"], "trigger": message}
			if ray != "" {
				meta["rayId"] = ray
			}
			w := maps.Clone(about)
			for k, v := range more {
				w[k] = v
			}
			lines = append(lines, map[string]any{"dataset": "cloudflare-workers", "timestamp": at.UnixMilli(), "source": source, "$metadata": meta, "$workers": w})
		}
		// A scheduled run's own line has neither an outcome nor its times.
		ended, level := map[string]any{"outcome": run["outcome"], "cpuTimeMs": run["cpuTime"], "wallTimeMs": run["wallTime"]}, "info"
		if about["eventType"] == "cron" {
			ended = nil
		}
		if run["outcome"] != "ok" {
			level = "error"
		}
		line("cf-worker-event", level, message, map[string]any{"message": message, "level": level}, ended)
		// A Worker's clock stands still while it computes, so all of a run's lines have one time.
		logs, _ := run["logs"].([]map[string]any)
		for _, l := range logs {
			words := []string{}
			for _, part := range l["message"].([]any) {
				text, ok := part.(string)
				if !ok {
					data, _ := json.Marshal(part)
					text = string(data)
				}
				words = append(words, text)
			}
			text, level := strings.Join(words, " "), l["level"].(string)
			line("cf-worker-log", level, text, map[string]any{"message": text, "level": level}, nil)
		}
		thrown, _ := run["exceptions"].([]map[string]any)
		for _, x := range thrown {
			text := fmt.Sprint(x["name"], ": ", x["message"])
			line("cf-worker", "error", text, map[string]any{"message": text, "level": "error", "exception": map[string]any{"name": x["name"], "message": x["message"], "stack": x["stack"], "timestamp": at.UnixMilli()}}, nil)
		}
	}
	slices.Reverse(lines)
	return lines
}

// workersTelemetry answers the queries of the stored logs, the scripts' and those of the other products in events.
func workersTelemetry(s *Server, scripts func() []*workersDemo) {
	s.events["cloudflare-workers"] = func() []map[string]any {
		var lines []map[string]any
		for _, d := range scripts() {
			if d.stored != nil {
				lines = append(lines, d.stored()...)
			}
		}
		return lines
	}
	type filter struct {
		Key, Operation, Type string
		Value                any
	}
	type query struct {
		QueryID, View   string
		Limit           int
		Offset          string
		OffsetDirection string
		Timeframe       struct{ From, To int64 }
		From, To        int64
		Filters         []filter
		Needle          *struct{ Value string }
		Key             string
		Datasets        []string
		Parameters      struct {
			Datasets []string
			Filters  []filter
			Needle   *struct{ Value string }
		}
	}
	refused := envelope(http.StatusBadRequest, map[string]any{"success": false, "result": nil, "errors": []any{map[string]any{"message": "Bad Request"}}})
	// matching are the lines a request is about, and whether Cloudflare takes the request.
	matching := func(r *Request, q query) ([]map[string]any, bool) {
		if q.Timeframe.To == 0 {
			q.Timeframe.From, q.Timeframe.To = q.From, q.To
		}
		if q.Timeframe.From >= q.Timeframe.To || q.Timeframe.To-q.Timeframe.From > (7*24*time.Hour).Milliseconds() || q.Limit > 2000 {
			return nil, false
		}
		filters, needle := append(q.Filters, q.Parameters.Filters...), q.Needle
		if needle == nil {
			needle = q.Parameters.Needle
		}
		found, ok := []map[string]any{}, true
		if r.PathValue("account") != AccountID {
			return found, ok
		}
		for _, name := range append(q.Datasets, q.Parameters.Datasets...) {
			lines := s.events[name]
			if lines == nil {
				continue
			}
			for _, line := range lines() {
				if at := line["timestamp"].(int64); at < q.Timeframe.From || at > q.Timeframe.To {
					continue
				}
				fits := true
				for _, f := range filters {
					holds, valid := workersHolds(workersField(line, f.Key), f.Operation, f.Value)
					fits, ok = fits && holds, ok && valid
				}
				if text, _ := json.Marshal(line); fits && (needle == nil || strings.Contains(strings.ToLower(string(text)), strings.ToLower(needle.Value))) {
					found = append(found, line)
				}
			}
		}
		slices.SortStableFunc(found, func(a, b map[string]any) int { return cmp.Compare(b["timestamp"].(int64), a["timestamp"].(int64)) })
		return found, ok
	}
	const path = "POST /accounts/{account}/workers/observability/telemetry/"
	s.Handle(path+"query", func(r *Request) Response {
		var q query
		if json.Unmarshal(r.Body, &q) != nil || q.QueryID == "" || q.View != "events" {
			return refused
		}
		found, ok := matching(r, q)
		if !ok {
			return refused
		}
		count := len(found)
		if q.Offset != "" {
			i := slices.IndexFunc(found, func(l map[string]any) bool { return workersField(l, "$metadata.id") == q.Offset })
			found = found[i+1:]
		}
		found = found[:min(len(found), cmp.Or(q.Limit, 50))]
		return Result(map[string]any{"run": map[string]any{"id": s.ID(), "status": "COMPLETED", "dry": true}, "statistics": map[string]any{"elapsed": .04, "rows_read": count, "bytes_read": count * 900},
			"events": map[string]any{"count": count, "events": found, "fields": []any{}, "series": []any{}}})
	})
	s.Handle(path+"keys", func(r *Request) Response {
		var q query
		found, ok := []map[string]any{}, json.Unmarshal(r.Body, &q) == nil
		if ok {
			found, ok = matching(r, q)
		}
		if !ok {
			return refused
		}
		keys := []map[string]any{}
		seen := map[string]bool{}
		for _, line := range found {
			workersFields(line, func(key string, v any) {
				if typ := workersType(v); typ != "" && !seen[key] {
					seen[key] = true
					keys = append(keys, map[string]any{"key": key, "type": typ, "lastSeenAt": line["timestamp"]})
				}
			})
		}
		slices.SortFunc(keys, func(a, b map[string]any) int { return cmp.Compare(a["key"].(string), b["key"].(string)) })
		return Result(keys[:min(len(keys), cmp.Or(q.Limit, 1000))])
	})
	s.Handle(path+"values", func(r *Request) Response {
		var q query
		found, ok := []map[string]any{}, json.Unmarshal(r.Body, &q) == nil
		if ok {
			found, ok = matching(r, q)
		}
		if !ok || q.Key == "" {
			return refused
		}
		values, seen := []map[string]any{}, map[any]bool{}
		for _, line := range found {
			if v := workersField(line, q.Key); workersType(v) != "" && !seen[v] {
				seen[v] = true
				values = append(values, map[string]any{"dataset": line["dataset"], "key": q.Key, "type": workersType(v), "value": v})
			}
		}
		return Result(values[:min(len(values), cmp.Or(q.Limit, 50))])
	})
}

func workersType(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case int, int64, float64:
		return "number"
	}
	return ""
}

// workersFields calls each with the fields of a line by their full names: what a script logged goes by its own.
func workersFields(line map[string]any, each func(key string, v any)) {
	var walk func(prefix string, o map[string]any)
	walk = func(prefix string, o map[string]any) {
		for k, v := range o {
			if inner, ok := v.(map[string]any); ok {
				walk(prefix+k+".", inner)
				continue
			}
			each(prefix+k, v)
		}
	}
	for _, part := range []string{"$metadata", "$workers"} {
		if o, ok := line[part].(map[string]any); ok {
			walk(part+".", o)
		}
	}
	if source, ok := line["source"].(map[string]any); ok {
		walk("", source)
	}
}

func workersField(line map[string]any, key string) (value any) {
	workersFields(line, func(k string, v any) {
		if k == key {
			value = v
		}
	})
	return value
}

// workersHolds compares a field, nil where a line has none, and reports whether the comparison is one Cloudflare takes.
func workersHolds(field any, operation string, value any) (holds, valid bool) {
	text, want := fmt.Sprint(field), fmt.Sprint(value)
	if field == nil {
		text = ""
	}
	number := func() (a, b float64) {
		_, _ = fmt.Sscan(text, &a)
		_, _ = fmt.Sscan(want, &b)
		return a, b
	}
	a, b := number()
	switch operation {
	case "exists":
		return field != nil, true
	case "is_null":
		return field == nil, true
	case "in", "not_in":
		list, ok := value.(string)
		return slices.Contains(strings.Split(list, ","), text) == (operation == "in"), ok
	case "eq":
		return field != nil && text == want, true
	case "neq":
		return text != want, true
	case "includes":
		return strings.Contains(text, want), true
	case "not_includes":
		return !strings.Contains(text, want), true
	case "starts_with":
		return strings.HasPrefix(text, want), true
	case "ends_with":
		return strings.HasSuffix(text, want), true
	case "regex":
		re, err := regexp.Compile(want)
		return err == nil && re.MatchString(text), err == nil
	case "gt":
		return a > b, true
	case "gte":
		return a >= b, true
	case "lt":
		return a < b, true
	case "lte":
		return a <= b, true
	}
	return false, false
}
