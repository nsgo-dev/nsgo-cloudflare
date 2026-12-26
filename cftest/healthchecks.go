package cftest

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
)

func init() { services = append(services, healthData) }

var healthName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// healthData answers the zones' health checks: the first zone has one of each state, and the others have the free plan, which has none.
func healthData(s *Server) {
	type object = map[string]any
	usual := map[string]int{"HTTPS": 443, "HTTP": 80, "TCP": 80}
	check := func(name, typ, address, status string) object {
		h := object{"id": s.ID(), "name": name, "description": "", "address": address, "type": typ, "check_regions": []string{"WNAM"}, "interval": 60, "timeout": 5, "retries": 2, "consecutive_fails": 1, "consecutive_successes": 1, "suspended": false,
			"status": status, "failure_reason": "", "created_on": demoTime, "modified_on": demoTime, "http_config": nil, "tcp_config": nil}
		if typ == "TCP" {
			h["tcp_config"] = object{"method": "connection_established", "port": 22}
		} else {
			h["http_config"] = object{"method": "GET", "path": "/", "port": usual[typ], "expected_codes": []string{"200"}, "expected_body": "", "follow_redirects": false, "allow_insecure": false, "header": object{"Host": []string{"example.com"}}}
		}
		return h
	}
	api := check("api-origin", "HTTPS", "192.0.2.10", "unhealthy")
	api["description"], api["failure_reason"], api["check_regions"] = "The server behind api.example.com", "Response code mismatch error", []string{"WEU", "ENAM"}
	api["http_config"].(object)["path"] = "/healthz"
	backup := check("backup-origin", "HTTP", "backup.example.com", "suspended")
	backup["suspended"] = true
	zones := map[string][]object{ZoneID: {check("web-origin", "HTTPS", "origin.example.com", "healthy"), api, check("bastion", "TCP", "192.0.2.24", "healthy"), backup}}
	missing := Refuse(http.StatusNotFound, 1002, "health check not found")
	index := func(r *Request) int {
		return slices.IndexFunc(zones[r.PathValue("zone")], func(h object) bool { return h["id"] == r.PathValue("check") })
	}
	wrong := func(zone string, h object) *Response {
		no := func(message string) *Response { r := Refuse(http.StatusBadRequest, 1002, message); return &r }
		name, _ := h["name"].(string)
		if !healthName.MatchString(name) {
			return no("invalid name: only alphanumeric characters, hyphens and underscores are allowed")
		}
		if address, _ := h["address"].(string); address == "" {
			return no("address is required")
		}
		if slices.ContainsFunc(zones[zone], func(o object) bool { return o["name"] == name && o["id"] != h["id"] }) {
			return no(fmt.Sprintf("a health check named %q already exists", name))
		}
		return nil
	}
	settle := func(h object) {
		for _, part := range []string{"http_config", "tcp_config"} {
			if of, _ := h[part].(object); of != nil && of["port"] == nil {
				of["port"] = usual[fmt.Sprint(h["type"])]
			}
		}
		h["status"], h["failure_reason"] = "unknown", ""
		if h["suspended"] == true {
			h["status"] = "suspended"
		}
	}
	s.Handle("GET /zones/{zone}/healthchecks", func(r *Request) Response { return Page(r, zones[r.PathValue("zone")]) })
	s.Handle("POST /zones/{zone}/healthchecks", func(r *Request) Response {
		zone := r.PathValue("zone")
		if zone != ZoneID {
			return Refuse(http.StatusForbidden, 1005, "health checks quota exceeded: this zone can have 0")
		}
		h := check("", "HTTP", "", "unknown")
		r.Decode(&h)
		if no := wrong(zone, h); no != nil {
			return *no
		}
		settle(h)
		zones[zone] = append(zones[zone], h)
		return Result(h)
	})
	s.Handle("GET /zones/{zone}/healthchecks/{check}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		return Result(zones[r.PathValue("zone")][i])
	})
	s.Handle("PUT /zones/{zone}/healthchecks/{check}", func(r *Request) Response {
		i, zone := index(r), r.PathValue("zone")
		if i < 0 {
			return missing
		}
		h := object{"http_config": nil, "tcp_config": nil, "suspended": false}
		r.Decode(&h)
		old := zones[zone][i]
		h["id"], h["created_on"], h["modified_on"] = old["id"], old["created_on"], demoTime
		if no := wrong(zone, h); no != nil {
			return *no
		}
		settle(h)
		zones[zone] = slices.Clone(zones[zone])
		zones[zone][i] = maps.Clone(h)
		return Result(h)
	})
	s.Handle("DELETE /zones/{zone}/healthchecks/{check}", func(r *Request) Response {
		i, zone := index(r), r.PathValue("zone")
		if i < 0 {
			return missing
		}
		zones[zone] = slices.Delete(slices.Clone(zones[zone]), i, i+1)
		return Result(object{"id": r.PathValue("check")})
	})
}
