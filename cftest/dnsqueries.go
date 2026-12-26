package cftest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, dnsQueriesData, dnsSettingsData) }

// dnsQueriesData answers how many DNS queries a zone got: the first one's are busy by day and calm by night, and the others got none.
func dnsQueriesData(s *Server) {
	type asked struct {
		name, typ, answer string
		hourly            float64
	}
	all := []asked{
		{"example.com", "A", "NOERROR", 860}, {"example.com", "AAAA", "NOERROR", 540}, {"example.com", "HTTPS", "NOERROR", 410}, {"www.example.com", "A", "NOERROR", 720}, {"www.example.com", "AAAA", "NOERROR", 450}, {"docs.example.com", "A", "NOERROR", 190},
		{"example.com", "MX", "NOERROR", 75}, {"example.com", "TXT", "NOERROR", 62}, {"example.com", "NS", "NOERROR", 31}, {"staging.example.com", "A", "NOERROR", 24}, {"_dmarc.example.com", "TXT", "NXDOMAIN", 58}, {"wpad.example.com", "A", "NXDOMAIN", 44}, {"old-shop.example.com", "A", "NXDOMAIN", 17},
		{"example.com", "ANY", "REFUSED", 6}, {"api.example.com", "A", "SERVFAIL", 3},
	}
	for i := range 50 {
		all = append(all, asked{fmt.Sprintf("host-%02d.example.com", i+1), "A", "NXDOMAIN", 9 - float64(i)/8})
	}
	s.HandleGraphQL("dnsAnalyticsAdaptiveGroups", func(r *Request) Response {
		var in struct {
			Query     string
			Variables struct{ Zone, From, To, QueryName, QueryType, ResponseCode string }
		}
		r.Decode(&in)
		v := in.Variables
		from, _ := time.Parse(time.RFC3339, v.From)
		to, _ := time.Parse(time.RFC3339, v.To)
		_, dimensions, _ := strings.Cut(in.Query, "dimensions {")
		is := func(want, value string) bool { return want == "" || want == value }
		groups, at := []map[string]any{}, map[string]map[string]any{}
		for hour := from.Truncate(time.Hour); v.Zone == ZoneID && !hour.After(to); hour = hour.Add(time.Hour) {
			shape := 0.55 + 0.35*math.Sin(float64(hour.Hour()-9)*math.Pi/12) + 0.1*float64(hour.Hour()*7%10)/10
			for _, a := range all {
				if !is(v.QueryName, a.name) || !is(v.QueryType, a.typ) || !is(v.ResponseCode, a.answer) {
					continue
				}
				d := map[string]any{}
				for _, name := range strings.Fields(dimensions) {
					switch name {
					case "datetimeHour":
						d["time"] = hour.Format(time.RFC3339)
					case "date":
						d["time"] = hour.Format(time.DateOnly)
					case "queryName":
						d[name] = a.name
					case "queryType":
						d[name] = a.typ
					case "responseCode":
						d[name] = a.answer
					}
				}
				key := fmt.Sprint(d)
				if at[key] == nil {
					at[key] = map[string]any{"count": 0, "dimensions": d}
					groups = append(groups, at[key])
				}
				at[key]["count"] = at[key]["count"].(int) + int(math.Ceil(a.hourly*shape))
			}
		}
		slices.SortStableFunc(groups, func(a, b map[string]any) int { return cmp.Compare(b["count"].(int), a["count"].(int)) })
		if m := regexp.MustCompile(`limit: (\d+)`).FindStringSubmatch(in.Query); m != nil {
			limit, _ := strconv.Atoi(m[1])
			groups = groups[:min(len(groups), limit)]
		}
		return trafficZone(map[string]any{"groups": groups})
	})
}

// dnsSettingsData answers how Cloudflare answers for each zone as a whole. Only the first zone has a paid plan.
func dnsSettingsData(s *Server) {
	zones := map[string]map[string]any{}
	settings := func(zone string) map[string]any {
		if zones[zone] == nil {
			zones[zone] = map[string]any{"flatten_all_cnames": false, "foundation_dns": false, "internal_dns": map[string]any{"reference_zone_id": nil}, "multi_provider": false, "nameservers": map[string]any{"type": "cloudflare.standard"}, "ns_ttl": 86400, "secondary_overrides": false, "zone_mode": "standard",
				"soa": map[string]any{"expire": 604800, "min_ttl": 1800, "mname": nil, "refresh": 10000, "retry": 2400, "rname": "dns.cloudflare.com", "ttl": 3600}}
		}
		return zones[zone]
	}
	s.Handle("GET /zones/{zone}/dns_settings", func(r *Request) Response { return Result(settings(r.PathValue("zone"))) })
	s.Handle("PATCH /zones/{zone}/dns_settings", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in map[string]json.RawMessage
		r.Decode(&in)
		if string(in["flatten_all_cnames"]) == "true" && zone != ZoneID {
			return Refuse(http.StatusBadRequest, 1004, "Flattening all CNAME records is not available on this plan.")
		}
		now := settings(zone)
		r.Decode(&now)
		return Result(now)
	})
}
