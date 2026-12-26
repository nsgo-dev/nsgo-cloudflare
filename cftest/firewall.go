package cftest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, firewallData) }

// firewallData answers the zone's rulesets, IP access rules, bot settings and security events. Only the first zone has any.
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
			"ratelimit": map[string]any{"characteristics": []string{"cf.colo.id", "ip.src"}, "period": 10, "requests_per_period": 5, "mitigation_timeout": 0}}),
	}}
	sets[ZoneID] = []*ruleset{custom, limits, {id: "a7b8c9d0e1f24a3b8c5d6e7f8091a2b3", phase: managedPhase, rules: managedDemo()}}

	answer := func(set *ruleset) Response {
		return Result(map[string]any{"id": set.id, "name": "default", "kind": "zone", "phase": set.phase, "version": "4", "last_updated": demoTime, "rules": set.rules})
	}
	// check refuses what Cloudflare would.
	check := func(zone, phase string, r map[string]any, others []map[string]any) *Response {
		expression, _ := r["expression"].(string)
		if strings.TrimSpace(expression) == "" || strings.Count(expression, `"`)%2 != 0 || strings.Count(expression, "(") != strings.Count(expression, ")") {
			no := Refuse(http.StatusBadRequest, 10020, fmt.Sprintf("invalid JSON: rules[0].expression: parse error in %q", expression))
			return &no
		}
		if action, _ := r["action"].(string); action == "" {
			no := Refuse(http.StatusBadRequest, 20120, "rules[0].action: an action is required")
			return &no
		}
		if phase == "http_ratelimit" {
			return checkLimit(s.plan(zone), r)
		}
		if phase == managedPhase {
			return checkManaged(s.plan(zone), r, others)
		}
		if phase == ddosPhase {
			return checkDDoS(s.plan(zone), r, others)
		}
		return nil
	}
	// room refuses a rate limiting rule more than the plan has.
	room := func(zone, phase string, rules int) *Response {
		if most := limitPlans[s.plan(zone)].rules; phase == "http_ratelimit" && most > 0 && rules > most {
			no := Refuse(http.StatusBadRequest, 50001, fmt.Sprintf("exceeded the maximum number of rules in the phase http_ratelimit: %d out of %d", rules, most))
			return &no
		}
		return nil
	}
	s.Handle("GET /zones/{zone}/rulesets", func(r *Request) Response {
		list := []any{}
		for _, m := range managedSets {
			list = append(list, m.shown(false))
		}
		list = append(list, map[string]any{"id": ddosSet, "name": "HTTP DDoS Attack Protection", "description": "Automatic mitigation of HTTP-based DDoS attacks.", "source": "firewall_managed", "kind": "managed", "version": "2310", "last_updated": demoTime, "phase": ddosPhase})
		for _, set := range sets[r.PathValue("zone")] {
			list = append(list, map[string]any{"id": set.id, "name": "default", "kind": "zone", "phase": set.phase, "version": "4", "last_updated": demoTime})
		}
		return Result(list)
	})
	s.Handle("GET /zones/{zone}/rulesets/{ruleset}", func(r *Request) Response {
		if m, ok := managedByID(r.PathValue("ruleset")); ok {
			return Result(m.shown(true))
		}
		for _, set := range sets[r.PathValue("zone")] {
			if set.id == r.PathValue("ruleset") {
				return answer(set)
			}
		}
		return Refuse(http.StatusNotFound, 10001, "could not find ruleset")
	})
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
		zone := r.PathValue("zone")
		if slices.ContainsFunc(sets[zone], func(set *ruleset) bool { return set.phase == in.Phase }) {
			return Refuse(http.StatusBadRequest, 20217, fmt.Sprintf("a similar configuration with rules already exists: a ruleset of the phase %q", in.Phase))
		}
		set := &ruleset{id: s.ID(), phase: in.Phase}
		for _, fields := range in.Rules {
			if no := cmp.Or(check(zone, in.Phase, fields, nil), room(zone, in.Phase, len(in.Rules))); no != nil {
				return *no
			}
			set.rules = append(set.rules, rule(fields))
		}
		sets[zone] = append(sets[zone], set)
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
		position, _ := fields["position"].(map[string]any)
		delete(fields, "position")
		if no := cmp.Or(check(r.PathValue("zone"), set.phase, fields, set.rules), room(r.PathValue("zone"), set.phase, len(set.rules)+1)); no != nil {
			return *no
		}
		if before, ok := position["before"]; ok {
			at := max(slices.IndexFunc(set.rules, func(m map[string]any) bool { return m["id"] == before }), 0)
			set.rules = slices.Insert(set.rules, at, rule(fields))
			return answer(set)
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
			if no := check(r.PathValue("zone"), set.phase, fields, slices.Delete(slices.Clone(set.rules), i, i+1)); no != nil {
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

	botsData(s)
	leakedData(s)
	firewallEvents(s, custom.rules, limits.rules)
}

// botsData answers what zones do about automated visitors. Each plan has settings of its own, and what is on of another plan's shows in stale_zone_configuration.
func botsData(s *Server) {
	policy, onOff := []any{"disabled", "block", "only_on_ad_pages"}, []any{false, true}
	// takes are the values of each setting, a new zone's first.
	takes := map[string][]any{
		"fight_mode": onOff, "enable_js": onOff, "optimize_wordpress": onOff, "sbfm_static_resource_protection": onOff,
		"sbfm_definitely_automated": {"allow", "block", "managed_challenge"}, "sbfm_likely_automated": {"allow", "block", "managed_challenge"}, "sbfm_verified_bots": {"allow", "block"},
		"ai_bots_protection": policy, "ai_search": policy, "ai_user": policy, "ai_training": {"disabled", "disallow", "block", "only_on_ad_pages"},
		"bot_preference_sync_enabled": onOff, "is_robots_txt_managed": onOff, "crawler_protection": {"disabled", "enabled"},
	}
	has := func(plan, name string) bool {
		switch name {
		case "fight_mode":
			return plan == "free"
		case "sbfm_likely_automated":
			return plan == "business" || plan == "enterprise"
		case "sbfm_definitely_automated", "sbfm_verified_bots", "sbfm_static_resource_protection", "optimize_wordpress":
			return plan != "free"
		}
		return true
	}
	zones := map[string]map[string]any{ZoneID: {"sbfm_definitely_automated": "managed_challenge", "enable_js": true, "ai_training": "disallow", "bot_preference_sync_enabled": true, "crawler_protection": "enabled"}}
	noZone := func(r *Request) Response {
		return Refuse(http.StatusNotFound, 7003, fmt.Sprintf("Could not route to %s, perhaps your object identifier is invalid?", r.URL.Path))
	}
	answer := func(plan, zone string) Response {
		out, stale := map[string]any{"using_latest_model": true}, map[string]any{}
		for name, values := range takes {
			value := values[0]
			if v, ok := zones[zone][name]; ok {
				value = v
			}
			if has(plan, name) {
				out[name] = value
			} else if value != values[0] {
				stale[name] = value
			}
		}
		if len(stale) > 0 {
			out["stale_zone_configuration"] = stale
		}
		return Result(out)
	}
	s.Handle("GET /zones/{zone}/bot_management", func(r *Request) Response {
		zone := r.PathValue("zone")
		if plan := s.plan(zone); plan != "" {
			return answer(plan, zone)
		}
		return noZone(r)
	})
	s.Handle("PUT /zones/{zone}/bot_management", func(r *Request) Response {
		zone, in := r.PathValue("zone"), map[string]any{}
		r.Decode(&in)
		plan := s.plan(zone)
		if plan == "" {
			return noZone(r)
		}
		for name, value := range in {
			values := takes[name]
			if !slices.Contains(values, value) {
				return Refuse(http.StatusBadRequest, 1004, fmt.Sprintf("%s: %v is not a valid value", name, value))
			}
			// Turning off what another plan left on is all a zone may do with it.
			if !has(plan, name) && value != values[0] {
				return Refuse(http.StatusForbidden, 1005, fmt.Sprintf("%s is not available on the plan of this zone", name))
			}
		}
		if zones[zone] == nil {
			zones[zone] = map[string]any{}
		}
		maps.Copy(zones[zone], in)
		return answer(plan, zone)
	})
}

// plan is the plan of zone as GET /zones/{zone} answers it now, empty when it knows no such zone. Only a handler may ask.
func (s *Server) plan(zone string) string {
	r := &http.Request{Method: http.MethodGet, URL: &url.URL{Path: "/zones/" + zone}}
	r.SetPathValue("zone", zone)
	var in struct {
		Result struct {
			Plan struct {
				ID string `json:"legacy_id"`
			}
		}
	}
	_ = json.Unmarshal(s.override["GET /zones/{}"].h(&Request{Request: r}).Body, &in)
	return in.Result.Plan.ID
}

// limitPlan is what a plan lets rate limiting rules have; period and timeout are the longest.
type limitPlan struct{ rules, period, timeout int }

// limitPlans are the plans with less than everything.
var limitPlans = map[string]limitPlan{"free": {1, 10, 10}, "pro": {2, 60, 3600}, "business": {5, 600, 86400}}

// limitTimes are the seconds a rate limiting rule's period and timeout can be.
var limitTimes = []int{10, 15, 20, 30, 40, 45, 60, 90, 120, 180, 240, 300, 480, 600, 900, 1200, 1800, 2400, 3600, 65535, 86400}

// checkLimit refuses the rate limiting rule fields where Cloudflare would on plan.
func checkLimit(plan string, fields map[string]any) *Response {
	refuse := func(code int, format string, args ...any) *Response {
		no := Refuse(http.StatusBadRequest, code, fmt.Sprintf(format, args...))
		return &no
	}
	// Refusals over the plan have no code.
	entitled := func(format string, args ...any) *Response {
		no := envelope(http.StatusBadRequest, map[string]any{"success": false, "result": nil, "errors": []map[string]any{{"code": nil, "message": "not entitled to use " + fmt.Sprintf(format, args...)}}})
		return &no
	}
	var l *struct {
		Characteristics []string `json:"characteristics"`
		Period          int      `json:"period"`
		Requests        int      `json:"requests_per_period"`
		Score           int      `json:"score_per_period"`
		Timeout         int      `json:"mitigation_timeout"`
		Counting        string   `json:"counting_expression"`
		Origin          bool     `json:"requests_to_origin"`
	}
	raw, _ := json.Marshal(fields["ratelimit"])
	_ = json.Unmarshal(raw, &l)
	if l == nil {
		return refuse(20132, "rules[0]: a rule of the phase http_ratelimit needs ratelimit")
	}
	action, _ := fields["action"].(string)
	most, bounded := limitPlans[plan]
	within := func(longest int) []int {
		return slices.DeleteFunc(slices.Clone(limitTimes), func(n int) bool { return n > longest })
	}
	switch {
	case !slices.Contains(l.Characteristics, "cf.colo.id") || len(l.Characteristics) < 2:
		return refuse(20155, "rules[0].ratelimit.characteristics: must have cf.colo.id and at least one other characteristic")
	case slices.Contains(l.Characteristics, "ip.src") && slices.Contains(l.Characteristics, "cf.unique_visitor_id"):
		return refuse(20155, "rules[0].ratelimit.characteristics: ip.src and cf.unique_visitor_id cannot be used together")
	case l.Timeout != 0 && l.Timeout < l.Period:
		return refuse(20156, "rules[0].ratelimit.mitigation_timeout: must be 0 or at least the period")
	case !slices.Contains(limitTimes[:len(limitTimes)-1], l.Period):
		return refuse(20157, "rules[0].ratelimit.period: %d is not one of the periods", l.Period)
	case l.Score == 0 && (l.Requests < 1 || l.Requests > 1_000_000):
		return refuse(20158, "rules[0].ratelimit.requests_per_period: must be between 1 and 1000000")
	case !bounded:
		return nil
	case l.Period > most.period:
		return entitled("the period %d, can only use a period among %s", l.Period, strings.ReplaceAll(fmt.Sprint(within(most.period)), " ", ", "))
	case plan == "free" && action != "block":
		return entitled("the %s action in ratelimiting", action)
	case action == "log":
		return entitled("the log action in ratelimiting")
	case action == "block" && l.Timeout == 0 || action != "block" && l.Timeout > 0:
		return entitled("throttle behaviour")
	case l.Timeout > most.timeout:
		return entitled("a mitigation timeout different from %s", strings.Trim(strings.ReplaceAll(fmt.Sprint(within(most.timeout)), " ", ", "), "[]"))
	case l.Score > 0:
		return entitled("score fields in ratelimiting")
	case plan != "business" && (l.Counting != "" || l.Origin):
		return entitled("a counting expression in ratelimiting")
	case slices.ContainsFunc(l.Characteristics, func(key string) bool {
		return key != "cf.colo.id" && key != "ip.src" && (plan != "business" || key != "cf.unique_visitor_id")
	}):
		return entitled("these characteristics in ratelimiting")
	}
	return nil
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
		{"block", "firewallmanaged", "3e4c1f0b7d5a49c28f16b0a9d2e7c455", "SQLi - Comment, benchmark", "GET", "/shop/items", "?id=1%27%20OR%201%3D1--", "sqlmap/1.8"},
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
			Variables map[string]string
		}
		r.Decode(&in)
		since, _ := time.Parse(time.RFC3339, in.Variables["since"])
		until, _ := time.Parse(time.RFC3339, in.Variables["until"])
		// by is what the groups are of, called action in one query and value in the others.
		by, name := "action", "action"
		if m := regexp.MustCompile(`dimensions \{ value: (\w+) \}`).FindStringSubmatch(in.Query); m != nil {
			by, name = m[1], "value"
		}
		found := []map[string]any{}
		counts := map[string]int{}
		if in.Variables["zone"] == ZoneID {
			for _, e := range events {
				at := e["datetime"].(time.Time)
				if at.Before(since) || at.After(until) || slices.ContainsFunc([]string{"action", "clientIP", "clientCountryName", "clientRequestPath", "clientRequestHTTPHost", "ruleId"}, func(part string) bool {
					return strings.Contains(in.Query, part+": $"+part) && e[part] != in.Variables[part]
				}) {
					continue
				}
				found = append(found, e)
				counts[e[by].(string)]++
			}
		}
		zone := map[string]any{"firewallEventsAdaptive": found[:min(len(found), 100)]}
		if strings.Contains(in.Query, "firewallEventsAdaptiveGroups") {
			groups := []map[string]any{}
			for value, n := range counts {
				groups = append(groups, map[string]any{"count": n, "dimensions": map[string]any{name: value}})
			}
			slices.SortFunc(groups, func(a, b map[string]any) int {
				return cmp.Or(b["count"].(int)-a["count"].(int), strings.Compare(a["dimensions"].(map[string]any)[name].(string), b["dimensions"].(map[string]any)[name].(string)))
			})
			zone = map[string]any{"firewallEventsAdaptiveGroups": groups}
		}
		body, _ := json.Marshal(map[string]any{"data": map[string]any{"viewer": map[string]any{"zones": []any{zone}}}, "errors": nil})
		return Raw("application/json", body)
	})
}
