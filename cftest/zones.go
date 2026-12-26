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
				"opportunistic_encryption": "on", "security_header": map[string]any{"strict_transport_security": map[string]any{"enabled": false, "max_age": 0, "include_subdomains": false, "preload": false, "nosniff": false}},
				"brotli": "on", "http3": "on", "0rtt": "off", "early_hints": "on", "websockets": "on", "ipv6": "on", "pseudo_ipv4": "off", "ip_geolocation": "on", "opportunistic_onion": "on",
				"browser_check": "on", "challenge_ttl": 1800, "email_obfuscation": "on", "hotlink_protection": "off",
				"rocket_loader": "off", "speed_brain": "on", "fonts": "off", "polish": "lossless", "webp": "on", "avif": "off", "http2": "on", "h2_prioritization": "off", "origin_max_http_version": "2",
				"ciphers": []string{},
			} {
				of[id] = map[string]any{"id": id, "value": value, "editable": true, "modified_on": demoTime}
			}
			i := slices.IndexFunc(zones, func(m map[string]any) bool { return m["id"] == zone })
			apo := map[string]any{"enabled": false, "cf": true, "wordpress": false, "wp_plugin": false, "hostnames": []string{}, "cache_by_device_type": false}
			if zone == ZoneID {
				apo = map[string]any{"enabled": true, "cf": true, "wordpress": true, "wp_plugin": true, "hostnames": []string{"blog.example.com"}, "cache_by_device_type": false}
			}
			of["automatic_platform_optimization"] = map[string]any{"id": "automatic_platform_optimization", "value": apo, "editable": true}
			// One setting the plan fixes, to show it.
			of["ipv6"]["editable"] = false
			if i >= 0 && zones[i]["plan"].(map[string]any)["id"] == "free" {
				of["polish"]["value"], of["webp"]["value"] = "off", "off"
				for _, id := range []string{"polish", "webp", "avif", "http2", "h2_prioritization", "automatic_platform_optimization"} {
					of[id]["editable"] = false
				}
			}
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
	// The zone's own plan has the price it is paid by the month.
	price := map[string]int{"free": 0, "pro": 25, "business": 250}
	s.Handle("GET /zones/{zone}/available_plans", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		now, list := zones[i]["plan"].(map[string]any)["id"], []map[string]any{}
		for _, plan := range []string{"Free", "Pro", "Business", "Enterprise"} {
			id := strings.ToLower(plan)
			list = append(list, map[string]any{"id": "0feeeeeeeeeeeeeeeeeeeeeeeeee000" + strconv.Itoa(len(list)), "legacy_id": id, "name": plan + " Website", "price": price[id], "currency": "USD", "frequency": "monthly", "is_subscribed": id == now, "can_subscribe": id != now && id != "enterprise", "externally_managed": id == "enterprise"})
		}
		return Result(list)
	})
	s.Handle("GET /zones/{zone}/subscription", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		now := zones[i]["plan"].(map[string]any)
		id := now["id"].(string)
		if price[id] == 0 {
			return Refuse(http.StatusNotFound, 1207, "No zone subscription found")
		}
		return Result(map[string]any{"id": "506e3185e9c882d175a2d0cb0093d9f2", "currency": "USD", "price": price[id], "frequency": "monthly", "state": "Paid", "current_period_start": demoTime.AddDate(0, 0, -12), "current_period_end": demoTime.AddDate(0, 0, 18),
			"rate_plan": map[string]any{"id": id, "public_name": strings.TrimSuffix(now["name"].(string), "Website") + "Plan", "currency": "USD", "scope": "zone", "is_contract": false, "externally_managed": false, "sets": []string{}}})
	})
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
	pending["validation_errors"] = []map[string]any{{"message": "SERVFAIL looking up CAA for api.example.com"}}
	packs := []map[string]any{pending, certificate("universal", "active", "google", demoTime.AddDate(0, 2, 20), "example.com", "*.example.com")}
	s.Handle("GET /zones/{zone}/ssl/certificate_packs", func(r *Request) Response {
		if r.PathValue("zone") != ZoneID {
			return page(r, nil)
		}
		// Without being asked for all of them, the API gives the active ones.
		return page(r, slices.DeleteFunc(slices.Clone(packs), func(m map[string]any) bool { return m["status"] != "active" && r.URL.Query().Get("status") != "all" }))
	})

	pack := func(r *Request) map[string]any {
		if i := slices.IndexFunc(packs, func(m map[string]any) bool { return m["id"] == r.PathValue("pack") }); i >= 0 && r.PathValue("zone") == ZoneID {
			return packs[i]
		}
		return nil
	}
	noPack := Refuse(http.StatusNotFound, 1001, "Certificate pack not found")
	s.Handle("PATCH /zones/{zone}/ssl/verification/{pack}", func(r *Request) Response {
		var in struct {
			Method string `json:"validation_method"`
		}
		r.Decode(&in)
		m := pack(r)
		switch {
		case m == nil:
			return noPack
		case in.Method != "" && in.Method != "txt":
			// A zone whose DNS Cloudflare answers is validated by TXT records alone.
			return Refuse(http.StatusBadRequest, 1004, "Validation method "+in.Method+" is not available for this zone")
		case m["status"] != "active":
			m["status"] = "pending_validation"
			delete(m, "validation_errors")
		}
		return Result(map[string]any{"status": m["status"], "validation_method": m["validation_method"]})
	})
	s.Handle("PATCH /zones/{zone}/ssl/certificate_packs/{pack}", func(r *Request) Response {
		m := pack(r)
		switch {
		case m == nil:
			return noPack
		case m["status"] != "validation_timed_out":
			return Refuse(http.StatusBadRequest, 1004, "Only a certificate pack whose validation timed out can be validated again")
		}
		m["status"] = "pending_validation"
		return Result(m)
	})
	noUniversal := map[string]bool{}
	s.Handle("GET /zones/{zone}/ssl/universal/settings", func(r *Request) Response {
		return Result(map[string]any{"enabled": !noUniversal[r.PathValue("zone")]})
	})
	s.Handle("PATCH /zones/{zone}/ssl/universal/settings", func(r *Request) Response {
		in := struct {
			Enabled bool `json:"enabled"`
		}{Enabled: true}
		r.Decode(&in)
		changed := noUniversal[r.PathValue("zone")] == in.Enabled
		noUniversal[r.PathValue("zone")] = !in.Enabled
		if changed && r.PathValue("zone") == ZoneID {
			packs = slices.DeleteFunc(packs, func(m map[string]any) bool { return m["type"] == "universal" })
			if in.Enabled {
				ordered := certificate("universal", "initializing", "google", demoTime, "example.com", "*.example.com")
				ordered["certificates"] = []any{}
				packs = append(packs, ordered)
			}
		}
		return Result(map[string]any{"enabled": in.Enabled})
	})

	originCertificates(s, func() (names []string) {
		for _, z := range zones {
			names = append(names, z["name"].(string))
		}
		return names
	})

	s.HandleGraphQL("httpRequests1", traffic)
	s.HandleGraphQL("httpRequestsAdaptiveGroups", trafficGroups)
}

