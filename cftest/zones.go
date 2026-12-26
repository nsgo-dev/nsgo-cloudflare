package cftest

import (
	"encoding/json"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, zonesData) }

// zonesData answers the account's zones, their settings, cache, certificates and traffic. The first zone has a paid plan, and the rest show what a list meets: a free one, one paused, one still pending.
func zonesData(s *Server) {
	zone := func(id, name, status, plan string, paused bool) map[string]any {
		m := map[string]any{"id": id, "name": name, "status": status, "paused": paused, "type": "full", "development_mode": 0,
			"name_servers": []string{"ada.ns.cloudflare.com", "bob.ns.cloudflare.com"}, "original_name_servers": []string{"ns1.example.net", "ns2.example.net"}, "original_registrar": nil, "original_dnshost": nil,
			"created_on": demoTime.AddDate(-2, 0, 0), "modified_on": demoTime, "activated_on": demoTime.AddDate(-2, 0, 1),
			"meta": map[string]any{"page_rule_quota": 3}, "owner": map[string]any{"id": nil, "type": "user", "email": nil},
			"account": map[string]any{"id": AccountID, "name": "Acme Labs"}, "plan": map[string]any{"id": strings.ToLower(plan), "legacy_id": strings.ToLower(plan), "name": plan + " Website", "is_subscribed": plan != "Free"}, "permissions": []string{"#zone:read", "#zone:edit"}}
		if status == "pending" {
			m["activated_on"] = nil
		}
		return m
	}
	zones := []map[string]any{
		zone(ZoneID, "example.com", "active", "Pro", false),
		zone(s.ID(), "acme-shop.example", "active", "Free", false),
		zone(s.ID(), "status.example.net", "active", "Free", true),
		zone(s.ID(), "launch.example.org", "pending", "Free", false),
	}
	s.zoneName = func(id string) string {
		i := slices.IndexFunc(zones, func(m map[string]any) bool { return m["id"] == id })
		if i < 0 {
			return "example.com"
		}
		return zones[i]["name"].(string)
	}
	index := func(r *Request) int {
		return slices.IndexFunc(zones, func(m map[string]any) bool { return m["id"] == r.PathValue("zone") })
	}
	missing := Refuse(http.StatusNotFound, 1001, "Invalid zone identifier")
	// page answers a page of 5 to 50, all these lists give.
	page := func(r *Request, items []map[string]any) Response {
		if n, err := strconv.Atoi(r.URL.Query().Get("per_page")); err == nil && (n < 5 || n > 50) {
			return Refuse(http.StatusBadRequest, 1006, "per_page must be between 5 and 50")
		}
		return Page(r, items)
	}

	s.Handle("GET /zones", func(r *Request) Response {
		account, name := r.URL.Query().Get("account.id"), r.URL.Query().Get("name")
		return page(r, slices.DeleteFunc(slices.Clone(zones), func(m map[string]any) bool {
			return account != "" && m["account"].(map[string]any)["id"] != account || name != "" && m["name"] != name
		}))
	})
	s.Handle("POST /zones", func(r *Request) Response {
		var in struct {
			Name    string            `json:"name"`
			Account map[string]string `json:"account"`
		}
		r.Decode(&in)
		if slices.ContainsFunc(zones, func(m map[string]any) bool { return m["name"] == in.Name }) {
			return Refuse(http.StatusBadRequest, 1061, in.Name+" already exists")
		}
		if len(in.Name) > 253 || !zoneName.MatchString(in.Name) {
			return Refuse(http.StatusBadRequest, 1099, "Please ensure you are providing the root domain and not any subdomains (e.g., example.com, not subdomain.example.com)")
		}
		m := zone(s.ID(), in.Name, "pending", "Free", false)
		m["account"] = map[string]any{"id": in.Account["id"], "name": "Acme Labs"}
		m["created_on"], m["modified_on"] = demoTime, demoTime
		zones = append(zones, m)
		return Result(m)
	})
	s.Handle("GET /zones/{zone}", func(r *Request) Response {
		if i := index(r); i >= 0 {
			return Result(zones[i])
		}
		return missing
	})
	s.Handle("PATCH /zones/{zone}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		in := map[string]any{}
		r.Decode(&in)
		for name, value := range in {
			if len(in) > 1 || !slices.Contains([]string{"paused", "plan", "type", "vanity_name_servers"}, name) {
				return Refuse(http.StatusBadRequest, 1004, "Only one zone property can be changed at a time")
			}
			zones[i][name] = value
		}
		return Result(zones[i])
	})
	s.Handle("DELETE /zones/{zone}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		zones = slices.Delete(zones, i, i+1)
		return Result(map[string]any{"id": r.PathValue("zone")})
	})
	s.Handle("PUT /zones/{zone}/activation_check", func(r *Request) Response { return Result(map[string]any{"id": r.PathValue("zone")}) })
	s.Handle("POST /zones/{zone}/purge_cache", func(r *Request) Response {
		var in map[string]any
		r.Decode(&in)
		if len(in) == 0 {
			return Refuse(http.StatusBadRequest, 1012, "Request must contain one of \"purge_everything\", \"files\", \"tags\", \"hosts\" or \"prefixes\"")
		}
		for what, value := range in {
			list, _ := value.([]any)
			if len(in) > 1 || len(list) > 100 {
				return Refuse(http.StatusBadRequest, 1094, "Request must contain one kind of thing to purge, and at most 100 of it")
			}
			for _, one := range list {
				if text, _ := one.(string); (what == "prefixes" || what == "hosts") && (strings.Contains(text, "://") || strings.ContainsAny(text, "?#")) {
					return Refuse(http.StatusBadRequest, 1093, "Invalid "+what+": no scheme, query string or fragment")
				}
			}
		}
		return Result(map[string]any{"id": r.PathValue("zone")})
	})

	settings := map[string]map[string]map[string]any{}
	setting := func(zone, id string) map[string]any {
		of := settings[zone]
		if of == nil {
			of = map[string]map[string]any{}
			for id, value := range map[string]any{
				"development_mode": "off", "security_level": "medium", "cache_level": "aggressive", "browser_cache_ttl": 14400, "always_online": "off", "tiered_caching": "on",
				"ssl": "full", "always_use_https": "on", "automatic_https_rewrites": "on", "min_tls_version": "1.2", "tls_1_3": "on",
				"brotli": "on", "http3": "on", "0rtt": "off", "early_hints": "on", "websockets": "on", "ipv6": "on",
				"challenge_ttl": 1800, "ciphers": []string{}, "origin_max_http_version": "2",
			} {
				of[id] = map[string]any{"id": id, "value": value, "editable": true, "modified_on": demoTime}
			}
			// One setting the plan fixes, to show it.
			of["ipv6"]["editable"] = false
			of["development_mode"]["time_remaining"] = false
			settings[zone] = of
		}
		return of[id]
	}
	read := func(id func(r *Request) string) Handler {
		return func(r *Request) Response {
			if m := setting(r.PathValue("zone"), id(r)); m != nil {
				return Result(m)
			}
			return Refuse(http.StatusNotFound, 1000, "Setting not found")
		}
	}
	write := func(id func(r *Request) string) Handler {
		return func(r *Request) Response {
			m := setting(r.PathValue("zone"), id(r))
			switch {
			case m == nil && id(r) == "tiered_cache_smart_topology_enable":
				m = map[string]any{"id": id(r), "editable": true}
				settings[r.PathValue("zone")][id(r)] = m
			case m == nil:
				return Refuse(http.StatusNotFound, 1000, "Setting not found")
			case m["editable"] == false:
				return Refuse(http.StatusForbidden, 1015, "Not allowed to edit setting for "+id(r))
			}
			var in struct {
				Value any `json:"value"`
			}
			r.Decode(&in)
			if old, ok := m["value"]; ok && jsonKind(old) != jsonKind(in.Value) {
				return Refuse(http.StatusBadRequest, 1007, "Invalid value for zone setting "+id(r))
			}
			if !settable(id(r), in.Value) {
				return Refuse(http.StatusBadRequest, 1007, "Invalid value for zone setting "+id(r))
			}
			m["value"], m["modified_on"] = in.Value, demoTime
			// 0-RTT is a part of TLS 1.3, which says so in its own value.
			switch tls, early := setting(r.PathValue("zone"), "tls_1_3"), setting(r.PathValue("zone"), "0rtt"); {
			case id(r) == "tls_1_3" && in.Value == "zrt":
				early["value"] = "on"
			case id(r) == "tls_1_3":
				early["value"] = "off"
			case id(r) == "0rtt" && tls["value"] != "off":
				tls["value"] = map[any]string{"on": "zrt", "off": "on"}[in.Value]
			}
			if id(r) == "development_mode" {
				m["time_remaining"] = 0
				if in.Value == "on" {
					m["time_remaining"] = 10800
				}
			}
			return Result(m)
		}
	}
	named := func(id string) func(*Request) string { return func(*Request) string { return id } }
	byPath := func(r *Request) string { return r.PathValue("setting") }
	s.Handle("GET /zones/{zone}/settings/{setting}", read(byPath))
	s.Handle("PATCH /zones/{zone}/settings/{setting}", write(byPath))
	s.Handle("GET /zones/{zone}/argo/tiered_caching", read(named("tiered_caching")))
	s.Handle("PATCH /zones/{zone}/argo/tiered_caching", write(named("tiered_caching")))
	s.Handle("GET /zones/{zone}/cache/tiered_cache_smart_topology_enable", read(named("tiered_cache_smart_topology_enable")))
	s.Handle("PATCH /zones/{zone}/cache/tiered_cache_smart_topology_enable", write(named("tiered_cache_smart_topology_enable")))

	certificate := func(typ, status, authority string, expires time.Time, hosts ...string) map[string]any {
		id := s.ID()
		return map[string]any{"id": id, "type": typ, "status": status, "hosts": hosts, "certificate_authority": authority, "validation_method": "txt", "validity_days": 90, "primary_certificate": id,
			"certificates": []map[string]any{{"id": id, "hosts": hosts, "status": status, "issuer": "", "expires_on": expires, "uploaded_on": demoTime}}}
	}
	pending := certificate("advanced", "pending_validation", "lets_encrypt", demoTime, "api.example.com", "*.api.example.com")
	pending["certificates"] = []any{}
	packs := []map[string]any{pending, certificate("universal", "active", "google", demoTime.AddDate(0, 2, 20), "example.com", "*.example.com")}
	s.Handle("GET /zones/{zone}/ssl/certificate_packs", func(r *Request) Response {
		if r.PathValue("zone") != ZoneID {
			return page(r, nil)
		}
		// Without being asked for all of them, the API gives the active ones.
		return page(r, slices.DeleteFunc(slices.Clone(packs), func(m map[string]any) bool { return m["status"] != "active" && r.URL.Query().Get("status") != "all" }))
	})

	s.HandleGraphQL("httpRequests1", traffic)
}

