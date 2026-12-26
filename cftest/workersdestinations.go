package cftest

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// destinationName is what the reference says of a destination's name.
var destinationName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*[a-z0-9]$`)

// workersDestinations answers for the OpenTelemetry destinations of the first account. The reference does not say how the headers' values are answered: here they are not.
func workersDestinations(s *Server) {
	destination := func(name, dataset, address string, headers map[string]any, scripts []string, complete, failed, message string) map[string]any {
		shown := map[string]any{}
		for k := range headers {
			shown[k] = nil
		}
		return map[string]any{"slug": name, "name": name, "enabled": true, "scripts": scripts, "configuration": map[string]any{"type": "logpush", "logpushDataset": dataset, "url": address, "headers": shown, "jobStatus": map[string]any{"last_complete": complete, "last_error": failed, "error_message": message}}}
	}
	at := func(age time.Duration) string { return demoTime.Add(-age).Format(time.RFC3339) }
	key := map[string]any{"Authorization": "Bearer demo"}
	list := []map[string]any{
		destination("grafana-logs", "opentelemetry-logs", "https://otlp-gateway.example.com/otlp/v1/logs", key, []string{"docs-search"}, at(3*time.Minute), "", ""),
		destination("honeycomb-traces", "opentelemetry-traces", "https://honeycomb.example.net/v1/traces", map[string]any{"x-honeycomb-team": "demo"}, []string{}, at(50*time.Hour), at(2*time.Hour), "The endpoint answered 401 Unauthorized."),
	}
	const path = " /accounts/{account}/workers/observability/destinations"
	find := func(r *Request) int {
		return slices.IndexFunc(list, func(d map[string]any) bool {
			return r.PathValue("account") == AccountID && d["slug"] == r.PathValue("slug")
		})
	}
	missing := Refuse(http.StatusNotFound, 10007, "Destination not found.")
	s.Handle("GET"+path, func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Result([]any{})
		}
		return Result(list)
	})
	s.Handle("GET"+path+"/{slug}", func(r *Request) Response {
		if i := find(r); i >= 0 {
			return Result(list[i])
		}
		return missing
	})
	type config struct {
		Type    string
		Dataset string `json:"logpushDataset"`
		URL     string `json:"url"`
		Headers map[string]any
		Replace bool `json:"replaceHeaders"`
	}
	s.Handle("POST"+path, func(r *Request) Response {
		var in struct {
			Name          string
			Enabled       *bool
			Configuration config
		}
		r.Decode(&in)
		c := in.Configuration
		switch {
		case !destinationName.MatchString(in.Name) || in.Enabled == nil || c.Type != "logpush" || c.Headers == nil || !slices.Contains([]string{"opentelemetry-traces", "opentelemetry-logs", "opentelemetry-metrics"}, c.Dataset):
			return Refuse(http.StatusBadRequest, 10021, "Input validation error")
		case !strings.HasPrefix(c.URL, "http"):
			return Refuse(http.StatusBadRequest, 10021, "The endpoint did not accept the test export.")
		case slices.ContainsFunc(list, func(d map[string]any) bool { return d["name"] == in.Name }):
			return Refuse(http.StatusBadRequest, 10021, "A destination with this name already exists.")
		}
		list = append(list, destination(in.Name, c.Dataset, c.URL, c.Headers, []string{}, "", "", ""))
		return Result(list[len(list)-1])
	})
	s.Handle("PATCH"+path+"/{slug}", func(r *Request) Response {
		i := find(r)
		if i < 0 {
			return missing
		}
		var in struct {
			Enabled       *bool
			Configuration *config
		}
		r.Decode(&in)
		if in.Enabled == nil || in.Configuration != nil && (in.Configuration.Headers == nil || in.Configuration.Type != "logpush") {
			return Refuse(http.StatusBadRequest, 10021, "Input validation error")
		}
		list[i]["enabled"] = *in.Enabled
		if c := in.Configuration; c != nil {
			now := list[i]["configuration"].(map[string]any)
			now["url"] = c.URL
			if c.Replace {
				now["headers"] = map[string]any{}
			}
			for k := range c.Headers {
				now["headers"].(map[string]any)[k] = nil
			}
		}
		return Result(list[i])
	})
	s.Handle("DELETE"+path+"/{slug}", func(r *Request) Response {
		i := find(r)
		if i < 0 {
			return missing
		}
		gone := list[i]
		list = slices.Delete(list, i, i+1)
		return Result(gone)
	})
}

// workersDispatch answers for the dispatch namespaces of the first account.
func workersDispatch(s *Server) {
	type namespace struct {
		fields  map[string]any
		scripts []map[string]any
	}
	made := func(name string, trusted bool, age time.Duration, scripts ...string) *namespace {
		n := &namespace{fields: map[string]any{"namespace_id": s.uuid(), "namespace_name": name, "trusted_workers": trusted, "created_on": demoTime.Add(-age).AddDate(0, -4, 0), "modified_on": demoTime.Add(-age), "created_by": "5f1c2d3e", "modified_by": "5f1c2d3e"}}
		for i, script := range scripts {
			at := demoTime.Add(-age - time.Duration(i)*31*time.Hour)
			n.scripts = append(n.scripts, map[string]any{"dispatch_namespace": name, "created_on": at.AddDate(0, -1, 0), "modified_on": at, "script": map[string]any{"id": script, "handlers": []string{"fetch"}, "created_on": at.AddDate(0, -1, 0), "modified_on": at}})
		}
		return n
	}
	list := []*namespace{made("customers", false, 5*time.Hour, "lee-bakery", "harbor-cycles", "north-studio"), made("staging", true, 30*24*time.Hour)}
	whole := func(n *namespace) map[string]any {
		n.fields["script_count"] = len(n.scripts)
		return n.fields
	}
	on := func(pattern string, h func(r *Request, n *namespace) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" /accounts/{account}/workers/dispatch/namespaces"+path, func(r *Request) Response {
			i := slices.IndexFunc(list, func(n *namespace) bool { return n.fields["namespace_name"] == r.PathValue("namespace") })
			switch {
			case path != "" && (i < 0 || r.PathValue("account") != AccountID):
				return Refuse(http.StatusNotFound, 100119, "dispatch namespace not found")
			case i < 0:
				return h(r, nil)
			}
			return h(r, list[i])
		})
	}
	on("GET ", func(r *Request, _ *namespace) Response {
		all := []map[string]any{}
		for _, n := range list {
			if r.PathValue("account") == AccountID {
				all = append(all, whole(n))
			}
		}
		return Result(all)
	})
	on("POST ", func(r *Request, _ *namespace) Response {
		var in struct {
			Name    string
			Trusted bool `json:"trusted_workers"`
		}
		r.Decode(&in)
		if in.Name == "" || slices.ContainsFunc(list, func(n *namespace) bool { return n.fields["namespace_name"] == in.Name }) {
			return Refuse(http.StatusBadRequest, 100120, "a dispatch namespace needs a name of its own")
		}
		n := made(in.Name, in.Trusted, 0)
		list = append(list, n)
		return Result(whole(n))
	})
	on("DELETE /{namespace}", func(_ *Request, n *namespace) Response {
		// That it has to be empty is in the documentation; the words are not.
		if len(n.scripts) > 0 {
			return Refuse(http.StatusBadRequest, 100121, "the dispatch namespace still has Workers")
		}
		list = slices.DeleteFunc(list, func(o *namespace) bool { return o == n })
		return Result(nil)
	})
	on("GET /{namespace}/scripts", func(_ *Request, n *namespace) Response { return Result(append([]map[string]any{}, n.scripts...)) })
	on("DELETE /{namespace}/scripts/{script}", func(r *Request, n *namespace) Response {
		i := slices.IndexFunc(n.scripts, func(m map[string]any) bool { return m["script"].(map[string]any)["id"] == r.PathValue("script") })
		if i < 0 {
			return Refuse(http.StatusNotFound, 10007, "This Worker does not exist on your account.")
		}
		n.scripts = slices.Delete(n.scripts, i, i+1)
		return Result(nil)
	})
}
