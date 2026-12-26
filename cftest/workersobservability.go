package cftest

import "net/http"

// workersOn answers a path under a script of the first account.
type workersOn func(pattern string, h func(r *Request, d *workersDemo) Response)

// workersObserved is what the demo's scripts record: all of acme-api's runs, a tenth of auth's, those of docs-search for another service alone, and nothing of the older ones, which were never asked.
func workersObserved(d *workersDemo) {
	recorded := func(rate float64) map[string]any {
		return map[string]any{"enabled": true, "head_sampling_rate": rate, "persist": true, "destinations": []any{}}
	}
	logs := func(rate float64) map[string]any {
		o := recorded(rate)
		o["invocation_logs"] = true
		return o
	}
	off := map[string]any{"enabled": false, "head_sampling_rate": nil, "persist": true, "destinations": []any{}, "propagation_policy": nil}
	switch d.fields["id"] {
	case "acme-api":
		d.observability = map[string]any{"enabled": true, "head_sampling_rate": 1.0, "redact_query_string": false, "logs": logs(1), "traces": off}
	case "auth":
		d.observability = map[string]any{"enabled": true, "head_sampling_rate": .1, "redact_query_string": true, "logs": logs(.1), "traces": recorded(.05), "issues": map[string]any{"enabled": true}}
	case "docs-search":
		o := logs(1)
		o["persist"], o["destinations"] = false, []any{"grafana-logs"}
		d.observability = map[string]any{"enabled": true, "head_sampling_rate": 1.0, "logs": o, "traces": off}
	}
}

// workersSettings answers the settings that change without a new version.
func workersSettings(on workersOn) {
	settings := func(d *workersDemo) Response {
		answer := map[string]any{"logpush": d.fields["logpush"], "observability": nil, "tags": []string{}, "tail_consumers": append([]any{}, d.tails...)}
		if d.observability != nil {
			answer["observability"] = d.observability
		}
		return Result(answer)
	}
	on("GET /script-settings", func(_ *Request, d *workersDemo) Response { return settings(d) })
	on("PATCH /script-settings", func(r *Request, d *workersDemo) Response {
		var in struct {
			Observability map[string]any
			Logpush       *bool
			Tails         *[]any `json:"tail_consumers"`
		}
		r.Decode(&in)
		if in.Logpush != nil {
			d.fields["logpush"] = *in.Logpush
		}
		if in.Tails != nil {
			for _, one := range *in.Tails {
				if t, _ := one.(map[string]any); t["service"] == nil || t["service"] == "" {
					return Refuse(http.StatusBadRequest, 10021, "tail_consumers: a required field is missing.")
				}
			}
			d.tails = *in.Tails
		}
		if in.Observability == nil {
			return settings(d)
		}
		// What is required, and the range of a rate, are of the API's reference; its words for them are not.
		logs, _ := in.Observability["logs"].(map[string]any)
		traces, _ := in.Observability["traces"].(map[string]any)
		_, set := in.Observability["enabled"].(bool)
		if logs != nil {
			_, on := logs["enabled"].(bool)
			_, lines := logs["invocation_logs"].(bool)
			set = set && on && lines
		}
		if !set {
			return Refuse(http.StatusBadRequest, 10021, "observability: a required field is missing.")
		}
		for _, o := range []map[string]any{in.Observability, logs, traces} {
			if rate, ok := o["head_sampling_rate"].(float64); ok && (rate < 0 || rate > 1) {
				return Refuse(http.StatusBadRequest, 10021, "observability: head_sampling_rate must be from 0 to 1.")
			}
		}
		d.observability = in.Observability
		return settings(d)
	})
}
