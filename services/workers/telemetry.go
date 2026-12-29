package workers

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/tail"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/telemetry"
)

// LogRetention is how long Cloudflare keeps stored logs, and the longest stretch a query may cover.
const LogRetention = telemetry.Retention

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

// workersDataset is where Cloudflare puts what Workers log, beside the telemetry of its other products.
const workersDataset = "cloudflare-workers"

func (q LogQuery) telemetry() telemetry.Query {
	out := telemetry.Query{Dataset: workersDataset, From: q.From, To: q.To, Search: q.Search}
	if q.Script != "" {
		out.Filters = append(out.Filters, telemetry.Filter{Key: "$metadata.service", Operation: "eq", Value: q.Script})
	}
	for _, f := range q.Filters {
		out.Filters = append(out.Filters, telemetry.Filter(f))
	}
	return out
}

// StoredLogs returns a page of the stored lines q asks for, in Cloudflare's order, which is the newest first: at most limit of them, 2,000 being the most, that follow after, a page's Next or empty for the first page. A line can be found some 15 to 60 seconds after it was written.
func (c *Client) StoredLogs(ctx context.Context, accountID string, q LogQuery, limit int, after string) (LogPage, error) {
	limit = min(max(limit, 1), telemetry.MaxPage)
	events, err := telemetry.Events(ctx, c.session, accountID, q.telemetry(), limit, after)
	if err != nil {
		return LogPage{}, err
	}
	page := LogPage{Lines: make([]StoredLog, len(events))}
	var logsSlab []Log
	if len(events) > 0 {
		logsSlab = make([]Log, len(events))
	}
	extraFields := make(map[string]json.RawMessage, 8)
	var appendBuf []byte
	for i, raw := range events {
		page.Lines[i] = parseStored(raw, logsSlab[i:i+1:i+1], extraFields, &appendBuf)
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
		page, err := c.StoredLogs(ctx, accountID, q, telemetry.MaxPage, after)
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
	got, err := telemetry.Keys(ctx, c.session, accountID, q.telemetry(), limit)
	if err != nil {
		return nil, err
	}
	keys := make([]LogKey, len(got))
	for i, k := range got {
		keys[i] = LogKey(k)
	}
	return keys, nil
}

// LogValues returns the values key has in the lines q asks for, at most limit of them: strings, float64s or bools, as the key's Type says.
func (c *Client) LogValues(ctx context.Context, accountID string, q LogQuery, key LogKey, limit int) ([]any, error) {
	return telemetry.Values(ctx, c.session, accountID, q.telemetry(), telemetry.Key(key), limit)
}

// invocationLine is the type of the line Cloudflare adds for each run.
const invocationLine = "cf-worker-event"

func parseStored(raw json.RawMessage, logSlot []Log, extraFields map[string]json.RawMessage, appendBuf *[]byte) StoredLog {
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
			Event                                                 tail.EventData
			ScriptVersion                                         struct{ ID string }
		} `json:"$workers"`
	}
	// A field of another type than expected leaves the others read, and is still in Raw.
	if rest, err := segjson.Parse(raw, &in, segjson.DontCopyRawMessage); err != nil || len(rest) != 0 {
		_ = json.Unmarshal(raw, &in)
	}
	m, w := in.Metadata, in.Workers
	l := StoredLog{ID: m.ID, Time: time.UnixMilli(int64(in.Timestamp)), Script: cmp.Or(m.Service, w.ScriptName), Level: m.Level, Run: m.Type == invocationLine, Request: cmp.Or(m.RequestID, w.RequestID), Ray: m.RayID, Version: w.ScriptVersion.ID, Raw: raw}

	var sourceMsg, sourceLevel, sourceExc gjson.Result
	var hasMsg, exactMsg, hasLevel, exactLevel, hasExc, exactExc bool
	var extraCount int
	var src gjson.Result
	if len(in.Source) > 0 {
		src = gjson.ParseBytes(in.Source)
		if src.IsObject() {
			src.ForEach(func(k, v gjson.Result) bool {
				key := k.Str
				switch key {
				case "message":
					sourceMsg, hasMsg, exactMsg = v, true, true
					return true
				case "level":
					sourceLevel, hasLevel, exactLevel = v, true, true
					return true
				case "exception":
					sourceExc, hasExc, exactExc = v, true, true
					extraCount++
					return true
				}
				extraCount++
				if !exactMsg && strings.EqualFold(key, "message") {
					sourceMsg, hasMsg = v, true
				} else if !exactLevel && l.Level == "" && strings.EqualFold(key, "level") {
					sourceLevel, hasLevel = v, true
				} else if !exactExc && strings.EqualFold(key, "exception") {
					sourceExc, hasExc = v, true
				}
				return true
			})
		}
	}
	if l.Level == "" && hasLevel && sourceLevel.Type == gjson.String {
		l.Level = sourceLevel.Str
	}
	var sourceException *struct {
		Name, Stack string
		Message     json.RawMessage
		Timestamp   float64
	}
	if hasExc {
		_ = segjson.Unmarshal([]byte(sourceExc.Raw), &sourceException)
	}
	l.Text = cmp.Or(m.Message, m.Error)
	if l.Text == "" && hasMsg {
		l.Text = tail.PrintedResult(sourceMsg)
	}
	if l.Text == "" && len(in.Source) > 0 && src.Type != gjson.Null {
		l.Text = tail.PrintedResult(src)
	}

	ms := func(n float64) time.Duration { return time.Duration(n * float64(time.Millisecond)) }
	run := tail.Event{Time: l.Time, Outcome: w.Outcome, CPU: ms(w.CPUTimeMs), Wall: ms(w.WallTimeMs)}
	run.TellData(&w.Event, w.Entrypoint)
	l.Event = eventOf(run)
	// The type says what the event's own fields may not.
	if t, ok := storedTriggers[w.EventType]; ok && t != l.Event.Trigger {
		l.Event.Trigger, l.Event.Subject = t, ""
	}
	if l.Run && l.Event.Subject == "" {
		switch l.Event.Trigger {
		case TriggerCron, TriggerQueue, TriggerEmail, TriggerRPC:
			l.Event.Subject = m.Message
		}
	}
	l.Event.Status = cmp.Or(l.Event.Status, m.StatusCode)
	switch x := sourceException; {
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
		logText := l.Text
		if extraCount > 0 && !strings.HasPrefix(logText, "{") {
			clear(extraFields)
			src.ForEach(func(k, v gjson.Result) bool {
				if k.Str != "level" && k.Str != "message" {
					extraFields[k.Str] = json.RawMessage(v.Raw)
				}
				return true
			})
			if len(extraFields) > 0 {
				rest, _ := segjson.Append((*appendBuf)[:0], extraFields, segjson.SortMapKeys|segjson.TrustRawMessage)
				*appendBuf = rest
				if logText == "" {
					logText = strings.TrimSpace(string(rest))
				} else {
					var b strings.Builder
					b.Grow(len(logText) + 1 + len(rest))
					b.WriteString(logText)
					b.WriteByte(' ')
					b.Write(rest)
					logText = strings.TrimSpace(b.String())
				}
			}
		}
		logSlot[0] = Log{Time: l.Time, Level: l.Level, Text: logText}
		l.Event.Logs = logSlot
	}
	return l
}

// storedTriggers are Cloudflare's types of events that this package has a word for.
var storedTriggers = map[string]Trigger{"fetch": TriggerRequest, "scheduled": TriggerCron, "cron": TriggerCron, "alarm": TriggerAlarm, "queue": TriggerQueue, "email": TriggerEmail, "rpc": TriggerRPC, "jsrpc": TriggerRPC, "tail": TriggerTail}