// zoneName is what a zone can be called.
var zoneName = regexp.MustCompile(`^([a-zA-Z0-9][-a-zA-Z0-9]*\.)+[-a-zA-Z0-9]{2,20}$`)

// choices are the values of the settings that are more than a switch.
var choices = map[string][]string{
	"cache_level": {"aggressive", "basic", "simplified"}, "h2_prioritization": {"on", "off", "custom"}, "min_tls_version": {"1.0", "1.1", "1.2", "1.3"}, "origin_max_http_version": {"1", "2"}, "polish": {"off", "lossless", "lossy"}, "pseudo_ipv4": {"off", "add_header", "overwrite_header"}, "security_level": {"off", "essentially_off", "low", "medium", "high", "under_attack"},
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
		if id == "challenge_ttl" {
			return slices.Contains([]float64{300, 900, 1800, 2700, 3600, 7200, 10800, 14400, 28800, 57600, 86400, 604800, 2592000, 31536000}, v)
		}
		return v >= 0 && v <= 31536000
	case map[string]any:
		if id == "automatic_platform_optimization" {
			// Every part of it is required.
			for _, part := range []string{"enabled", "cf", "wordpress", "wp_plugin", "hostnames", "cache_by_device_type"} {
				if v[part] == nil {
					return false
				}
			}
			return true
		}
		header, ok := v["strict_transport_security"].(map[string]any)
		age, _ := header["max_age"].(float64)
		return ok && age >= 0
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
	if strings.Contains(in.Query, "HomeTraffic") {
		return homeTraffic(in.Query, in.Variables)
	}
	layout, step := time.DateOnly, 24*time.Hour
	if strings.Contains(in.Query, "httpRequests1hGroups") {
		layout, step = time.RFC3339, time.Hour
	}
	since, err := time.Parse(layout, in.Variables["since"])
	until, err2 := time.Parse(layout, in.Variables["until"])
	if err != nil || err2 != nil {
		return graph(nil, "cannot parse filter")
	}
	points, visitors, all := []any{}, 0, 0
	for t := since; t.Before(until); t = t.Add(step) {
		n := visits(t, step)
		requests := int(n)
		all += requests
		cached := int(n * (0.64 + 0.05*math.Cos(n)))
		uniques := int(n / 9)
		visitors += uniques
		points = append(points, map[string]any{"dimensions": map[string]any{"time": t.Format(layout)}, "uniq": map[string]any{"uniques": uniques},
			"sum": map[string]any{"requests": requests, "cachedRequests": cached, "bytes": requests * 41_000, "cachedBytes": cached * 47_000, "threats": requests / 640}})
	}
	for name, parts := range trafficMaps {
		if !strings.Contains(in.Query, name) {
			continue
		}
		count := all
		if name == "browserMap" {
			// Pages are what browsers show, and the rest are the files in them.
			count /= 6
		}
		return trafficZone(map[string]any{"maps": []any{map[string]any{"sum": map[string]any{"parts": parted(count, parts)}}}})
	}
	return trafficZone(map[string]any{"total": []any{map[string]any{"uniq": map[string]any{"uniques": visitors * 2 / 3}}}, "points": points})
}

