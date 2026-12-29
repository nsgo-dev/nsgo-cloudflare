package aigateway

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/telemetry"
)

// dataset is where Workers Logs keeps what goes through AI gateways, by Cloudflare's list of its datasets.
const dataset = "ai-gateway"

// WorkersLogsRetention is how long Workers Logs keeps a log.
const WorkersLogsRetention = telemetry.Retention

// LogsInWorkers reports whether the account's logs are in Workers Logs, where WorkersLogs reads them, rather than with its gateways, where Logs does. Cloudflare puts them there for accounts whose first gateway is from September 24, 2026 or later, and for those that moved.
func (c *Client) LogsInWorkers(ctx context.Context) (bool, error) {
	var state struct{ Platform string }
	err := c.session.JSON(ctx, http.MethodGet, strings.TrimSuffix(c.base, "gateways")+"logging-state", nil, nil, &state)
	return state.Platform == "workers_observability", err
}

// LogFields are the fields that the account's logs have in Workers Logs, by which WorkersLogs narrows them. Cloudflare does not document their names there, so they are found among those the logs have: the ones with a name its other AI Gateway logs give the same thing.
type LogFields struct {
	// Gateway, Provider, Model, Success, Status and Cached are empty where the logs have no such field.
	Gateway, Provider, Model, Success, Status, Cached LogField
}

// LogField is a field's whole name, and the type of its values: "string", "number" or "boolean".
type LogField struct{ Key, Type string }

// Outcome reports whether the logs can be narrowed to those that succeeded.
func (f LogFields) Outcome() bool { return f.Success.Key != "" || f.Status.Key != "" }

// maxKeys is how many fields LogFields looks through: what requests give as metadata has fields of its own.
const maxKeys = 1000

// LogFields returns the fields of the account's logs in Workers Logs of the last seven days.
func (c *Client) LogFields(ctx context.Context) (LogFields, error) {
	now := time.Now()
	keys, err := telemetry.Keys(ctx, c.session, c.accountID, telemetry.Query{Dataset: dataset, From: now.Add(-WorkersLogsRetention), To: now}, maxKeys)
	if err != nil {
		return LogFields{}, err
	}
	names := make([]string, len(keys))
	for i, k := range keys {
		names[i] = k.Name
	}
	idx := indexKeys(names)
	find := func(as ...string) LogField {
		if i := idx.named(as...); i >= 0 {
			return LogField{keys[i].Name, keys[i].Type}
		}
		return LogField{}
	}
	return LogFields{Gateway: find(gatewayNames...), Provider: find("provider"), Model: find("model"), Success: find("success"), Status: find("statuscode"), Cached: find("cached")}, nil
}

// gatewayNames are the names of the field with a log's gateway, without their capitals and underscores.
var gatewayNames = []string{"gateway", "gatewayid"}

type indexedKeys struct {
	paths [][]string
}

func indexKeys(keys []string) indexedKeys {
	paths := make([][]string, len(keys))
	for i, key := range keys {
		paths[i] = strings.Split(strings.ToLower(strings.ReplaceAll(key, "_", "")), ".")
	}
	return indexedKeys{paths: paths}
}

// named is the index in keys of the field with one of the names, the outermost if there are several, or -1. What Cloudflare knows of every product's events, in $metadata, has only the status in common with a gateway's log, and what a request gave as its metadata may be called anything.
func (k indexedKeys) named(as ...string) int {
	best, depth := -1, 0
	for i, path := range k.paths {
		last := path[len(path)-1]
		if !slices.Contains(as, last) || slices.Contains(path[:len(path)-1], "metadata") || path[0] == "$metadata" && last != "statuscode" {
			continue
		}
		at := len(path)
		if path[0] == "$metadata" {
			// Only where the log itself has none.
			at += len(k.paths)
		}
		if best < 0 || at < depth {
			best, depth = i, at
		}
	}
	return best
}

