package cftest

import (
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

func init() { services = append(services, waitingRoomsData) }

var roomName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// waitingRoomsData answers the zones' waiting rooms. The first zone has two, and those with the free plan can have none. Cloudflare does not document how it words what it refuses.
func waitingRoomsData(s *Server) {
	type object = map[string]any
	room := func(id, name, host, path string, active, fresh int, more object) object {
		r := object{"id": id, "name": name, "description": "", "host": host, "path": path, "total_active_users": active, "new_users_per_minute": fresh, "session_duration": 5, "queue_all": false, "suspended": false, "queueing_method": "fifo", "queueing_status_code": 200,
			"disable_session_renewal": false, "json_response_enabled": false, "default_template_language": "en-US", "custom_page_html": "", "cookie_suffix": "", "cookie_attributes": object{"samesite": "auto", "secure": "auto"}, "additional_routes": []any{}, "enabled_origin_commands": []any{},
			"turnstile_mode": "invisible", "turnstile_action": "log", "next_event_prequeue_start_time": nil, "next_event_start_time": nil, "created_on": demoTime, "modified_on": demoTime}
		maps.Copy(r, more)
		return r
	}
	zones := map[string][]object{ZoneID: {
		room("5f0c2a7e91d84b36a8e4d1f70b926c83", "spring_sale", "shop.example.com", "/sale", 5000, 1200, object{"description": "Before the doors open", "default_template_language": "ja-JP"}),
		room("6a1d3b8fa2e95c47b9f5e2081ca37d94", "tickets", "example.com", "/tickets", 800, 300, object{"queue_all": true, "suspended": true}),
	}}
	missing := Refuse(http.StatusNotFound, 1001, "waiting room not found")
	index := func(r *Request) int {
		return slices.IndexFunc(zones[r.PathValue("zone")], func(o object) bool { return o["id"] == r.PathValue("room") })
	}
	wrong := func(zone string, r object) *Response {
		no := func(message string) *Response { r := Refuse(http.StatusBadRequest, 1002, message); return &r }
		number := func(name string) float64 {
			switch n := r[name].(type) {
			case float64:
				return n
			case int:
				return float64(n)
			}
			return 0
		}
		name, _ := r["name"].(string)
		host, _ := r["host"].(string)
		path, _ := r["path"].(string)
		switch active, fresh := number("total_active_users"), number("new_users_per_minute"); {
		case !roomName.MatchString(name):
			return no("name: only alphanumeric characters, hyphens and underscores are allowed")
		case host == "" || !strings.HasPrefix(path, "/"):
			return no("host and path: a host and a path that begins with / are required")
		case active < 200 || fresh < 200 || fresh > active:
			return no("new_users_per_minute and total_active_users: must be 200 or more, with no more new users than active ones")
		}
		for _, o := range zones[zone] {
			if o["id"] == r["id"] {
				continue
			}
			if o["name"] == name {
				return no(fmt.Sprintf("a waiting room named %q already exists", name))
			}
			if o["host"] == host && o["path"] == path {
				return no("another waiting room covers this host and path")
			}
		}
		return nil
	}
	s.Handle("GET /zones/{zone}/waiting_rooms", func(r *Request) Response { return Page(r, zones[r.PathValue("zone")]) })
	s.Handle("POST /zones/{zone}/waiting_rooms", func(r *Request) Response {
		zone := r.PathValue("zone")
		if s.plan(zone) == "free" {
			return Refuse(http.StatusForbidden, 1003, "waiting rooms are not available on this plan")
		}
		made := room(s.ID(), "", "", "/", 0, 0, nil)
		r.Decode(&made)
		if no := wrong(zone, made); no != nil {
			return *no
		}
		zones[zone] = append(zones[zone], made)
		return Result(made)
	})
	s.Handle("GET /zones/{zone}/waiting_rooms/{room}", func(r *Request) Response {
		if i := index(r); i >= 0 {
			return Result(zones[r.PathValue("zone")][i])
		}
		return missing
	})
	s.Handle("PATCH /zones/{zone}/waiting_rooms/{room}", func(r *Request) Response {
		i, zone := index(r), r.PathValue("zone")
		if i < 0 {
			return missing
		}
		next := maps.Clone(zones[zone][i])
		r.Decode(&next)
		if no := wrong(zone, next); no != nil {
			return *no
		}
		zones[zone][i] = next
		return Result(next)
	})
	s.Handle("DELETE /zones/{zone}/waiting_rooms/{room}", func(r *Request) Response {
		i, zone := index(r), r.PathValue("zone")
		if i < 0 {
			return missing
		}
		zones[zone] = slices.Delete(zones[zone], i, i+1)
		return Result(object{"id": r.PathValue("room")})
	})
}
