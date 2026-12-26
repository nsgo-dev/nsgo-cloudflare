package cftest

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

func init() { services = append(services, balancingData) }

// balancingData answers Load Balancing: the account has bought it, with one server down, and the first zone uses it.
func balancingData(s *Server) {
	type object = map[string]any
	ids := 0
	id := func() string { ids++; return fmt.Sprintf("1b%030x", ids*7919) }
	monitor := func(description, typ, path string) object {
		m := object{"id": id(), "description": description, "type": typ, "port": 443, "interval": 60, "timeout": 5, "retries": 2, "consecutive_up": 0, "consecutive_down": 0, "created_on": demoTime, "modified_on": demoTime}
		if typ == "tcp" {
			m["method"], m["port"] = "connection_established", 5432
			return m
		}
		m["method"], m["path"], m["expected_codes"], m["expected_body"], m["follow_redirects"], m["allow_insecure"], m["probe_zone"] = "GET", path, "2xx", "", false, false, ""
		m["header"] = object{"Host": []string{"example.com"}, "X-Probe": []string{"balancer"}}
		return m
	}
	origin := func(name, address string) object {
		return object{"name": name, "address": address, "enabled": true, "weight": 1.0, "port": 0, "flatten_cname": true}
	}
	pool := func(name, description string, monitor any, origins ...object) object {
		return object{"id": id(), "name": name, "description": description, "enabled": true, "minimum_origins": 1, "monitor": monitor, "check_regions": []string{"ENAM", "WEU"}, "origins": origins, "origin_steering": object{"policy": "random"},
			"load_shedding": object{"default_percent": 0, "default_policy": "random"}, "notification_filter": nil, "notification_email": "", "created_on": demoTime, "modified_on": demoTime}
	}
	web, database := monitor("Website answers", "https", "/healthz"), monitor("Database port", "tcp", "")
	off := origin("fra-3", "192.0.2.13")
	off["enabled"], off["disabled_at"] = false, demoTime
	europe := pool("europe", "Frankfurt", web["id"], origin("fra-1", "192.0.2.11"), origin("fra-2", "192.0.2.12"), off)
	america := pool("us-east", "Ashburn", web["id"], origin("iad-1", "198.51.100.21"), origin("iad-2", "198.51.100.22"))
	spare := pool("spare", "The old server", nil, origin("spare", "spare.example.com"))
	monitors, pools := []object{web, database}, []object{europe, america, spare}
	// down are the addresses that do not answer as they should, with what Cloudflare says of it.
	down := map[string]string{"192.0.2.12": "HTTP timeout occurred"}
	balancer := func(name, steering string, pools ...any) object {
		return object{"id": id(), "name": name, "description": "", "enabled": true, "proxied": true, "ttl": 30, "default_pools": pools, "fallback_pool": pools[len(pools)-1], "region_pools": object{}, "country_pools": object{}, "pop_pools": object{}, "steering_policy": steering,
			"session_affinity": "none", "session_affinity_attributes": object{"samesite": "Auto", "secure": "Auto", "zero_downtime_failover": "none"}, "random_steering": object{"default_weight": 1}, "rules": []object{}, "created_on": demoTime, "modified_on": demoTime, "zone_name": "example.com"}
	}
	www, api := balancer("www.example.com", "off", europe["id"], america["id"]), balancer("api.example.com", "geo", europe["id"], america["id"])
	api["region_pools"], api["session_affinity"] = object{"ENAM": []any{america["id"]}, "WEU": []any{europe["id"]}}, "cookie"
	balancers := map[string][]object{ZoneID: {www, api}}

	no := func(message string) Response { return Refuse(http.StatusBadRequest, 1002, message) }
	missing := Refuse(http.StatusNotFound, 1001, "object not found")
	unpaid := Refuse(http.StatusForbidden, 1010, "Load Balancing is not enabled for this account")
	at := func(list []object, id string) int {
		return slices.IndexFunc(list, func(o object) bool { return o["id"] == id })
	}
	named := func(list []object, name any, id any) bool {
		return slices.ContainsFunc(list, func(o object) bool { return o["name"] == name && o["id"] != id })
	}
	// put has the answer say what a change left out.
	put := func(o object, r *Request) object {
		o = maps.Clone(o)
		id, created := o["id"], o["created_on"]
		r.Decode(&o)
		o["id"], o["created_on"], o["modified_on"] = id, created, demoTime
		return o
	}
	wrongPool := func(o object) string {
		name, _ := o["name"].(string)
		if !healthName.MatchString(name) {
			return "name: only alphanumeric characters, hyphens and underscores are allowed"
		}
		if named(pools, name, o["id"]) {
			return fmt.Sprintf("a pool named %q already exists", name)
		}
		if m, _ := o["monitor"].(string); m != "" && at(monitors, m) < 0 {
			return "monitor: unknown monitor"
		}
		return ""
	}
	wrongBalancer := func(zone string, o object) string {
		name, _ := o["name"].(string)
		if name != "example.com" && !strings.HasSuffix(name, ".example.com") {
			return "name: must be a hostname of the zone"
		}
		if named(balancers[zone], name, o["id"]) {
			return fmt.Sprintf("a load balancer named %q already exists", name)
		}
		list, _ := o["default_pools"].([]any)
		for _, p := range append(slices.Clone(list), o["fallback_pool"]) {
			if id, _ := p.(string); at(pools, id) < 0 {
				return "default_pools: unknown pool"
			}
		}
		return ""
	}

	s.Handle("GET /accounts/{account}/load_balancers/monitors", func(r *Request) Response { return Page(r, monitors) })
	s.Handle("POST /accounts/{account}/load_balancers/monitors", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return unpaid
		}
		m := put(object{"id": id(), "created_on": demoTime}, r)
		monitors = append(slices.Clone(monitors), m)
		return Result(m)
	})
	s.Handle("GET /accounts/{account}/load_balancers/monitors/{monitor}", func(r *Request) Response {
		if i := at(monitors, r.PathValue("monitor")); i >= 0 {
			return Result(monitors[i])
		}
		return missing
	})
	s.Handle("PATCH /accounts/{account}/load_balancers/monitors/{monitor}", func(r *Request) Response {
		i := at(monitors, r.PathValue("monitor"))
		if i < 0 {
			return missing
		}
		monitors = slices.Clone(monitors)
		monitors[i] = put(monitors[i], r)
		return Result(monitors[i])
	})
	s.Handle("DELETE /accounts/{account}/load_balancers/monitors/{monitor}", func(r *Request) Response {
		i := at(monitors, r.PathValue("monitor"))
		if i < 0 {
			return missing
		}
		for _, p := range pools {
			if p["monitor"] == monitors[i]["id"] {
				return no(fmt.Sprintf("monitor is in use by the pool %v", p["name"]))
			}
		}
		monitors = slices.Delete(slices.Clone(monitors), i, i+1)
		return Result(object{"id": r.PathValue("monitor")})
	})

	s.Handle("GET /accounts/{account}/load_balancers/pools", func(r *Request) Response { return Page(r, pools) })
	s.Handle("POST /accounts/{account}/load_balancers/pools", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return unpaid
		}
		p := put(object{"id": id(), "enabled": true, "minimum_origins": 1, "created_on": demoTime}, r)
		if why := wrongPool(p); why != "" {
			return no(why)
		}
		pools = append(slices.Clone(pools), p)
		return Result(p)
	})
	s.Handle("GET /accounts/{account}/load_balancers/pools/{pool}", func(r *Request) Response {
		if i := at(pools, r.PathValue("pool")); i >= 0 {
			return Result(pools[i])
		}
		return missing
	})
	s.Handle("PATCH /accounts/{account}/load_balancers/pools/{pool}", func(r *Request) Response {
		i := at(pools, r.PathValue("pool"))
		if i < 0 {
			return missing
		}
		p := put(pools[i], r)
		if why := wrongPool(p); why != "" {
			return no(why)
		}
		pools = slices.Clone(pools)
		pools[i] = p
		return Result(p)
	})
	s.Handle("DELETE /accounts/{account}/load_balancers/pools/{pool}", func(r *Request) Response {
		i := at(pools, r.PathValue("pool"))
		if i < 0 {
			return missing
		}
		var users []string
		for _, b := range balancers[ZoneID] {
			if strings.Contains(fmt.Sprint(b["default_pools"], b["fallback_pool"], b["region_pools"]), r.PathValue("pool")) {
				users = append(users, fmt.Sprint(b["name"]))
			}
		}
		if len(users) > 0 {
			return no("pool is in use by the load balancers " + strings.Join(users, ", "))
		}
		pools = slices.Delete(slices.Clone(pools), i, i+1)
		return Result(object{"id": r.PathValue("pool")})
	})
	s.Handle("GET /accounts/{account}/load_balancers/pools/{pool}/health", func(r *Request) Response {
		i := at(pools, r.PathValue("pool"))
		if i < 0 {
			return missing
		}
		// Decoded, since a change leaves what JSON makes of a list.
		var p struct {
			Origins []struct {
				Address string
				Enabled bool
			}
		}
		text, _ := json.Marshal(pools[i])
		_ = json.Unmarshal(text, &p)
		regions := object{}
		for n, place := range []string{"Ashburn, VA, US", "Frankfurt, DE", "Amsterdam, NL"} {
			origins, well := []object{}, false
			for k, o := range p.Origins {
				if !o.Enabled {
					continue
				}
				found := object{"healthy": true, "rtt": fmt.Sprintf("%d.4ms", 18+9*n+4*k), "failure_reason": "No failures", "response_code": 200}
				if why := down[o.Address]; why != "" {
					found = object{"healthy": false, "rtt": "0s", "failure_reason": why, "response_code": 0}
				} else {
					well = true
				}
				origins = append(origins, object{o.Address: found})
			}
			regions[place] = object{"healthy": well, "origins": origins}
		}
		return Result(object{"pool_id": pools[i]["id"], "pop_health": regions})
	})

	s.Handle("GET /zones/{zone}/load_balancers", func(r *Request) Response { return Page(r, balancers[r.PathValue("zone")]) })
	s.Handle("POST /zones/{zone}/load_balancers", func(r *Request) Response {
		zone := r.PathValue("zone")
		b := put(object{"id": id(), "enabled": true, "created_on": demoTime}, r)
		if why := wrongBalancer(zone, b); why != "" {
			return no(why)
		}
		balancers[zone] = append(slices.Clone(balancers[zone]), b)
		return Result(b)
	})
	s.Handle("GET /zones/{zone}/load_balancers/{balancer}", func(r *Request) Response {
		list := balancers[r.PathValue("zone")]
		if i := at(list, r.PathValue("balancer")); i >= 0 {
			return Result(list[i])
		}
		return missing
	})
	s.Handle("PATCH /zones/{zone}/load_balancers/{balancer}", func(r *Request) Response {
		zone := r.PathValue("zone")
		i := at(balancers[zone], r.PathValue("balancer"))
		if i < 0 {
			return missing
		}
		b := put(balancers[zone][i], r)
		if why := wrongBalancer(zone, b); why != "" {
			return no(why)
		}
		balancers[zone] = slices.Clone(balancers[zone])
		balancers[zone][i] = b
		return Result(b)
	})
	s.Handle("DELETE /zones/{zone}/load_balancers/{balancer}", func(r *Request) Response {
		zone := r.PathValue("zone")
		i := at(balancers[zone], r.PathValue("balancer"))
		if i < 0 {
			return missing
		}
		balancers[zone] = slices.Delete(slices.Clone(balancers[zone]), i, i+1)
		return Result(object{"id": r.PathValue("balancer")})
	})
}
