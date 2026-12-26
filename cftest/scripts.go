package cftest

import (
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, scriptsData) }

// scriptsData answers the scripts that Cloudflare saw on the zones' pages. Only the first zone has it look for them.
func scriptsData(s *Server) {
	type object = map[string]any
	script := func(id, address, status string, seen time.Duration, pages []string, more object) object {
		o := object{"id": id, "url": address, "host": "example.com", "status": status, "added_at": demoTime.AddDate(0, 0, -29), "first_seen_at": demoTime.AddDate(0, 0, -29), "last_seen_at": demoTime.Add(-seen), "first_page_url": pages[0], "page_urls": pages,
			"domain_reported_malicious": false, "url_reported_malicious": false, "url_contains_cdn_cgi_path": false, "hash": strings.Repeat(id, 2), "js_integrity_score": nil, "malware_score": nil, "magecart_score": nil, "cryptomining_score": nil, "fetched_at": nil}
		for k, v := range more {
			o[k] = v
		}
		return o
	}
	scripts := map[string][]object{ZoneID: {
		script("0a4c8f13b7e94d26a5f1c3d7e9b20814", "https://static.example.com/app.js", "active", 4*time.Minute, []string{"https://example.com/", "https://example.com/blog"}, object{"js_integrity_score": 97, "malware_score": 98, "magecart_score": 97, "cryptomining_score": 99}),
		script("1b5d9024c8fa4e37b602d4e8fac31925", "https://cdn.example.net/checkout.js", "active", 26*time.Minute, []string{"https://example.com/checkout"}, object{"js_integrity_score": 4, "malware_score": 31, "magecart_score": 3, "cryptomining_score": 88, "url_reported_malicious": true, "malicious_url_categories": []string{"Malware"}}),
		script("2c6ea135d90b4f48c713e5f90bd42a36", "https://widgets.example.org/chat.js", "infrequent", 9*24*time.Hour, []string{"https://example.com/help"}, nil),
		script("3d7fb246ea1c4059d824f60a1ce53b47", "https://metrics.example.org/v1/beacon.js", "inactive", 21*24*time.Hour, []string{"https://example.com/"}, nil),
	}}
	s.Handle("GET /zones/{zone}/page_shield", func(r *Request) Response {
		return Result(object{"enabled": r.PathValue("zone") == ZoneID, "updated_at": demoTime, "use_cloudflare_reporting_endpoint": true, "use_connection_url_path": false})
	})
	s.Handle("GET /zones/{zone}/page_shield/scripts", func(r *Request) Response {
		status := r.URL.Query().Get("status")
		if status == "" {
			status = "active"
		}
		list := slices.DeleteFunc(slices.Clone(scripts[r.PathValue("zone")]), func(o object) bool { return !slices.Contains(strings.Split(status, ","), o["status"].(string)) })
		if r.URL.Query().Get("prioritize_malicious") == "true" {
			slices.SortStableFunc(list, func(a, b object) int {
				rank := func(o object) int {
					if o["url_reported_malicious"] == true {
						return 0
					}
					return 1
				}
				return rank(a) - rank(b)
			})
		}
		return Page(r, list)
	})
}
