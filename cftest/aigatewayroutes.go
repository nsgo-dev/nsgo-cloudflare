package cftest

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// routeElement is a part of what a dynamic route does.
func routeElement(id, kind string, properties map[string]any, outputs ...string) map[string]any {
	out := map[string]any{}
	for i := 0; i < len(outputs); i += 2 {
		out[outputs[i]] = map[string]any{"elementId": outputs[i+1]}
	}
	e := map[string]any{"id": id, "type": kind, "outputs": out}
	if properties != nil {
		e["properties"] = properties
	}
	return e
}

func routeModel(id, provider, model string, timeout, retries int, fallback string) map[string]any {
	return routeElement(id, "model", map[string]any{"provider": provider, "model": model, "timeout": timeout, "retries": retries}, "success", "end", "fallback", fallback)
}

// routeWorks reports whether elements are what the reference allows, and lead only to each other.
func routeWorks(elements []any) bool {
	ids := map[any]bool{}
	starts := 0
	for _, one := range elements {
		e, _ := one.(map[string]any)
		id, _ := e["id"].(string)
		if id == "" || ids[id] {
			return false
		}
		ids[id] = true
		if e["type"] == "start" {
			starts++
		}
	}
	for _, one := range elements {
		e := one.(map[string]any)
		outputs, ok := e["outputs"].(map[string]any)
		properties, _ := e["properties"].(map[string]any)
		exits, needs := []string(nil), []string(nil)
		switch e["type"] {
		case "start":
			exits = []string{"next"}
		case "conditional":
			exits, needs = []string{"true", "false"}, []string{"conditions"}
		case "rate":
			exits, needs = []string{"success", "fallback"}, []string{"key", "limit", "limitType", "window"}
		case "model":
			exits, needs = []string{"success", "fallback"}, []string{"provider", "model", "timeout", "retries"}
		case "percentage", "end":
		default:
			return false
		}
		for _, name := range exits {
			ok = ok && outputs[name] != nil
		}
		for _, name := range needs {
			ok = ok && properties[name] != nil
		}
		for _, to := range outputs {
			to, _ := to.(map[string]any)
			ok = ok && ids[to["elementId"]]
		}
		if !ok {
			return false
		}
	}
	return starts == 1
}

