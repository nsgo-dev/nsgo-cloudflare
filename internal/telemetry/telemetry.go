// Package telemetry asks Workers Observability for the events it stores, of Workers and of the other products that log there.
package telemetry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Retention is how long Cloudflare keeps events, and the longest stretch a query may cover.
const Retention = 7 * 24 * time.Hour

// MaxPage is how many events Cloudflare returns at most to a request.
const MaxPage = 2000

// Query says which events are meant. All of what it names must hold.
type Query struct {
	// Dataset is the product's name there, such as "cloudflare-workers".
	Dataset string
	// From and To bound the events' time, Retention apart at most.
	From, To time.Time
	// Search is text somewhere in the event, whatever its case.
	Search  string
	Filters []Filter
}

// Filter compares a field of the events.
type Filter struct {
	Key, Operation string
	// Value is a string, a number or a bool, as the field is, or nil for an operation that takes none.
	Value any
}

// Key is a field events have.
type Key struct {
	Name string
	// Type is "string", "number" or "boolean".
	Type     string
	LastSeen time.Time
}

// Events returns the events q asks for as Cloudflare has them, the newest first: at most limit of them, that follow the one with the ID after, or the first for none.
func Events(ctx context.Context, s *session.Session, accountID string, q Query, limit int, after string) ([]json.RawMessage, error) {
	in := run{QueryID: "stored-logs", View: "events", Limit: limit, Offset: after, Dry: true, Timeframe: q.timeframe(), Parameters: parameters{Datasets: []string{q.Dataset}, Filters: q.filters(), Needle: q.needle()}}
	if after != "" {
		in.Direction = "next"
	}
	var got struct {
		Events struct{ Events []json.RawMessage }
	}
	if err := s.JSON(ctx, http.MethodPost, path(accountID, "query"), nil, in, &got); err != nil {
		return nil, err
	}
	return got.Events.Events, nil
}

// Keys returns the fields of the events q asks for, at most limit of them.
func Keys(ctx context.Context, s *session.Session, accountID string, q Query, limit int) ([]Key, error) {
	when := q.timeframe()
	in := struct {
		Datasets []string `json:"datasets"`
		Filters  []filter `json:"filters"`
		Needle   *needle  `json:"needle,omitempty"`
		From     int64    `json:"from"`
		To       int64    `json:"to"`
		Limit    int      `json:"limit"`
	}{[]string{q.Dataset}, q.filters(), q.needle(), when.From, when.To, limit}
	var got []struct {
		Key, Type  string
		LastSeenAt float64
	}
	if err := s.JSON(ctx, http.MethodPost, path(accountID, "keys"), nil, in, &got); err != nil {
		return nil, err
	}
	keys := make([]Key, len(got))
	for i, k := range got {
		keys[i] = Key{Name: k.Key, Type: k.Type, LastSeen: time.UnixMilli(int64(k.LastSeenAt))}
	}
	return keys, nil
}

// Values returns the values key has in the events q asks for, at most limit of them: strings, float64s or bools, as the key's Type says.
func Values(ctx context.Context, s *session.Session, accountID string, q Query, key Key, limit int) ([]any, error) {
	in := struct {
		Datasets  []string  `json:"datasets"`
		Key       string    `json:"key"`
		Type      string    `json:"type"`
		Filters   []filter  `json:"filters"`
		Needle    *needle   `json:"needle,omitempty"`
		Timeframe timeframe `json:"timeframe"`
		Limit     int       `json:"limit"`
	}{[]string{q.Dataset}, key.Name, key.Type, q.filters(), q.needle(), q.timeframe(), limit}
	var got []struct{ Value any }
	if err := s.JSON(ctx, http.MethodPost, path(accountID, "values"), nil, in, &got); err != nil {
		return nil, err
	}
	values := make([]any, len(got))
	for i, v := range got {
		values[i] = v.Value
	}
	return values, nil
}

// The SDK has a union of types for the filters of each of the three requests, and its events drop the fields it does not know, so these are the package's own.

type run struct {
	// QueryID names the query, which matters only for one that is saved.
	QueryID string `json:"queryId"`
	View    string `json:"view"`
	Limit   int    `json:"limit"`
	// Offset is the ID of the event before the page's first.
	Offset    string `json:"offset,omitempty"`
	Direction string `json:"offsetDirection,omitempty"`
	// Dry keeps Cloudflare from storing the answer for a later look.
	Dry        bool       `json:"dry"`
	Timeframe  timeframe  `json:"timeframe"`
	Parameters parameters `json:"parameters"`
}

type timeframe struct {
	From int64 `json:"from"`
	To   int64 `json:"to"`
}

type parameters struct {
	Datasets []string `json:"datasets"`
	Filters  []filter `json:"filters"`
	Needle   *needle  `json:"needle,omitempty"`
}

type filter struct {
	Key       string `json:"key"`
	Operation string `json:"operation"`
	Type      string `json:"type"`
	Value     any    `json:"value,omitempty"`
}

type needle struct {
	Value string `json:"value"`
	Regex bool   `json:"isRegex"`
	Case  bool   `json:"matchCase"`
}

func path(accountID, what string) string {
	return "accounts/" + url.PathEscape(accountID) + "/workers/observability/telemetry/" + what
}

func (q Query) timeframe() timeframe { return timeframe{q.From.UnixMilli(), q.To.UnixMilli()} }

func (q Query) needle() *needle {
	if q.Search == "" {
		return nil
	}
	return &needle{Value: q.Search}
}

func (q Query) filters() []filter {
	out := make([]filter, 0, len(q.Filters))
	for _, f := range q.Filters {
		typ := "number"
		switch f.Value.(type) {
		case string, nil:
			typ = "string"
		case bool:
			typ = "boolean"
		}
		out = append(out, filter{f.Key, f.Operation, typ, f.Value})
	}
	return out
}
