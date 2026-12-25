package cftest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, firewallData) }

// firewallData answers the zone's rulesets, IP access rules and security events. Only the first zone has any.
func firewallData(s *Server) {
	type ruleset struct {
		id, phase string
		rules     []map[string]any
	}
	sets := map[string][]*ruleset{}
	rule := func(fields map[string]any) map[string]any {
		r := map[string]any{"id": s.ID(), "version": "1", "last_updated": demoTime, "enabled": true, "description": ""}
		r["ref"] = r["id"]
		for k, v := range fields {
			r[k] = v
		}
		return r
	}
	custom := &ruleset{id: s.ID(), phase: "http_request_firewall_custom", rules: []map[string]any{
		rule(map[string]any{"description": "Uptime checks", "action": "skip", "expression": `ip.src in {192.0.2.53 198.51.100.53} and http.user_agent contains "StatusBot"`,
			"action_parameters": map[string]any{"ruleset": "current", "phases": []string{"http_ratelimit"}}, "logging": map[string]any{"enabled": false}}),
		rule(map[string]any{"description": "Admin from the office only", "action": "block", "expression": "starts_with(http.request.uri.path, \"/admin\") and\nnot ip.src in {203.0.113.0/24}",
			"action_parameters": map[string]any{"response": map[string]any{"status_code": 403, "content_type": "text/plain", "content": "Office network only"}}}),
		rule(map[string]any{"description": "Sign-in from unusual networks", "action": "managed_challenge", "expression": `http.request.uri.path eq "/login" and http.request.method eq "POST" and ip.src.asnum in {64496 64511} and not cf.client.bot`}),
		rule(map[string]any{"description": "", "action": "log", "enabled": false, "expression": `http.request.uri.query contains "debug=1"`}),
	}}
	limits := &ruleset{id: s.ID(), phase: "http_ratelimit", rules: []map[string]any{
		rule(map[string]any{"description": "API", "action": "block", "expression": `starts_with(http.request.uri.path, "/api/")`,
			"ratelimit": map[string]any{"characteristics": []string{"cf.colo.id", "ip.src"}, "period": 60, "requests_per_period": 300, "mitigation_timeout": 600}}),
		rule(map[string]any{"description": "Sign-in attempts", "action": "managed_challenge", "expression": `http.request.uri.path eq "/login"`,
			"ratelimit": map[string]any{"characteristics": []string{"cf.colo.id", "ip.src"}, "period": 10, "requests_per_period": 5, "mitigation_timeout": 0, "counting_expression": `http.request.uri.path eq "/login" and http.response.code eq 401`}}),
	}}
	sets[ZoneID] = []*ruleset{custom, limits}

	answer := func(set *ruleset) Response {
		return Result(map[string]any{"id": set.id, "name": "default", "kind": "zone", "phase": set.phase, "version": "4", "last_updated": demoTime, "rules": set.rules})
	}
	// check refuses what Cloudflare would.
	check := func(r map[string]any) *Response {
		expression, _ := r["expression"].(string)
		if strings.TrimSpace(expression) == "" || strings.Count(expression, `"`)%2 != 0 || strings.Count(expression, "(") != strings.Count(expression, ")") {
			no := Refuse(http.StatusBadRequest, 10020, fmt.Sprintf("invalid JSON: rules[0].expression: parse error in %q", expression))
			return &no
		}
		if action, _ := r["action"].(string); action == "" {
			no := Refuse(http.StatusBadRequest, 20120, "rules[0].action: an action is required")
			return &no
		}
		return nil
	}
	missing := Refuse(http.StatusNotFound, 10003, "could not find entrypoint ruleset in the zone")
	s.Handle("GET /zones/{zone}/rulesets/phases/{phase}/entrypoint", func(r *Request) Response {
		for _, set := range sets[r.PathValue("zone")] {
			if set.phase == r.PathValue("phase") {
				return answer(set)
			}
		}
		return missing
	})
	s.Handle("POST /zones/{zone}/rulesets", func(r *Request) Response {
		var in struct {
			Phase string
			Rules []map[string]any
		}
		r.Decode(&in)
		set := &ruleset{id: s.ID(), phase: in.Phase}
		for _, fields := range in.Rules {
			if no := check(fields); no != nil {
				return *no
			}
			set.rules = append(set.rules, rule(fields))
		}
		sets[r.PathValue("zone")] = append(sets[r.PathValue("zone")], set)
		return answer(set)
	})
	// on answers with what do returns for the ruleset the path names, and the place of its rule.
	on := func(pattern string, do func(r *Request, set *ruleset, i int) Response) {
		s.Handle(pattern, func(r *Request) Response {
			for _, set := range sets[r.PathValue("zone")] {
				if set.id != r.PathValue("ruleset") {
					continue
				}
				i := slices.IndexFunc(set.rules, func(m map[string]any) bool { return m["id"] == r.PathValue("rule") })
				if i < 0 && r.PathValue("rule") != "" {
					return Refuse(http.StatusNotFound, 10007, "could not find rule in the ruleset")
				}
				return do(r, set, i)
			}
			return Refuse(http.StatusNotFound, 10001, "could not find ruleset")
		})
	}
	on("POST /zones/{zone}/rulesets/{ruleset}/rules", func(r *Request, set *ruleset, _ int) Response {
		fields := map[string]any{}
		r.Decode(&fields)
		if no := check(fields); no != nil {
			return *no
		}
		set.rules = append(set.rules, rule(fields))
		return answer(set)
	})
	on("PATCH /zones/{zone}/rulesets/{ruleset}/rules/{rule}", func(r *Request, set *ruleset, i int) Response {
		fields := map[string]any{}
		r.Decode(&fields)
		position, moves := fields["position"].(map[string]any)
		delete(fields, "position")
		if len(fields) > 0 {
			if no := check(fields); no != nil {
				return *no
			}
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
		return answer(set)
	})
	on("DELETE /zones/{zone}/rulesets/{ruleset}/rules/{rule}", func(_ *Request, set *ruleset, i int) Response {
		set.rules = slices.Delete(set.rules, i, i+1)
		return answer(set)
	})

	access := map[string][]map[string]any{}
	accessRule := func(mode, target, value, notes, scope string, age time.Duration) map[string]any {
		return map[string]any{"id": s.ID(), "mode": mode, "configuration": map[string]any{"target": target, "value": value}, "notes": notes, "scope": map[string]any{"id": ZoneID, "type": scope},
			"allowed_modes": []string{"whitelist", "block", "challenge", "js_challenge", "managed_challenge"}, "created_on": demoTime.Add(-age), "modified_on": demoTime.Add(-age)}
	}
	day := 24 * time.Hour
	access[ZoneID] = []map[string]any{
		accessRule("block", "ip", "198.51.100.23", "Credential stuffing, 28 November", "zone", 3*day),
		accessRule("whitelist", "ip_range", "203.0.113.0/24", "Office", "zone", 400*day),
		accessRule("managed_challenge", "asn", "AS64511", "", "zone", 21*day),
		accessRule("challenge", "country", "T1", "Tor", "zone", 60*day),
		accessRule("block", "ip6", "2001:db8:5a::17", "Scraper reported by the shop team, see the incident from last spring for the whole list of addresses it used", "organization", 210*day),
	}
	modes := []string{"block", "challenge", "js_challenge", "managed_challenge", "whitelist"}
	// matches reports whether value is one of target, whose IPv4 ranges are /16 or /24 and IPv6 ranges /32, /48 or /64.
	matches := func(target, value string) bool {
		ip, err := netip.ParseAddr(value)
		switch target {
		case "ip":
			return err == nil && ip.Is4()
		case "ip6":
			return err == nil && ip.Is6()
		case "ip_range":
			p, err := netip.ParsePrefix(value)
			return err == nil && slices.Contains(map[bool][]int{true: {16, 24}, false: {32, 48, 64}}[p.Addr().Is4()], p.Bits())
		case "asn":
			n, err := strconv.ParseUint(strings.TrimPrefix(value, "AS"), 10, 32)
			return err == nil && n > 0
		case "country":
			return len(value) == 2
		}
		return false
	}
	find := func(r *Request) int {
		return slices.IndexFunc(access[r.PathValue("zone")], func(m map[string]any) bool { return m["id"] == r.PathValue("rule") })
	}
	s.Handle("GET /zones/{zone}/firewall/access_rules/rules", func(r *Request) Response { return Page(r, access[r.PathValue("zone")]) })
	s.Handle("POST /zones/{zone}/firewall/access_rules/rules", func(r *Request) Response {
		var in struct {
			Mode, Notes   string
			Configuration struct{ Target, Value string }
		}
		r.Decode(&in)
		if !slices.Contains(modes, in.Mode) || !matches(in.Configuration.Target, in.Configuration.Value) {
			return Refuse(http.StatusBadRequest, 10001, "firewallaccessrules.api.validation_error")
		}
		zone := r.PathValue("zone")
		for _, m := range access[zone] {
			if m["configuration"].(map[string]any)["value"] == in.Configuration.Value {
				return Refuse(http.StatusBadRequest, 10009, "firewallaccessrules.api.duplicate_of_existing")
			}
		}
		m := accessRule(in.Mode, in.Configuration.Target, in.Configuration.Value, in.Notes, "zone", 0)
		m["created_on"], m["modified_on"] = time.Now().UTC(), time.Now().UTC()
		access[zone] = append(access[zone], m)
		return Result(m)
	})
	s.Handle("GET /zones/{zone}/firewall/access_rules/rules/{rule}", func(r *Request) Response {
		i := find(r)
		if i < 0 {
			return Refuse(http.StatusNotFound, 10001, "firewallaccessrules.api.not_found")
		}
		return Result(access[r.PathValue("zone")][i])
	})
	s.Handle("PATCH /zones/{zone}/firewall/access_rules/rules/{rule}", func(r *Request) Response {
		i := find(r)
		if i < 0 {
			return Refuse(http.StatusNotFound, 10001, "firewallaccessrules.api.not_found")
		}
		// Nothing but the action and the notes can be changed.
		m := access[r.PathValue("zone")][i]
		in := struct{ Mode, Notes string }{m["mode"].(string), m["notes"].(string)}
		r.Decode(&in)
		if !slices.Contains(modes, in.Mode) {
			return Refuse(http.StatusBadRequest, 10001, "firewallaccessrules.api.validation_error")
		}
		m["mode"], m["notes"] = in.Mode, in.Notes
		return Result(m)
	})
	s.Handle("DELETE /zones/{zone}/firewall/access_rules/rules/{rule}", func(r *Request) Response {
		i, zone := find(r), r.PathValue("zone")
		if i < 0 {
			return Refuse(http.StatusNotFound, 10001, "firewallaccessrules.api.not_found")
		}
		access[zone] = slices.Delete(access[zone], i, i+1)
		return Result(map[string]any{"id": r.PathValue("rule")})
	})

	firewallEvents(s, custom.rules, limits.rules)
}

// firewallEvents answers the queries of security events, and leaves other queries to what answered them before. The events end now, as real ones do.
func firewallEvents(s *Server, custom, limits []map[string]any) {
	const total = 260
	kinds := []struct {
		action, source, rule, description, method, path, query, agent string
	}{
		{"block", "firewallcustom", custom[1]["id"].(string), custom[1]["description"].(string), "GET", "/admin/setup.php", "", "python-requests/2.32.3"},
		{"managed_challenge", "firewallcustom", custom[2]["id"].(string), custom[2]["description"].(string), "POST", "/login", "", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/141.0.0.0 Safari/537.36"},
		{"block", "ratelimit", limits[0]["id"].(string), limits[0]["description"].(string), "GET", "/api/v2/catalog/search", "?q=lamp&page=184", "Go-http-client/2.0"},
		{"block", "firewallmanaged", "6179ae15870a4bb7b2d480d4843b323c", "SQLi - Comment, benchmark", "GET", "/shop/items", "?id=1%27%20OR%201%3D1--", "sqlmap/1.8"},
		{"block", "ip", "", "", "POST", "/login", "", "curl/8.10.1"},
		{"challenge", "country", "", "", "GET", "/", "", "Mozilla/5.0 (Windows NT 10.0; rv:128.0) Gecko/20100101 Firefox/128.0"},
	}
	origins := []struct{ ip, country, asn string }{{"198.51.100.23", "NL", "64496"}, {"203.0.113.77", "US", "64500"}, {"2001:db8:5a::17", "DE", "64511"}, {"192.0.2.146", "BR", "64505"}, {"198.51.100.208", "T1", "64497"}}
	end := time.Now().UTC().Truncate(time.Second)
	events := make([]map[string]any, total)
	for i := range events {
		k, o := kinds[(i*i+i/3)%len(kinds)], origins[(i*7+i/5)%len(origins)]
		events[i] = map[string]any{"action": k.action, "source": k.source, "ruleId": k.rule, "description": k.description, "clientRequestHTTPMethodName": k.method, "clientRequestPath": k.path, "clientRequestQuery": k.query,
			"userAgent": k.agent, "clientIP": o.ip, "clientCountryName": o.country, "clientAsn": o.asn, "clientRequestHTTPHost": "example.com", "matchIndex": 0,
			"datetime": end.Add(-time.Duration(i*i/3+i*40) * time.Second), "rayName": fmt.Sprintf("8f%014x", 0x3b1c5d7e9+i*7919)}
	}
	s.HandleGraphQL("firewallEventsAdaptive", func(r *Request) Response {
		var in struct {
			Query     string
			Variables struct {
				Zone, Action string
				Since, Until time.Time
			}
		}
		r.Decode(&in)
		found := []map[string]any{}
		counts := map[string]int{}
		if in.Variables.Zone == ZoneID {
			for _, e := range events {
				at := e["datetime"].(time.Time)
				if at.Before(in.Variables.Since) || at.After(in.Variables.Until) || strings.Contains(in.Query, "action: $action") && e["action"] != in.Variables.Action {
					continue
				}
				found = append(found, e)
				counts[e["action"].(string)]++
			}
		}
		zone := map[string]any{"firewallEventsAdaptive": found[:min(len(found), 100)]}
		if strings.Contains(in.Query, "firewallEventsAdaptiveGroups") {
			groups := []map[string]any{}
			for action, n := range counts {
				groups = append(groups, map[string]any{"count": n, "dimensions": map[string]any{"action": action}})
			}
			slices.SortFunc(groups, func(a, b map[string]any) int {
				return cmp.Or(b["count"].(int)-a["count"].(int), strings.Compare(a["dimensions"].(map[string]any)["action"].(string), b["dimensions"].(map[string]any)["action"].(string)))
			})
			zone = map[string]any{"firewallEventsAdaptiveGroups": groups}
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{zone}}}, "errors": nil})
		return Raw("application/json", body)
	})
}