// aiGatewayRoutes answers for the dynamic routes of the gateways that exist.
func aiGatewayRoutes(s *Server, exists func(gateway string) bool) {
	type version struct {
		id, deployment string
		at             time.Time
		elements       []any
	}
	type dynamic struct {
		id, gateway, name string
		created, modified time.Time
		// The newest version is the last.
		versions []version
		live     int
	}
	start, end := routeElement("start", "start", nil, "next", "first"), routeElement("end", "end", nil)
	was := func(days int, elements ...any) version {
		return version{id: s.ID(), deployment: s.ID(), at: demoTime.AddDate(0, 0, -days), elements: append(append([]any{start}, elements...), end)}
	}
	mini := routeModel("first", "openai", "gpt-5-mini", 60_000, 1, "end")
	routes := []*dynamic{
		{id: s.ID(), gateway: "production", name: "support", created: demoTime.AddDate(0, 0, -40), modified: demoTime.AddDate(0, 0, -3), live: 2, versions: []version{
			was(40, mini),
			was(21, routeModel("first", "openai", "gpt-5-mini", 60_000, 1, "second"), routeModel("second", "anthropic", "claude-sonnet-4-5", 60_000, 1, "end")),
			was(3, routeModel("first", "openai", "gpt-5-mini", 30_000, 2, "second"), routeModel("second", "anthropic", "claude-sonnet-4-5", 60_000, 1, "third"), routeModel("third", "workers-ai", "@cf/meta/llama-3.3-70b-instruct-fp8-fast", 60_000, 0, "end")),
		}},
		{id: s.ID(), gateway: "production", name: "by-plan", created: demoTime.AddDate(0, 0, -12), modified: demoTime.AddDate(0, 0, -12), versions: []version{was(12,
			routeElement("first", "conditional", map[string]any{"conditions": map[string]any{"metadata.plan": map[string]any{"$eq": "paid"}}}, "true", "split", "false", "limit"),
			routeElement("split", "percentage", nil, "90%", "best", "10%", "trial"),
			routeModel("best", "anthropic", "claude-sonnet-4-5", 60_000, 1, "small"),
			routeModel("trial", "openai", "gpt-5", 60_000, 1, "best"),
			routeElement("limit", "rate", map[string]any{"key": "metadata.userId", "limit": 100, "limitType": "count", "window": 3600}, "success", "small", "fallback", "free"),
			routeModel("small", "openai", "gpt-5-mini", 30_000, 1, "free"),
			routeModel("free", "workers-ai", "@cf/meta/llama-3.3-70b-instruct-fp8-fast", 60_000, 0, "end"))}},
	}
	missing := Refuse(http.StatusNotFound, 7002, "Not Found")
	invalid := Refuse(http.StatusBadRequest, 7001, "Input validation error")
	write := func(d *dynamic, elements []any) map[string]any {
		return map[string]any{"id": d.id, "gateway_id": d.gateway, "account_tag": AccountID, "name": d.name, "elements": elements, "created_at": d.created, "modified_at": d.modified}
	}
	whole := func(d *dynamic) map[string]any {
		live := d.versions[d.live]
		all := write(d, live.elements)
		all["version"] = map[string]any{"version_id": live.id, "active": "true", "is_valid": true, "created_at": live.at}
		all["deployment"] = map[string]any{"deployment_id": live.deployment, "version_id": live.id, "created_at": live.at}
		return all
	}
	// These lists stand in the answer's data.
	list := func(r *Request, name string, items []map[string]any) Response {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		size, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		if size > 100 {
			return invalid
		}
		page, size = max(page, 1), max(size, 1)
		from := min((page-1)*size, len(items))
		return envelope(http.StatusOK, map[string]any{"data": map[string]any{name: items[from:min(from+size, len(items))], "page": page, "per_page": size, "total_count": len(items), "order_by": "created_at", "order_by_direction": "desc"}})
	}
	handle := func(pattern string, do func(r *Request, d *dynamic) Response) {
		method, path, _ := strings.Cut(pattern, " ")
		s.Handle(method+" /accounts/{account}/ai-gateway/gateways/{id}/routes"+path, func(r *Request) Response {
			i := slices.IndexFunc(routes, func(d *dynamic) bool { return d.gateway == r.PathValue("id") && d.id == r.PathValue("route") })
			switch {
			case !exists(r.PathValue("id")) || i < 0 && path != "":
				return missing
			case i < 0:
				return do(r, nil)
			}
			return do(r, routes[i])
		})
	}
	handle("GET ", func(r *Request, _ *dynamic) Response {
		items := []map[string]any{}
		for _, d := range routes {
			if d.gateway == r.PathValue("id") {
				items = append(items, whole(d))
			}
		}
		return list(r, "routes", items)
	})
	handle("POST ", func(r *Request, _ *dynamic) Response {
		var in struct {
			Name     string
			Elements []any
		}
		r.Decode(&in)
		if in.Name == "" || !routeWorks(in.Elements) {
			return invalid
		}
		now := time.Now().UTC()
		d := &dynamic{id: s.ID(), gateway: r.PathValue("id"), name: in.Name, created: now, modified: now, versions: []version{{s.ID(), s.ID(), now, in.Elements}}}
		routes = append(routes, d)
		return Result(whole(d))
	})
	handle("GET /{route}", func(_ *Request, d *dynamic) Response { return Result(whole(d)) })
	handle("PATCH /{route}", func(r *Request, d *dynamic) Response {
		var in struct{ Name string }
		r.Decode(&in)
		if in.Name == "" {
			return invalid
		}
		d.name, d.modified = in.Name, time.Now().UTC()
		return envelope(http.StatusOK, map[string]any{"route": whole(d)})
	})
	handle("DELETE /{route}", func(_ *Request, d *dynamic) Response {
		routes = slices.DeleteFunc(routes, func(o *dynamic) bool { return o == d })
		return Result(write(d, d.versions[d.live].elements))
	})
	handle("GET /{route}/versions", func(r *Request, d *dynamic) Response {
		items := []map[string]any{}
		for i, v := range slices.Backward(d.versions) {
			data, _ := json.Marshal(v.elements)
			items = append(items, map[string]any{"version_id": v.id, "active": strconv.FormatBool(i == d.live), "is_valid": true, "created_at": v.at, "data": string(data)})
		}
		return list(r, "versions", items)
	})
	handle("POST /{route}/versions", func(r *Request, d *dynamic) Response {
		var in struct{ Elements []any }
		r.Decode(&in)
		if !routeWorks(in.Elements) {
			return invalid
		}
		d.modified = time.Now().UTC()
		d.versions = append(d.versions, version{s.ID(), s.ID(), d.modified, in.Elements})
		return Result(write(d, in.Elements))
	})
	handle("GET /{route}/versions/{version}", func(r *Request, d *dynamic) Response {
		i := slices.IndexFunc(d.versions, func(v version) bool { return v.id == r.PathValue("version") })
		if i < 0 {
			return missing
		}
		v := d.versions[i]
		all := write(d, v.elements)
		all["version_id"], all["active"], all["is_valid"], all["created_at"] = v.id, strconv.FormatBool(i == d.live), true, v.at
		return Result(all)
	})
	handle("POST /{route}/deployments", func(r *Request, d *dynamic) Response {
		var in struct {
			Version string `json:"version_id"`
		}
		r.Decode(&in)
		i := slices.IndexFunc(d.versions, func(v version) bool { return v.id == in.Version })
		if i < 0 {
			return missing
		}
		d.live, d.versions[i].deployment = i, s.ID()
		return Result(whole(d))
	})
}

