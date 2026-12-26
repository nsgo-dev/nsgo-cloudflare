package workers

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/tail"
)

// LogRetention is how long Cloudflare keeps stored logs, and the longest stretch a query may cover.
const LogRetention = 7 * 24 * time.Hour

// LogQuery says which stored log lines are meant. All of what it names must hold.
type LogQuery struct {
	// From and To bound the lines' time, LogRetention apart at most.
	From, To time.Time
	// Script is the name of the Worker they are of, empty for all of the account's.
	Script string
	// Search is text somewhere in the line or in what Cloudflare knows of its run, whatever its case.
	Search  string
	Filters []LogFilter
}

// LogFilter compares a field of the lines.
type LogFilter struct {
	// Key is the field, such as "$metadata.level", "$workers.outcome", or "user_id" for one the script logged itself. LogKeys lists them.
	Key string
	// Operation is "eq", "neq", "includes", "not_includes", "starts_with", "ends_with", "regex", "in", "not_in", "gt", "gte", "lt", "lte", "exists" or "is_null". Text is compared with its case.
	Operation string
	// Value is a string, a number or a bool, as the field is. "in" and "not_in" take a string with commas between the values, "exists" and "is_null" none.
	Value any
}

// StoredLog is a line of the stored logs: one a run wrote to its console, an exception it did not catch, or the line Cloudflare adds for the run itself.
type StoredLog struct {
	ID     string
	Time   time.Time
	Script string
	// Level is "debug", "info", "log", "warn" or "error".
	Level string
	Text  string
	// Run says that this is the run's own line, which has the most of Event.
	Run bool
	// Event is the run the line is of, as far as the line tells: what started it, and mostly only the run's own line how it ended. Its Logs and Exceptions are this line's.
	Event Event
	// Request is the ID all lines of a run share. Ray is that of an HTTP request in Cloudflare's other logs, Version that of the script's version.
	Request, Ray, Version string
	// Raw is all of the line's fields, as Cloudflare has them.
	Raw json.RawMessage
}

// LogPage is a page of stored lines.
type LogPage struct {
	Lines []StoredLog
	// Next is what After is for the next page, empty on the last one.
	Next string
}

// maxLogPage is how many lines Cloudflare returns at most to a request.
const maxLogPage = 2000

// StoredLogs returns a page of the stored lines q asks for, in Cloudflare's order, which is the newest first: at most limit of them, 2,000 being the most, that follow after, a page's Next or empty for the first page. A line can be found some 15 to 60 seconds after it was written.
func (c *Client) StoredLogs(ctx context.Context, accountID string, q LogQuery, limit int, after string) (LogPage, error) {
	limit = min(max(limit, 1), maxLogPage)
	in := telemetryRun{QueryID: "stored-logs", View: "events", Limit: limit, Offset: after, Dry: true, Timeframe: timeframe(q), Parameters: telemetryParameters{Datasets: workersDataset, Filters: q.filters(), Needle: q.needle()}}
	if after != "" {
		in.Direction = "next"
	}
	var got struct {
		Events struct{ Events []json.RawMessage }
	}
	if err := c.session.JSON(ctx, http.MethodPost, telemetryPath(accountID, "query"), nil, in, &got); err != nil {
		return LogPage{}, err
	}
	page := LogPage{Lines: make([]StoredLog, 0, len(got.Events.Events))}
	for _, raw := range got.Events.Events {
		page.Lines = append(page.Lines, parseStored(raw))
	}
	if n := len(page.Lines); n >= limit {
		page.Next = page.Lines[n-1].ID
	}
	return page, nil
}

// StoredRun is one run of a script with all that was stored of it.
type StoredRun struct {
	Event
	// Request, Ray and Version are as in StoredLog.
	Request, Ray, Version string
}

// aroundRun is how far from a line the rest of its run is looked for: a scheduled run takes a quarter of an hour at most, and a query costs by the time it covers.
const aroundRun = time.Hour

// StoredRun returns the run line is of, with its console and exceptions in the order they came. Lines more than an hour from this one, as an open WebSocket can have, are left out.
func (c *Client) StoredRun(ctx context.Context, accountID string, line StoredLog) (StoredRun, error) {
	var lines []StoredLog
	q := LogQuery{From: line.Time.Add(-aroundRun), To: line.Time.Add(aroundRun), Script: line.Script, Filters: []LogFilter{{"$metadata.requestId", "eq", line.Request}}}
	for after, more := "", line.Request != ""; more; more = after != "" {
		page, err := c.StoredLogs(ctx, accountID, q, maxLogPage, after)
		if err != nil {
			return StoredRun{}, err
		}
		lines, after = append(lines, page.Lines...), page.Next
	}
	if len(lines) == 0 {
		// It was logged outside a run, or its seven days are over by now.
		lines = []StoredLog{line}
	}
	// A script's clock stands still while it computes, so lines often share a time: those came the newest first too.
	slices.Reverse(lines)
	slices.SortStableFunc(lines, func(a, b StoredLog) int { return a.Time.Compare(b.Time) })
	run := StoredRun{Event: lines[0].Event, Request: line.Request}
	if i := slices.IndexFunc(lines, func(l StoredLog) bool { return l.Run }); i >= 0 {
		run.Event = lines[i].Event
	}
	run.Logs, run.Exceptions = nil, nil
	for _, l := range lines {
		run.Logs, run.Exceptions = append(run.Logs, l.Event.Logs...), append(run.Exceptions, l.Event.Exceptions...)
		run.Outcome = cmp.Or(run.Outcome, l.Event.Outcome)
		run.Ray, run.Version = cmp.Or(run.Ray, l.Ray), cmp.Or(run.Version, l.Version)
	}
	return run, nil
}

