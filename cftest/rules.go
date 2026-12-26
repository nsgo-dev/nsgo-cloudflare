package cftest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, rulesData) }

// rulesData answers the rulesets of the phases that are not the firewall's, managed transforms, URL normalization and page rules. Only the first zone has rules, and no compression rules, whose phase answers 404 until the first one.
func rulesData(s *Server) {
	actions := map[string]string{"http_request_dynamic_redirect": "redirect", "http_request_transform": "rewrite", "http_request_late_transform": "rewrite", "http_response_headers_transform": "rewrite",
		"http_request_cache_settings": "set_cache_settings", "http_request_origin": "route", "http_config_settings": "set_config", "http_response_compression": "compress_response", "http_custom_errors": "serve_error"}
	type ruleset struct {
		id, phase string
		version   int
		rules     []map[string]any
	}
	sets := map[string][]*ruleset{}
	rule := func(fields map[string]any) map[string]any {
		r := map[string]any{"id": s.ID(), "version": "1", "last_updated": demoTime, "enabled": true}
		r["ref"] = r["id"]
		for k, v := range fields {
			r[k] = v
		}
		return r
	}
	demo := func(phase string, rules ...map[string]any) {
		set := &ruleset{id: s.ID(), phase: phase, version: 3}
		for _, fields := range rules {
			fields["action"] = actions[phase]
			set.rules = append(set.rules, rule(fields))
		}
		sets[ZoneID] = append(sets[ZoneID], set)
	}
	type m = map[string]any
	demo("http_request_dynamic_redirect",
		m{"description": "Old shop to the new one", "expression": `http.host eq "shop.example.com"`,
			"action_parameters": m{"from_value": m{"target_url": m{"expression": `concat("https://example.com/shop", http.request.uri.path)`}, "status_code": 301, "preserve_query_string": true}}},
		m{"description": "Careers moved", "expression": `http.request.uri.path eq "/jobs"`,
			"action_parameters": m{"from_value": m{"target_url": m{"value": "https://careers.example.com/"}, "status_code": 302}}},
		m{"description": "", "enabled": false, "expression": `http.request.full_uri wildcard "http://*.example.com/promo/*"`,
			"action_parameters": m{"from_value": m{"target_url": m{"value": "https://example.com/spring"}, "status_code": 307}}})
	demo("http_request_transform",
		m{"description": "API without a version", "expression": `starts_with(http.request.uri.path, "/api/") and not starts_with(http.request.uri.path, "/api/v")`,
			"action_parameters": m{"uri": m{"path": m{"expression": `regex_replace(http.request.uri.path, "^/api/", "/api/v2/")`}}}},
		m{"description": "Tracking out of the cache", "expression": `http.request.uri.query contains "utm_"`,
			"action_parameters": m{"uri": m{"path": m{"value": "/landing"}, "query": m{"value": ""}}}})
	demo("http_request_late_transform",
		m{"description": "Where the visitor is", "expression": "true",
			"action_parameters": m{"headers": m{"X-Visitor-Country": m{"operation": "set", "expression": "ip.src.country"}, "X-Edge": m{"operation": "set", "value": "acme"}, "X-Debug": m{"operation": "remove"}}}})
	demo("http_response_headers_transform",
		m{"description": "Framing and origin software", "expression": `http.host in {"example.com" "www.example.com"}`,
			"action_parameters": m{"headers": m{"Content-Security-Policy": m{"operation": "set", "value": "frame-ancestors 'self'"}, "Link": m{"operation": "add", "value": "</app.css>; rel=preload; as=style"}, "Server": m{"operation": "remove"}}}})
	demo("http_request_cache_settings",
		m{"description": "Assets for a month", "expression": `starts_with(http.request.uri.path, "/assets/")`,
			"action_parameters": m{"cache": true, "edge_ttl": m{"mode": "override_origin", "default": 2592000, "status_code_ttl": []m{{"status_code_range": m{"from": 500}, "value": -1}}}, "browser_ttl": m{"mode": "override_origin", "default": 86400},
				"cache_key": m{"ignore_query_strings_order": true, "custom_key": m{"query_string": m{"include": []string{"v"}}}}, "serve_stale": m{"disable_stale_while_updating": true}, "origin_range_requests": m{"mode": "on"}}},
		m{"description": "Accounts are never cached", "expression": `starts_with(http.request.uri.path, "/account") or http.cookie contains "session="`, "action_parameters": m{"cache": false}})
	demo("http_request_origin",
		m{"description": "Documentation host", "expression": `starts_with(http.request.uri.path, "/docs")`,
			"action_parameters": m{"host_header": "docs.example.net", "origin": m{"host": "docs-origin.example.com"}}},
		m{"description": "Staging port", "expression": `http.host eq "staging.example.com"`, "action_parameters": m{"origin": m{"port": 8443}}})
	demo("http_config_settings",
		m{"description": "Admin area", "expression": `starts_with(http.request.uri.path, "/admin")`, "action_parameters": m{"ssl": "strict", "rocket_loader": false, "disable_rum": true, "mirage": false}})

	// Its IDs are fixed, so that those of all other data stay as they were.
	sets[ZoneID] = append(sets[ZoneID], &ruleset{id: "c6f0a1b2d3e44f5a8b9c0d1e2f3a4b5c", phase: "http_custom_errors", version: 2, rules: []map[string]any{
		{"id": "d7a1b2c3e4f5406b9cad1e2f3a4b5c6d", "ref": "d7a1b2c3e4f5406b9cad1e2f3a4b5c6d", "version": "1", "last_updated": demoTime, "enabled": true, "description": "API errors", "action": "serve_error", "expression": `starts_with(http.request.uri.path, "/api/") and http.response.code ge 500`,
			"action_parameters": m{"content_type": "application/json", "content": "{\"error\": \"unavailable\", \"ray\": \"::RAY_ID::\"}", "status_code": 503, "headers": []any{m{"name": "X-Error-Source", "value": "edge"}}}},
		{"id": "e8b2c3d4f5a6417cadbe2f3a4b5c6d7e", "ref": "e8b2c3d4f5a6417cadbe2f3a4b5c6d7e", "version": "1", "last_updated": demoTime, "enabled": true, "description": "Lost pages", "action": "serve_error", "expression": "http.response.code eq 404",
			"action_parameters": m{"content_type": "text/html", "asset_name": "lost_page"}}}})

	answer := func(set *ruleset) Response {
		return Result(m{"id": set.id, "name": "default", "description": "", "kind": "zone", "phase": set.phase, "version": fmt.Sprint(set.version), "last_updated": demoTime, "rules": set.rules})
	}
	refuse := func(format string, args ...any) *Response {
		no := Refuse(http.StatusBadRequest, 20127, fmt.Sprintf(format, args...))
		return &no
	}
	// check refuses what Cloudflare would, as far as its documentation says.
	check := func(phase string, r map[string]any) *Response {
		expression, _ := r["expression"].(string)
		if strings.TrimSpace(expression) == "" || strings.Count(expression, `"`)%2 != 0 || strings.Count(expression, "(") != strings.Count(expression, ")") {
			return refuse("'%s' is not a valid value for expression because the expression is invalid: Filter parsing error", expression)
		}
		if r["action"] != actions[phase] {
			return refuse("'%v' is not a valid value for action because it is not supported in the phase %s", r["action"], phase)
		}
		var p struct {
			From *struct {
				Target map[string]string `json:"target_url"`
				Status int               `json:"status_code"`
			} `json:"from_value"`
			URI map[string]map[string]string `json:"uri"`
			// Headers are an object where a rule changes them, and a list in a custom error.
			Headers json.RawMessage `json:"headers"`
			Origin  struct {
				Port *int `json:"port"`
			} `json:"origin"`
			Algorithms []map[string]string `json:"algorithms"`
			Content    string              `json:"content"`
			Asset      string              `json:"asset_name"`
			Type       string              `json:"content_type"`
			Status     *int                `json:"status_code"`
			Edge       struct {
				Mode  string `json:"mode"`
				Codes []struct {
					Code  *int `json:"status_code"`
					Range *struct {
						From, To int
					} `json:"status_code_range"`
				} `json:"status_code_ttl"`
			} `json:"edge_ttl"`
			Key struct {
				Custom struct {
					Query map[string]any `json:"query_string"`
				} `json:"custom_key"`
			} `json:"cache_key"`
		}
		params, _ := r["action_parameters"].(map[string]any)
		raw, _ := json.Marshal(params)
		if err := json.Unmarshal(raw, &p); err != nil {
			return refuse("invalid JSON: %v", err)
		}
		switch phase {
		case "http_request_dynamic_redirect":
			if p.From == nil || p.From.Target["value"] == "" && p.From.Target["expression"] == "" {
				return refuse("'' is not a valid value for target_url because it must not be empty")
			}
			if !slices.Contains([]int{0, 301, 302, 303, 307, 308}, p.From.Status) {
				return refuse("'%d' is not a valid value for status_code", p.From.Status)
			}
		case "http_request_transform":
			if len(p.URI) == 0 {
				return refuse("the action 'rewrite' needs a path or a query to rewrite")
			}
		case "http_request_late_transform", "http_response_headers_transform":
			var headers map[string]map[string]string
			_ = json.Unmarshal(p.Headers, &headers)
			if len(headers) == 0 {
				return refuse("the action 'rewrite' needs headers to modify")
			}
			for name, h := range headers {
				if low := strings.ToLower(name); strings.HasPrefix(low, "cf-") && low != "cf-connecting-ip" || strings.HasPrefix(low, "x-cf-") {
					return refuse("'%s' is not a valid value for operation because it cannot be used on header '%s'", h["operation"], name)
				}
			}
		case "http_request_origin":
			if p.Origin.Port != nil && (*p.Origin.Port < 1 || *p.Origin.Port > 65535) {
				return refuse("'%d' is not a valid value for port", *p.Origin.Port)
			}
		case "http_request_cache_settings":
			if params["edge_ttl"] != nil && !slices.Contains([]string{"respect_origin", "override_origin", "bypass_by_default"}, p.Edge.Mode) {
				return refuse("'%s' is not a valid value for mode", p.Edge.Mode)
			}
			for _, c := range p.Edge.Codes {
				from, to := 100, 999
				if c.Code != nil {
					from, to = *c.Code, *c.Code
				} else if c.Range != nil {
					from, to = cmp.Or(c.Range.From, from), cmp.Or(c.Range.To, to)
				}
				if from < 100 || to > 999 || from > to {
					return refuse("'%d-%d' is not a valid value for status_code_range", from, to)
				}
			}
			if len(p.Key.Custom.Query) > 1 {
				return refuse("include and exclude cannot both be set for query_string")
			}
		case "http_custom_errors":
			switch {
			case (p.Content == "") == (p.Asset == ""):
				return refuse("the action 'serve_error' needs either content or asset_name")
			case len(p.Content) > 10<<10:
				return refuse("content must not be larger than 10 KB")
			case (p.Asset == "" || p.Type != "") && !slices.Contains([]string{"text/html", "text/plain", "application/json", "text/xml"}, p.Type):
				return refuse("'%s' is not a valid value for content_type", p.Type)
			case p.Status != nil && (*p.Status < 400 || *p.Status > 999):
				return refuse("'%d' is not a valid value for status_code", *p.Status)
			}
		case "http_response_compression":
			if len(p.Algorithms) == 0 {
				return refuse("algorithms must contain at least one item")
			}
		}
		if params["cache"] == false && slices.ContainsFunc(slices.Collect(maps.Keys(params)), func(name string) bool { return name != "cache" && name != "browser_ttl" }) {
			no := Refuse(http.StatusBadRequest, 20183, "bypass cache can only be set with BrowserTTL for the set_cache_settings action")
			return &no
		}
		if len(params) == 0 {
			return refuse("the action '%v' needs parameters", r["action"])
		}
		return nil
	}
	// room refuses more custom error rules than the plan has.
	room := func(zone, phase string, rules int) *Response {
		if most, limited := map[string]int{"free": 0, "pro": 25, "business": 50}[s.plan(zone)]; phase == "http_custom_errors" && limited && rules > most {
			no := Refuse(http.StatusBadRequest, 50001, fmt.Sprintf("exceeded the maximum number of rules in the phase %s: %d out of %d", phase, rules, most))
			return &no
		}
		return nil
	}
	// The firewall's phases are at the same addresses: what is not in the rulesets here goes on to what answered before.
	chain := func(pattern string, h func(r *Request) (Response, bool)) {
		before := s.override[wildcards.ReplaceAllString(pattern, "{$2}")].h
		s.Handle(pattern, func(r *Request) Response {
			if resp, ok := h(r); ok || before == nil {
				return resp
			}
			return before(r)
		})
	}
	chain("GET /zones/{zone}/rulesets/phases/{phase}/entrypoint", func(r *Request) (Response, bool) {
		phase := r.PathValue("phase")
		for _, set := range sets[r.PathValue("zone")] {
			if set.phase == phase {
				return answer(set), true
			}
		}
		_, mine := actions[phase]
		return Refuse(http.StatusNotFound, 10003, fmt.Sprintf("could not find entrypoint ruleset in the %q phase at the zone level", phase)), mine
	})
	chain("POST /zones/{zone}/rulesets", func(r *Request) (Response, bool) {
		var in struct {
			Kind, Phase string
			Rules       []map[string]any
		}
		r.Decode(&in)
		if actions[in.Phase] == "" {
			return Response{}, false
		}
		zone := r.PathValue("zone")
		if slices.ContainsFunc(sets[zone], func(set *ruleset) bool { return set.phase == in.Phase }) {
			return Refuse(http.StatusBadRequest, 20217, fmt.Sprintf("'zone' is not a valid value for kind because exceeded maximum number of zone rulesets for phase %s", in.Phase)), true
		}
		if no := room(zone, in.Phase, len(in.Rules)); no != nil {
			return *no, true
		}
		set := &ruleset{id: s.ID(), phase: in.Phase, version: 1}
		for _, fields := range in.Rules {
			if no := check(in.Phase, fields); no != nil {
				return *no, true
			}
			set.rules = append(set.rules, rule(fields))
		}
		sets[zone] = append(sets[zone], set)
		return answer(set), true
	})
	// on answers with what do returns for the ruleset the path names, and the place of its rule.
	on := func(pattern string, do func(r *Request, set *ruleset, i int) Response) {
		chain(pattern, func(r *Request) (Response, bool) {
			for _, set := range sets[r.PathValue("zone")] {
				if set.id != r.PathValue("ruleset") {
					continue
				}
				i := slices.IndexFunc(set.rules, func(m map[string]any) bool { return m["id"] == r.PathValue("rule") })
				if i < 0 && r.PathValue("rule") != "" {
					return Refuse(http.StatusNotFound, 10007, "could not find rule in the ruleset"), true
				}
				return do(r, set, i), true
			}
			return Refuse(http.StatusNotFound, 10001, "could not find ruleset"), false
		})
	}
	on("POST /zones/{zone}/rulesets/{ruleset}/rules", func(r *Request, set *ruleset, _ int) Response {
		fields := map[string]any{}
		r.Decode(&fields)
		if no := cmp.Or(check(set.phase, fields), room(r.PathValue("zone"), set.phase, len(set.rules)+1)); no != nil {
			return *no
		}
		set.rules = append(set.rules, rule(fields))
		set.version++
		return answer(set)
	})
	on("PATCH /zones/{zone}/rulesets/{ruleset}/rules/{rule}", func(r *Request, set *ruleset, i int) Response {
		fields := map[string]any{}
		r.Decode(&fields)
		position, moves := fields["position"].(map[string]any)
		delete(fields, "position")
		if len(fields) > 0 {
			if no := check(set.phase, fields); no != nil {
				return *no
			}
			// A definition replaces the whole rule: what it leaves out is gone.
			fields["id"], fields["last_updated"] = set.rules[i]["id"], time.Now().UTC()
			set.rules[i] = rule(fields)
		}
		if moves {
			moved := set.rules[i]
			rest := slices.Delete(slices.Clone(set.rules), i, i+1)
			to := len(rest)
			if id, ok := position["before"]; ok {
				to = max(slices.IndexFunc(rest, func(m map[string]any) bool { return m["id"] == id }), 0)
			}
			set.rules = slices.Insert(rest, to, moved)
		}
		set.version++
		return answer(set)
	})
	on("DELETE /zones/{zone}/rulesets/{ruleset}/rules/{rule}", func(_ *Request, set *ruleset, i int) Response {
		set.rules = slices.Delete(set.rules, i, i+1)
		set.version++
		return answer(set)
	})

	s.Handle("POST /accounts/{account}/request-tracer/trace", func(r *Request) Response {
		var in struct{ URL, Method string }
		r.Decode(&in)
		u, err := url.Parse(in.URL)
		if err != nil || in.Method == "" || u.Host != "example.com" && !strings.HasSuffix(u.Host, ".example.com") {
			return Refuse(http.StatusBadRequest, 1010, "The zone of the requested URL does not belong to the account.")
		}
		step := func(r m) m {
			expression := r["expression"].(string)
			return m{"type": "rule", "step_name": r["id"], "description": r["description"], "action": r["action"], "expression": expression, "action_parameters": r["action_parameters"], "matched": traced(expression, u)}
		}
		steps := []m{}
		group := func(phase string, rules []m) {
			under, matched := []m{}, false
			for _, r := range rules {
				if on, _ := r["enabled"].(bool); on {
					under = append(under, step(r))
					matched = matched || under[len(under)-1]["matched"].(bool)
				}
			}
			steps = append(steps, m{"type": "ruleset", "step_name": phase, "name": "default", "kind": "zone", "matched": matched, "trace": under})
		}
		for _, set := range sets[ZoneID] {
			group(set.phase, set.rules)
			if set.phase == "http_request_transform" {
				group("http_request_firewall_custom", []m{{"id": "f1c2d3e4a5b6475891a2b3c4d5e6f708", "description": "Logins from abroad", "action": "managed_challenge", "enabled": true, "expression": `starts_with(http.request.uri.path, "/login")`}})
			}
		}
		return Result(m{"status_code": 200, "trace": steps})
	})

	type transform struct {
		id        string
		response  bool
		conflicts []string
	}
	transforms := []transform{{id: "add_client_certificate_headers"}, {id: "add_visitor_location_headers"}, {id: "add_true_client_ip_headers", conflicts: []string{"remove_visitor_ip_headers"}}, {id: "remove_visitor_ip_headers", conflicts: []string{"add_true_client_ip_headers"}},
		{id: "add_waf_credential_check_status_header"}, {id: "remove_x-powered-by_header", response: true}, {id: "add_security_headers", response: true}}
	enabled := map[string]bool{ZoneID + "add_visitor_location_headers": true, ZoneID + "add_true_client_ip_headers": true, ZoneID + "remove_x-powered-by_header": true}
	blocked := func(zone string, t transform) bool {
		return slices.ContainsFunc(t.conflicts, func(id string) bool { return enabled[zone+id] })
	}
	managed := func(zone string) Response {
		lists := map[bool][]any{false: {}, true: {}}
		for _, t := range transforms {
			item := m{"id": t.id, "enabled": enabled[zone+t.id], "has_conflict": blocked(zone, t)}
			if len(t.conflicts) > 0 {
				item["conflicts_with"] = t.conflicts
			}
			lists[t.response] = append(lists[t.response], item)
		}
		return Result(m{"managed_request_headers": lists[false], "managed_response_headers": lists[true]})
	}
	s.Handle("GET /zones/{zone}/managed_headers", func(r *Request) Response { return managed(r.PathValue("zone")) })
	s.Handle("PATCH /zones/{zone}/managed_headers", func(r *Request) Response {
		type change struct {
			ID      string
			Enabled bool
		}
		var in struct {
			Request  []change `json:"managed_request_headers"`
			Response []change `json:"managed_response_headers"`
		}
		r.Decode(&in)
		zone := r.PathValue("zone")
		for response, list := range map[bool][]change{false: in.Request, true: in.Response} {
			for _, c := range list {
				i := slices.IndexFunc(transforms, func(t transform) bool { return t.id == c.ID && t.response == response })
				if i < 0 {
					return Refuse(http.StatusBadRequest, 20127, fmt.Sprintf("'%s' is not a valid value for id", c.ID))
				}
				if c.Enabled && blocked(zone, transforms[i]) {
					return Refuse(http.StatusBadRequest, 20127, fmt.Sprintf("'%s' cannot be enabled because it conflicts with an enabled managed transform", c.ID))
				}
				enabled[zone+c.ID] = c.Enabled
			}
		}
		return managed(zone)
	})

	urls := map[string]m{ZoneID: {"type": "cloudflare", "scope": "incoming"}}
	s.Handle("GET /zones/{zone}/url_normalization", func(r *Request) Response {
		if n, ok := urls[r.PathValue("zone")]; ok {
			return Result(n)
		}
		return Result(m{"type": "rfc3986", "scope": "incoming"})
	})
	s.Handle("PUT /zones/{zone}/url_normalization", func(r *Request) Response {
		var in struct{ Type, Scope string }
		r.Decode(&in)
		if in.Type != "cloudflare" && in.Type != "rfc3986" || !slices.Contains([]string{"none", "incoming", "both"}, in.Scope) {
			return Refuse(http.StatusBadRequest, 20127, "invalid URL normalization")
		}
		urls[r.PathValue("zone")] = m{"type": in.Type, "scope": in.Scope}
		return Result(urls[r.PathValue("zone")])
	})

	pageRule := func(priority int, status, target string, actions ...m) m {
		return m{"id": s.ID(), "targets": []m{{"target": "url", "constraint": m{"operator": "matches", "value": target}}}, "actions": actions, "priority": priority, "status": status,
			"created_on": demoTime.Add(-900 * 24 * time.Hour), "modified_on": demoTime.Add(-500 * 24 * time.Hour)}
	}
	pages := map[string][]m{ZoneID: {
		pageRule(3, "active", "*example.com/images/*", m{"id": "cache_level", "value": "cache_everything"}, m{"id": "edge_cache_ttl", "value": 7200}),
		pageRule(2, "active", "http://example.com/blog/*", m{"id": "forwarding_url", "value": m{"url": "https://blog.example.com/$1", "status_code": 301}}),
		pageRule(1, "disabled", "example.com/checkout*", m{"id": "disable_performance"}),
	}}
	s.Handle("GET /zones/{zone}/pagerules", func(r *Request) Response {
		status := cmp.Or(r.URL.Query().Get("status"), "disabled")
		return Result(slices.DeleteFunc(append([]m{}, pages[r.PathValue("zone")]...), func(p m) bool { return p["status"] != status }))
	})
	s.Handle("PATCH /zones/{zone}/pagerules/{rule}", func(r *Request) Response {
		zone, id := r.PathValue("zone"), r.PathValue("rule")
		i := slices.IndexFunc(pages[zone], func(p m) bool { return p["id"] == id })
		if i < 0 {
			return Refuse(http.StatusBadRequest, 1002, "Invalid Page Rule identifier")
		}
		var in struct {
			Status   *string
			Priority *int
		}
		r.Decode(&in)
		rule := maps.Clone(pages[zone][i])
		if in.Status != nil {
			rule["status"] = *in.Status
		}
		if in.Priority != nil {
			rule["priority"] = *in.Priority
		}
		pages[zone][i] = rule
		return Result(rule)
	})
	s.Handle("DELETE /zones/{zone}/pagerules/{rule}", func(r *Request) Response {
		zone, id := r.PathValue("zone"), r.PathValue("rule")
		i := slices.IndexFunc(pages[zone], func(p m) bool { return p["id"] == id })
		if i < 0 {
			return Refuse(http.StatusBadRequest, 1002, "Invalid Page Rule identifier")
		}
		pages[zone] = slices.Delete(pages[zone], i, i+1)
		return Result(m{"id": id})
	})
}

// traced reports whether a request of u meets an expression of the demo, as far as a trace of it needs: those that ask for the host or the path alone.
func traced(expression string, u *url.URL) bool {
	if expression == "true" {
		return true
	}
	if strings.Contains(expression, "http.response.code") {
		return false
	}
	for before, ok := range map[string]func(want string) bool{
		`http.host eq "`:                          func(want string) bool { return u.Host == want },
		`http.request.uri.path eq "`:              func(want string) bool { return u.Path == want },
		`starts_with(http.request.uri.path, "`:    func(want string) bool { return strings.HasPrefix(u.Path, want) },
		`http.host in {"example.com" "www.exampl`: func(string) bool { return u.Host == "example.com" || u.Host == "www.example.com" },
	} {
		if rest, found := strings.CutPrefix(expression, before); found {
			want, _, _ := strings.Cut(rest, `"`)
			return ok(want)
		}
	}
	return false
}
