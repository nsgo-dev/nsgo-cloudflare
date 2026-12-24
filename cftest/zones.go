package cftest

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"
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
			"account": map[string]any{"id": AccountID, "name": "Acme Labs"}, "plan": map[string]any{"id": strings.ToLower(plan), "name": plan + " Website", "is_subscribed": plan != "Free"}, "permissions": []string{"#zone:read", "#zone:edit"}}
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
	index := func(r *Request) int {
		return slices.IndexFunc(zones, func(m map[string]any) bool { return m["id"] == r.PathValue("zone") })
	}
	missing := Refuse(http.StatusNotFound, 1001, "Invalid zone identifier")

	s.Handle("GET /zones", func(r *Request) Response {
		account, name := r.URL.Query().Get("account.id"), r.URL.Query().Get("name")
		return Page(r, slices.DeleteFunc(slices.Clone(zones), func(m map[string]any) bool {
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
		if strings.ContainsAny(in.Name, " _/") || strings.HasPrefix(in.Name, ".") {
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
		r.Decode(&zones[i])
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
			m["value"], m["modified_on"] = in.Value, demoTime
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
		if r.PathValue("zone") == ZoneID {
			return Page(r, packs)
		}
		return Page(r, []any{})
	})

	s.HandleGraphQL("httpRequests1", traffic)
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