// LogKey is a field stored lines have.
type LogKey struct {
	Name string
	// Type is "string", "number" or "boolean".
	Type     string
	LastSeen time.Time
}

// LogKeys returns the fields of the lines q asks for, at most limit of them.
func (c *Client) LogKeys(ctx context.Context, accountID string, q LogQuery, limit int) ([]LogKey, error) {
	when := timeframe(q)
	in := struct {
		Datasets []string          `json:"datasets"`
		Filters  []telemetryFilter `json:"filters"`
		Needle   *telemetryNeedle  `json:"needle,omitempty"`
		From     int64             `json:"from"`
		To       int64             `json:"to"`
		Limit    int               `json:"limit"`
	}{workersDataset, q.filters(), q.needle(), when.From, when.To, limit}
	var got []struct {
		Key, Type  string
		LastSeenAt float64
	}
	if err := c.session.JSON(ctx, http.MethodPost, telemetryPath(accountID, "keys"), nil, in, &got); err != nil {
		return nil, err
	}
	keys := make([]LogKey, len(got))
	for i, k := range got {
		keys[i] = LogKey{Name: k.Key, Type: k.Type, LastSeen: time.UnixMilli(int64(k.LastSeenAt))}
	}
	return keys, nil
}

// LogValues returns the values key has in the lines q asks for, at most limit of them: strings, float64s or bools, as the key's Type says.
func (c *Client) LogValues(ctx context.Context, accountID string, q LogQuery, key LogKey, limit int) ([]any, error) {
	in := struct {
		Datasets  []string           `json:"datasets"`
		Key       string             `json:"key"`
		Type      string             `json:"type"`
		Filters   []telemetryFilter  `json:"filters"`
		Needle    *telemetryNeedle   `json:"needle,omitempty"`
		Timeframe telemetryTimeframe `json:"timeframe"`
		Limit     int                `json:"limit"`
	}{workersDataset, key.Name, key.Type, q.filters(), q.needle(), timeframe(q), limit}
	var got []struct{ Value any }
	if err := c.session.JSON(ctx, http.MethodPost, telemetryPath(accountID, "values"), nil, in, &got); err != nil {
		return nil, err
	}
	values := make([]any, len(got))
	for i, v := range got {
		values[i] = v.Value
	}
	return values, nil
}

// The SDK has a union of types for the filters of each of the three requests, and its events drop the fields a script logs, so these are the package's own.

// workersDataset is where Cloudflare puts what Workers log, beside the telemetry of its other products.
var workersDataset = []string{"cloudflare-workers"}

type telemetryRun struct {
	// QueryID names the query, which matters only for one that is saved.
	QueryID string `json:"queryId"`
	View    string `json:"view"`
	Limit   int    `json:"limit"`
	// Offset is the ID of the line before the page's first.
	Offset    string `json:"offset,omitempty"`
	Direction string `json:"offsetDirection,omitempty"`
	// Dry keeps Cloudflare from storing the answer for a later look.
	Dry        bool                `json:"dry"`
	Timeframe  telemetryTimeframe  `json:"timeframe"`
	Parameters telemetryParameters `json:"parameters"`
}

type telemetryTimeframe struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

type telemetryParameters struct {
	Datasets []string          `json:"datasets"`
	Filters  []telemetryFilter `json:"filters"`
	Needle   *telemetryNeedle  `json:"needle,omitempty"`
}

type telemetryFilter struct {
	Key       string `json:"key"`
	Operation string `json:"operation"`
	Type      string `json:"type"`
	Value     any    `json:"value,omitempty"`
}

type telemetryNeedle struct {
	Value string `json:"value"`
	Regex bool   `json:"isRegex"`
	Case  bool   `json:"matchCase"`
}

func telemetryPath(accountID, what string) string {
	return "accounts/" + url.PathEscape(accountID) + "/workers/observability/telemetry/" + what
}

func timeframe(q LogQuery) telemetryTimeframe {
	return telemetryTimeframe{q.From.UnixMilli(), q.To.UnixMilli()}
}

func (q LogQuery) needle() *telemetryNeedle {
	if q.Search == "" {
		return nil
	}
	return &telemetryNeedle{Value: q.Search}
}