// providerSlug is what the reference says of a custom provider's slug.
var providerSlug = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// aiGatewayProviders answers for the providers the account made itself.
func aiGatewayProviders(s *Server) {
	made := []map[string]any{{"id": s.ID(), "account_id": AccountID, "account_tag": AccountID, "name": "Acme Models", "slug": "acme-models", "base_url": "https://models.example.com", "enable": true, "beta": false, "description": "", "link": "", "logo": "", "headers": map[string]any{"x-api-key": "demo-provider-key"}, "created_at": demoTime.AddDate(0, -1, 0), "modified_at": demoTime.AddDate(0, -1, 0)}}
	s.Handle("GET /accounts/{account}/ai-gateway/custom-providers", func(r *Request) Response { return Page(r, made) })
	s.Handle("POST /accounts/{account}/ai-gateway/custom-providers", func(r *Request) Response {
		p := map[string]any{"enable": false}
		r.Decode(&p)
		name, _ := p["name"].(string)
		slug, _ := p["slug"].(string)
		address, _ := p["base_url"].(string)
		switch {
		case name == "" || !providerSlug.MatchString(slug):
			return Refuse(http.StatusBadRequest, 7001, "Input validation error")
		case !strings.HasPrefix(address, "https://"):
			return Refuse(http.StatusBadRequest, 1002, "base_url must be a valid HTTPS URL starting with https://")
		case slices.ContainsFunc(made, func(o map[string]any) bool { return o["slug"] == slug }):
			return Refuse(http.StatusConflict, 1003, "A custom provider with this slug already exists")
		}
		p["id"], p["account_id"], p["created_at"], p["modified_at"] = s.ID(), AccountID, time.Now().UTC(), time.Now().UTC()
		made = append(made, p)
		return Result(p)
	})
	s.Handle("DELETE /accounts/{account}/ai-gateway/custom-providers/{provider}", func(r *Request) Response {
		i := slices.IndexFunc(made, func(p map[string]any) bool { return p["id"] == r.PathValue("provider") })
		if i < 0 {
			return Refuse(http.StatusNotFound, 1004, "Custom Provider not found")
		}
		gone := made[i]
		made = slices.Delete(made, i, i+1)
		return Result(gone)
	})
}