// zoneName is what a zone can be called.
var zoneName = regexp.MustCompile(`^([a-zA-Z0-9][-a-zA-Z0-9]*\.)+[-a-zA-Z0-9]{2,20}$`)

// choices are the values of the settings that are more than a switch.
var choices = map[string][]string{
	"cache_level": {"aggressive", "basic", "simplified"}, "min_tls_version": {"1.0", "1.1", "1.2", "1.3"}, "origin_max_http_version": {"1", "2"}, "security_level": {"off", "essentially_off", "low", "medium", "high", "under_attack"},
	"ssl": {"off", "flexible", "full", "strict", "origin_pull"}, "tls_1_3": {"on", "off", "zrt"},
}

// settable reports whether a zone's setting takes value.
func settable(id string, value any) bool {
	switch v := value.(type) {
	case string:
		list := choices[id]
		if list == nil {
			list = []string{"on", "off"}
		}
		return slices.Contains(list, v)
	case float64:
		return v >= 0 && v <= 31536000
	}
	return true
}

// traffic makes up a zone's visitors for the hours or days asked for, more by day than by night and on weekdays than on weekends.
func traffic(r *Request) Response {
	var in struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}
	r.Decode(&in)
	layout, step := time.DateOnly, 24*time.Hour
	if strings.Contains(in.Query, "httpRequests1hGroups") {
		layout, step = time.RFC3339, time.Hour
	}
	since, err := time.Parse(layout, in.Variables["since"])
	until, err2 := time.Parse(layout, in.Variables["until"])
	if err != nil || err2 != nil {
		return graph(nil, "cannot parse filter")
	}
	points, visitors := []any{}, 0
	for t := since; t.Before(until); t = t.Add(step) {
		n := 118_000 * (1 + 0.12*math.Sin(float64(t.YearDay())))
		if d := t.Weekday(); d == time.Saturday || d == time.Sunday {
			n *= 0.7
		}
		if step == time.Hour {
			n *= (1 + 0.55*math.Sin(float64(t.Hour()-9)/24*2*math.Pi)) / 24
		}
		requests := int(n)
		cached := int(n * (0.64 + 0.05*math.Cos(n)))
		uniques := int(n / 9)
		visitors += uniques
		points = append(points, map[string]any{"dimensions": map[string]any{"time": t.Format(layout)}, "uniq": map[string]any{"uniques": uniques},
			"sum": map[string]any{"requests": requests, "cachedRequests": cached, "bytes": requests * 41_000, "cachedBytes": cached * 47_000, "threats": requests / 640}})
	}
	return graph(map[string]any{"viewer": map[string]any{"zones": []any{map[string]any{"total": []any{map[string]any{"uniq": map[string]any{"uniques": visitors * 2 / 3}}}, "points": points}}}}, "")
}

// jsonKind is what v is in JSON, which a setting's value always stays.
func jsonKind(v any) string {
	body, _ := json.Marshal(v)
	switch c := body[0]; {
	case c == '-' || c >= '0' && c <= '9':
		return "number"
	case c == '[' || c == '{' || c == '"':
		return string(c)
	}
	return string(body)
}

// graph answers a GraphQL query: its data, or why there is none, which comes with a status of 200.
func graph(data any, failure string) Response {
	all := map[string]any{"data": data, "errors": nil}
	if failure != "" {
		all["errors"] = []map[string]any{{"message": failure}}
	}
	body, _ := json.Marshal(all)
	return Raw("application/json", body)
}