func (q LogQuery) filters() []telemetryFilter {
	out := []telemetryFilter{}
	if q.Script != "" {
		out = append(out, telemetryFilter{"$metadata.service", "eq", "string", q.Script})
	}
	for _, f := range q.Filters {
		typ := "number"
		switch f.Value.(type) {
		case string, nil:
			typ = "string"
		case bool:
			typ = "boolean"
		}
		out = append(out, telemetryFilter{f.Key, f.Operation, typ, f.Value})
	}
	return out
}

// invocationLine is the type of the line Cloudflare adds for each run.
const invocationLine = "cf-worker-event"

func parseStored(raw json.RawMessage) StoredLog {
	var in struct {
		Timestamp float64
		// Source is what was logged: a text, or an object of the script's own fields beside message, level and exception.
		Source   json.RawMessage
		Metadata struct {
			ID, RequestID, RayID, Service, Level, Message, Error, Type string
			StatusCode                                                 int
		} `json:"$metadata"`
		Workers struct {
			EventType, ScriptName, Outcome, Entrypoint, RequestID string
			CPUTimeMs, WallTimeMs                                 float64
			Event                                                 json.RawMessage
			ScriptVersion                                         struct{ ID string }
		} `json:"$workers"`
	}
	// A field of another type than expected leaves the others read, and is still in Raw.
	_ = json.Unmarshal(raw, &in)
	m, w := in.Metadata, in.Workers
	l := StoredLog{ID: m.ID, Time: time.UnixMilli(int64(in.Timestamp)), Script: cmp.Or(m.Service, w.ScriptName), Level: m.Level, Run: m.Type == invocationLine, Request: cmp.Or(m.RequestID, w.RequestID), Ray: m.RayID, Version: w.ScriptVersion.ID, Raw: raw}
	var source struct {
		Message   json.RawMessage
		Level     any
		Exception *struct {
			Name, Stack string
			Message     json.RawMessage
			Timestamp   float64
		}
	}
	_ = json.Unmarshal(in.Source, &source)
	if level, ok := source.Level.(string); ok {
		l.Level = cmp.Or(l.Level, level)
	}
	l.Text = cmp.Or(m.Message, m.Error)
	if l.Text == "" && len(source.Message) > 0 {
		l.Text = tail.Printed(source.Message)
	}
	if l.Text == "" && len(in.Source) > 0 && string(in.Source) != "null" {
		l.Text = tail.Printed(in.Source)
	}

	ms := func(n float64) time.Duration { return time.Duration(n * float64(time.Millisecond)) }
	run := tail.Event{Time: l.Time, Outcome: w.Outcome, CPU: ms(w.CPUTimeMs), Wall: ms(w.WallTimeMs)}
	run.Tell(w.Event, w.Entrypoint)
	l.Event = eventOf(run)
	// The type says what the event's own fields may not.
	if t, ok := storedTriggers[w.EventType]; ok && t != l.Event.Trigger {
		l.Event.Trigger, l.Event.Subject = t, ""
	}
	if l.Run && l.Event.Subject == "" && slices.Contains([]Trigger{TriggerCron, TriggerQueue, TriggerEmail, TriggerRPC}, l.Event.Trigger) {
		l.Event.Subject = m.Message
	}
	l.Event.Status = cmp.Or(l.Event.Status, m.StatusCode)
	switch x := source.Exception; {
	case x != nil:
		at := l.Time
		if x.Timestamp > 0 {
			at = time.UnixMilli(int64(x.Timestamp))
		}
		one := Exception{Time: at, Name: x.Name, Stack: x.Stack}
		if len(x.Message) > 0 {
			one.Message = tail.Printed(x.Message)
		}
		l.Event.Exceptions = []Exception{one}
		l.Text = one.text()
	case !l.Run:
		l.Event.Logs = []Log{{Time: l.Time, Level: l.Level, Text: whole(l.Text, in.Source)}}
	}
	return l
}

// storedTriggers are Cloudflare's types of events that this package has a word for.
var storedTriggers = map[string]Trigger{"fetch": TriggerRequest, "scheduled": TriggerCron, "cron": TriggerCron, "alarm": TriggerAlarm, "queue": TriggerQueue, "email": TriggerEmail, "rpc": TriggerRPC, "jsrpc": TriggerRPC, "tail": TriggerTail}

// whole is a line with the fields the script logged beside its message, which the text alone leaves out.
func whole(text string, source json.RawMessage) string {
	var fields map[string]json.RawMessage
	// Without a message the text is the object itself.
	if json.Unmarshal(source, &fields) != nil || strings.HasPrefix(text, "{") {
		return text
	}
	delete(fields, "level")
	delete(fields, "message")
	if len(fields) == 0 {
		return text
	}
	var rest bytes.Buffer
	enc := json.NewEncoder(&rest)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(fields)
	return strings.TrimSpace(text + " " + rest.String())
}
