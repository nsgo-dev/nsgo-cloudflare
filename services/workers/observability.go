package workers

import (
	"context"
	"encoding/json"
	"net/http"
)

// Observability is what Cloudflare records of a script's runs.
type Observability struct {
	// Logs are the console lines and exceptions, which the live log shows whether or not they are recorded.
	Logs Recording
	// Invocations adds a line for each run to the logs: the request or trigger, and how it ended.
	Invocations bool
	// Traces are the timed steps of a run, such as its calls to a database.
	Traces Recording
}

// Recording is one kind of a script's telemetry.
type Recording struct {
	Enabled bool
	// Rate is the share of the runs that is recorded, from 0 to 1 for all.
	Rate float64
	// Stored keeps it in Cloudflare's own store, for seven days. Otherwise it only goes to Destinations.
	Stored bool
	// Destinations are the names of the account's OpenTelemetry exports it is sent to.
	Destinations []string
}

// observing is the API's form of Observability, where what is left out has a default.
type observing struct {
	// Enabled and Rate are short for those of the logs.
	Enabled bool     `json:"enabled"`
	Rate    *float64 `json:"head_sampling_rate"`
	Logs    struct {
		recording
		Invocations *bool `json:"invocation_logs"`
	} `json:"logs"`
	Traces recording `json:"traces"`
}

type recording struct {
	Enabled      *bool    `json:"enabled"`
	Rate         *float64 `json:"head_sampling_rate"`
	Persist      *bool    `json:"persist"`
	Destinations []string `json:"destinations"`
}

func (r recording) read(enabled bool, rate *float64) Recording {
	all := 1.0
	return Recording{Enabled: or(r.Enabled, enabled), Rate: or(r.Rate, or(rate, all)), Stored: or(r.Persist, true), Destinations: r.Destinations}
}

func or[T any](v *T, otherwise T) T {
	if v == nil {
		return otherwise
	}
	return *v
}

// observed is a script's observability as the API has it, nil for a script it was never set for.
func (c *Client) observed(ctx context.Context, accountID, script string) (Observability, map[string]any, error) {
	var got struct {
		Observability json.RawMessage `json:"observability"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, scriptPath(accountID, script, "script-settings"), nil, nil, &got); err != nil {
		return Observability{}, nil, err
	}
	var in observing
	var raw map[string]any
	if len(got.Observability) > 0 {
		if err := json.Unmarshal(got.Observability, &in); err != nil {
			return Observability{}, nil, err
		}
		if err := json.Unmarshal(got.Observability, &raw); err != nil {
			return Observability{}, nil, err
		}
	}
	return Observability{Logs: in.Logs.read(in.Enabled, in.Rate), Invocations: or(in.Logs.Invocations, true), Traces: in.Traces.read(false, nil)}, raw, nil
}

// Observability returns what is recorded of the script's runs.
func (c *Client) Observability(ctx context.Context, accountID, script string) (Observability, error) {
	o, _, err := c.observed(ctx, accountID, script)
	return o, err
}

// SetObservability has change edit what is recorded of the script's runs, and returns it after that. It makes no new version of the script and takes effect at once. Where the recordings are stored and sent to stays as it is, whatever change does to it, as does what this package does not know of.
func (c *Client) SetObservability(ctx context.Context, accountID, script string, change func(*Observability)) (Observability, error) {
	was, raw, err := c.observed(ctx, accountID, script)
	if err != nil {
		return Observability{}, err
	}
	now := was
	change(&now)
	for _, of := range [][2]*Recording{{&now.Logs, &was.Logs}, {&now.Traces, &was.Traces}} {
		of[0].Stored, of[0].Destinations = of[1].Stored, of[1].Destinations
	}
	// Cloudflare does not say whether it merges what a change leaves out of the object, so all of it goes back.
	out := without(raw)
	logs, traces := part(out, "logs"), part(out, "traces")
	logs["enabled"], logs["head_sampling_rate"], logs["invocation_logs"] = now.Logs.Enabled, now.Logs.Rate, now.Invocations
	traces["enabled"], traces["head_sampling_rate"] = now.Traces.Enabled, now.Traces.Rate
	// Its own switch goes for the logs, but Cloudflare's reference also calls it that of the whole: on with any part of it is right both ways, as the logs say for themselves whether they are.
	on := false
	for _, v := range out {
		p, _ := v.(map[string]any)
		on = on || p["enabled"] == true
	}
	out["enabled"] = on
	// Its own rate is another name for the logs', and that of a part without one, such as Agents, so nothing else moves it.
	if now.Logs.Rate != was.Logs.Rate {
		out["head_sampling_rate"] = now.Logs.Rate
	}
	if err := c.session.JSON(ctx, http.MethodPatch, scriptPath(accountID, script, "script-settings"), nil, map[string]any{"observability": out}, nil); err != nil {
		return Observability{}, err
	}
	return now, nil
}

// without is a copy of o without the nulls the API answers with for what is not set.
func without(o map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range o {
		if inner, ok := v.(map[string]any); ok {
			v = without(inner)
		}
		if v != nil {
			out[k] = v
		}
	}
	return out
}

// part is the object under key, made when there is none.
func part(o map[string]any, key string) map[string]any {
	p, ok := o[key].(map[string]any)
	if !ok {
		p = map[string]any{}
		o[key] = p
	}
	return p
}