// visits is how many requests came in the hour or the day from t on.
func visits(t time.Time, step time.Duration) float64 {
	n := 118_000 * (1 + 0.12*math.Sin(float64(t.YearDay())))
	if d := t.Weekday(); d == time.Saturday || d == time.Sunday {
		n *= 0.7
	}
	if step == time.Hour {
		n *= (1 + 0.55*math.Sin(float64(t.Hour()-9)/24*2*math.Pi)) / 24
	}
	return n
}

func trafficZone(zone map[string]any) Response {
	return graph(map[string]any{"viewer": map[string]any{"zones": []any{zone}}}, "")
}

// portion is what a part of the traffic has in common, and how many of ten thousand requests are in it.
type portion struct {
	name any
	of   int
}

// trafficMaps are the parts the hourly and daily groups keep.
var trafficMaps = map[string][]portion{
	"countryMap":        {{"US", 3410}, {"DE", 1290}, {"JP", 1120}, {"GB", 860}, {"FR", 640}, {"IN", 580}, {"BR", 430}, {"CA", 390}, {"NL", 310}, {"AU", 260}, {"SG", 220}, {"XX", 170}, {"T1", 90}, {"SE", 130}, {"ES", 60}, {"PL", 40}},
	"responseStatusMap": {{200, 8020}, {304, 870}, {301, 420}, {404, 380}, {403, 160}, {499, 60}, {503, 50}, {522, 40}},
	"contentTypeMap":    {{"js", 2480}, {"html", 1930}, {"webp", 1720}, {"css", 1240}, {"json", 1180}, {"png", 620}, {"svg", 410}, {"empty", 260}, {"woff2", 160}},
	"browserMap":        {{"Chrome", 4730}, {"MobileSafari", 2110}, {"ChromeMobile", 1480}, {"Safari", 690}, {"Firefox", 480}, {"Edge", 310}, {"Unknown", 200}},
}

// trafficDimensions are the parts of single requests, of which the paths leave out those too rare to name.
var trafficDimensions = map[string][]portion{
	"clientRequestPath": {{"/", 1420}, {"/api/v1/products", 1180}, {"/assets/app.js", 960}, {"/assets/app.css", 910}, {"/products", 640}, {"/api/v1/cart", 520}, {"/images/hero.webp", 480}, {"/checkout", 210}, {"/favicon.ico", 190}, {"/wp-login.php", 120},
		{"/blog/2026/how-we-moved-our-image-pipeline-to-workers-and-what-it-cost", 90}, {"/robots.txt", 70}, {"/sitemap.xml", 40}, {"/api/v1/search", 380}, {"/account", 160}, {"/.env", 30}},
	"clientRequestHTTPHost": {{"example.com", 5310}, {"www.example.com", 2440}, {"api.example.com", 1960}, {"staging.example.com", 290}},
}

// parted is count requests as the elements of a map.
func parted(count int, parts []portion) []any {
	var out []any
	for _, p := range parts {
		out = append(out, map[string]any{"name": p.name, "count": count * p.of / 10_000})
	}
	return out
}

// trafficGroups answers the groups of single requests, which reach 31 days back and 30 at once.
func trafficGroups(r *Request) Response {
	var in struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}
	r.Decode(&in)
	since, err := time.Parse(time.RFC3339, in.Variables["since"])
	until, err2 := time.Parse(time.RFC3339, in.Variables["until"])
	switch {
	case err != nil || err2 != nil:
		return graph(nil, "error parsing args")
	case time.Since(since) > 31*24*time.Hour:
		return graph(nil, "cannot request data older than 2678400s")
	case until.Sub(since) > 30*24*time.Hour:
		return graph(nil, "query time range is too large. Time range can't be wider than 2592000s")
	}
	if strings.Contains(in.Query, "query ZoneCrawlers") || strings.Contains(in.Query, "query ZoneReferrals") {
		return crawlerGroups(in.Query, in.Variables["zone"], since, until)
	}
	all := 0.0
	for t := since; t.Before(until); t = t.Add(time.Hour) {
		all += visits(t, time.Hour)
	}
	groups := []any{}
	for name, parts := range trafficDimensions {
		if !strings.Contains(in.Query, name) {
			continue
		}
		parts = slices.Clone(parts)
		slices.SortFunc(parts, func(a, b portion) int { return b.of - a.of })
		for _, p := range parts[:min(len(parts), 15)] {
			groups = append(groups, map[string]any{"count": int(all) * p.of / 10_000, "dimensions": map[string]any{"name": p.name}})
		}
	}
	return trafficZone(map[string]any{"all": []any{map[string]any{"count": int(all)}}, "groups": groups})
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
