package cftest

import (
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, k2Data) }

// K2StreamID is the demo's K2 stream orders, which has subscriptions.
const K2StreamID = "241fa65b438a4d539a19371f58bfdae0"

// k2Data answers the account's K2 streams. The guide says what they take and not with which words they refuse the rest, so those are the demo's own.
func k2Data(s *Server) {
	type object = map[string]any
	var list []object
	add := func(id, name string, keep int, http, worker object, age time.Duration) object {
		o := object{"id": id, "name": name, "retention_seconds": keep, "endpoint": "https://" + id + ".k2.cloudflarestorage.com", "http": http, "worker_binding": worker, "created_at": demoTime.Add(-age), "modified_at": demoTime.Add(-age / 4)}
		list = append(list, o)
		return o
	}
	on, off := object{"enabled": true}, object{"enabled": false}
	const day = 24 * time.Hour
	add(K2StreamID, "orders", 604800, object{"enabled": true, "authentication": true, "cors": object{"origins": []string{}}}, on, 50*day)
	add("7c1e5a90d2f34b6e8a07c9d1e2f3a4b5", "page_views", 86400, object{"enabled": true, "authentication": false, "cors": object{"origins": []string{"https://example.com", "https://shop.example.com"}}}, off, 21*day)
	add("9e2f6ba1e3054c7f9b18dae2f3a4b5c6", "audit", 2592000, off, on, 8*day)
	reader := func(id, name, from string, lag object, age time.Duration) object {
		return object{"id": id, "name": name, "start_at": object{"type": from}, "lag": lag, "created_at": demoTime.Add(-age), "modified_at": demoTime.Add(-age)}
	}
	readers := map[string][]object{K2StreamID: {
		reader("0f1e2d3c4b5a69788796a5b4c3d2e1f0", "warehouse", "earliest", object{"status": "available", "records": "0"}, 49*day),
		reader("1a2b3c4d5e6f708192a3b4c5d6e7f809", "invoices", "latest", object{"status": "available", "records": "1284"}, 30*day),
		reader("2b3c4d5e6f708192a3b4c5d6e7f8091a", "fraud_check", "latest", object{"status": "unavailable", "records": nil}, 2*day),
	}}

	refuse := func(message string) *Response {
		r := Refuse(http.StatusBadRequest, 10001, message)
		return &r
	}
	name := regexp.MustCompile(`^[A-Za-z0-9_]{1,128}$`)
	type input struct {
		Name string
		Keep *int `json:"retention_seconds"`
		HTTP *struct {
			Enabled bool
			CORS    *struct{ Origins []string }
		}
		Worker *struct{ Enabled bool } `json:"worker_binding"`
	}
	check := func(r *Request, o object) *Response {
		var in input
		if json.Unmarshal(r.Body, &in) != nil {
			return refuse("Invalid request body")
		}
		if in.Keep != nil && (*in.Keep < 3600 || *in.Keep > 2592000) {
			return refuse("retention_seconds must be between 3600 and 2592000")
		}
		if in.HTTP != nil && in.HTTP.CORS != nil {
			for i, origin := range in.HTTP.CORS.Origins {
				bare := strings.TrimPrefix(strings.TrimPrefix(origin, "https://"), "http://")
				if len(in.HTTP.CORS.Origins) > 5 || slices.Contains(in.HTTP.CORS.Origins[:i], origin) || origin == "*" && len(in.HTTP.CORS.Origins) > 1 || origin != "*" && (bare == origin || strings.ContainsAny(bare, "/?#@*")) {
					return refuse("Invalid CORS origins")
				}
			}
		}
		var fields object
		r.Decode(&fields)
		for _, key := range []string{"retention_seconds", "http", "worker_binding"} {
			if v, ok := fields[key]; ok {
				o[key] = v
			}
		}
		enabled := func(v any) bool {
			m, _ := v.(object)
			return m["enabled"] == true
		}
		if !enabled(o["http"]) && !enabled(o["worker_binding"]) {
			return refuse("At least one input must be enabled")
		}
		return nil
	}
	copied := func(o object) object {
		c := object{}
		for k, v := range o {
			c[k] = v
		}
		return c
	}
	const all, one = "/accounts/{account}/k2/streams", "/accounts/{account}/k2/streams/{stream}"
	find := func(r *Request) int {
		return slices.IndexFunc(list, func(o object) bool { return r.PathValue("account") == AccountID && o["id"] == r.PathValue("stream") })
	}
	missing := Refuse(http.StatusNotFound, 10200, "Stream not found")
	s.Handle("GET "+all, func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Page(r, []object{})
		}
		return Page(r, list)
	})
	s.Handle("POST "+all, func(r *Request) Response {
		var in input
		r.Decode(&in)
		if !name.MatchString(in.Name) {
			return *refuse("Invalid stream name")
		}
		if slices.ContainsFunc(list, func(o object) bool { return strings.EqualFold(o["name"].(string), in.Name) }) {
			return Refuse(http.StatusConflict, 10201, "A stream with this name already exists")
		}
		made := object{"retention_seconds": 604800, "http": off, "worker_binding": on}
		if no := check(r, made); no != nil {
			return *no
		}
		o := add(s.ID(), in.Name, 0, off, on, 0)
		for k, v := range made {
			o[k] = v
		}
		o["created_at"], o["modified_at"] = time.Now().UTC(), time.Now().UTC()
		return Result(o)
	})
	s.Handle("GET "+one, func(r *Request) Response {
		if i := find(r); i >= 0 {
			return Result(list[i])
		}
		return missing
	})
	s.Handle("PATCH "+one, func(r *Request) Response {
		i := find(r)
		if i < 0 {
			return missing
		}
		next := copied(list[i])
		if no := check(r, next); no != nil {
			return *no
		}
		next["modified_at"] = time.Now().UTC()
		list[i] = next
		return Result(next)
	})
	s.Handle("DELETE "+one, func(r *Request) Response {
		if i := find(r); i >= 0 {
			list = slices.Delete(list, i, i+1)
		}
		return Result(nil)
	})
	s.Handle("GET "+one+"/subscriptions", func(r *Request) Response {
		if find(r) < 0 {
			return missing
		}
		return Result(append([]object{}, readers[r.PathValue("stream")]...))
	})
}