// WorkersLogs returns a page of the logs of the gateway called id from Workers Logs, whose fields LogFields found. It goes back WorkersLogsRetention at most, and reads q.After in place of q.Page. A filter by a field the logs do not have keeps nothing, except that without fields.Gateway the logs are those of all gateways. The token needs a permission for Workers Observability besides that for AI Gateway.
func (c *Client) WorkersLogs(ctx context.Context, id string, fields LogFields, q LogQuery) (LogPage, error) {
	in := telemetry.Query{Dataset: dataset, From: q.Since, To: q.Until, Search: q.Search}
	if in.To.IsZero() {
		in.To = time.Now()
	}
	if oldest := in.To.Add(-WorkersLogsRetention); in.From.Before(oldest) {
		in.From = oldest
	}
	possible := true
	where := func(f LogField, operation string, value any) {
		possible = possible && f.Key != ""
		in.Filters = append(in.Filters, telemetry.Filter{Key: f.Key, Operation: operation, Value: value})
	}
	is := func(f LogField, want bool) {
		if f.Type == "string" {
			where(f, "eq", map[bool]string{true: "true", false: "false"}[want])
			return
		}
		where(f, "eq", want)
	}
	if fields.Gateway.Key != "" {
		where(fields.Gateway, "eq", id)
	}
	if q.Provider != "" {
		where(fields.Provider, "eq", q.Provider)
	}
	if q.Model != "" {
		where(fields.Model, "eq", q.Model)
	}
	switch {
	case q.Success == nil:
	case fields.Success.Key != "":
		is(fields.Success, *q.Success)
	case *q.Success:
		where(fields.Status, "lt", http.StatusBadRequest)
	default:
		where(fields.Status, "gte", http.StatusBadRequest)
	}
	if q.Cached != nil {
		is(fields.Cached, *q.Cached)
	}
	if !possible {
		return LogPage{Logs: []Log{}}, nil
	}
	events, err := telemetry.Events(ctx, c.session, c.accountID, in, logsPage, q.After)
	if err != nil {
		return LogPage{}, err
	}
	page := LogPage{Logs: make([]Log, len(events))}
	for i, raw := range events {
		page.Logs[i] = eventLog(raw)
	}
	if n := len(events); n >= logsPage {
		page.After = page.Logs[n-1].ID
	}
	return page, nil
}

// eventLog reads what is known of an event: the fields the API reference has for the events of all products, and those that go by a name Cloudflare's other AI Gateway logs use.
func eventLog(raw json.RawMessage) Log {
	var event map[string]any
	// The numbers stay as they are written: a long one in the metadata, such as a user's ID, would lose digits.
	// An event of another form than expected is still in Event.
	_, _ = segjson.Parse(raw, &event, segjson.UseNumber)
	fields := make(map[string]any, len(event)*2)
	flatten(fields, "", event)
	// source holds what was logged, whose fields go by their own names.
	if source, ok := event["source"].(map[string]any); ok {
		flatten(fields, "", source)
	}
	keys := slices.Sorted(maps.Keys(fields))
	idx := indexKeys(keys)
	find := func(as ...string) any {
		if i := idx.named(as...); i >= 0 {
			return fields[keys[i]]
		}
		return nil
	}
	text := func(v any) string { s, _ := v.(string); return s }
	number := func(v any) float64 {
		n, _ := v.(json.Number)
		f, _ := n.Float64()
		return f
	}
	is := func(v any) (yes, known bool) {
		if s, ok := v.(string); ok {
			return s == "true", s != ""
		}
		yes, known = v.(bool)
		return yes, known
	}

	l := Log{ID: text(fields["$metadata.id"]), Time: time.UnixMilli(int64(number(event["timestamp"]))), Provider: text(find("provider")), Model: text(find("model")), Path: text(find("path", "endpoint")), Status: int(number(find("statuscode"))),
		Duration: time.Duration(number(find("duration", "durationms")) * float64(time.Millisecond)), TokensIn: int(number(find("tokensin"))), TokensOut: int(number(find("tokensout"))), Cost: number(find("cost")), Event: raw}
	l.Cached, _ = is(find("cached"))
	var known bool
	if l.Success, known = is(find("success")); !known {
		l.Success = l.Status < http.StatusBadRequest && text(fields["$metadata.error"]) == "" && text(fields["$metadata.level"]) != "error"
	}
	switch m := find("metadata").(type) {
	case nil:
	case string:
		l.Metadata = m
	default:
		if out, err := segjson.Append(nil, m, segjson.SortMapKeys); err == nil {
			l.Metadata = string(out)
		}
	}
	return l
}

// flatten puts the fields of object into fields by their whole names, such as "$metadata.id", objects among them.
func flatten(fields map[string]any, prefix string, object map[string]any) {
	for name, v := range object {
		fields[prefix+name] = v
		if inner, ok := v.(map[string]any); ok {
			flatten(fields, prefix+name+".", inner)
		}
	}
}
