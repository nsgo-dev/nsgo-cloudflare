package cftest

import (
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, dnsData) }

// demoTime is when the demo's things were last changed.
var demoTime = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)

// dnsData answers the records of every zone; only the first zone has some to start with.
func dnsData(s *Server) {
	record := func(typ, name, content string, proxied bool) map[string]any {
		return map[string]any{"id": s.ID(), "type": typ, "name": name, "content": content, "proxied": proxied, "proxiable": typ == "A" || typ == "AAAA" || typ == "CNAME",
			"ttl": 1, "created_on": demoTime, "modified_on": demoTime, "comment": "", "tags": []string{}, "settings": map[string]any{}, "meta": map[string]any{}}
	}
	mx := record("MX", "example.com", "mail.example.com", false)
	mx["priority"] = 10
	srv := record("SRV", "_sip._tcp.example.com", "5 5060 sip.example.com", false)
	srv["data"] = map[string]any{"port": 5060, "priority": 10, "target": "sip.example.com", "weight": 5}
	zones := map[string][]map[string]any{ZoneID: {
		record("A", "example.com", "192.0.2.10", true),
		record("AAAA", "example.com", "2001:db8::10", true),
		record("CNAME", "www.example.com", "example.com", true),
		record("CNAME", "docs.example.com", "acme-docs.pages.dev", true),
		record("A", "staging.example.com", "192.0.2.24", false),
		mx,
		record("TXT", "example.com", "v=spf1 include:_spf.example.net ~all", false),
		srv,
	}}
	index := func(r *Request) int {
		return slices.IndexFunc(zones[r.PathValue("zone")], func(m map[string]any) bool { return m["id"] == r.PathValue("record") })
	}
	missing := Refuse(http.StatusNotFound, 81044, "Record does not exist.")
	// check is what the API would say of m among the zone's other records, nil when it takes it.
	check := func(zone string, m map[string]any) *Response {
		no := func(code int, message string) *Response { r := Refuse(http.StatusBadRequest, code, message); return &r }
		content, _ := m["content"].(string)
		ip, err := netip.ParseAddr(content)
		switch m["type"] {
		case "A":
			if err != nil || !ip.Is4() {
				return no(9005, "Content for A record must be a valid IPv4 address.")
			}
		case "AAAA":
			if err != nil || !ip.Is6() {
				return no(9006, "Content for AAAA record must be a valid IPv6 address.")
			}
		case "MX":
			if n, ok := m["priority"].(float64); ok && (n < 0 || n > 65535) {
				return no(9102, "Priority must be between 0 and 65535.")
			}
		}
		if n, ok := m["ttl"].(float64); ok && n != 1 && (n < 30 || n > 86400) {
			return no(9021, "Invalid TTL. Must be between 60 and 86400 seconds, or 1 for Automatic.")
		}
		points := func(typ any) bool { return typ == "A" || typ == "AAAA" || typ == "CNAME" }
		for _, old := range zones[zone] {
			if old["id"] == m["id"] || !strings.EqualFold(fmt.Sprint(old["name"]), fmt.Sprint(m["name"])) {
				continue
			}
			if old["type"] == m["type"] && old["content"] == m["content"] {
				return no(81058, "An identical record already exists.")
			}
			if points(old["type"]) && points(m["type"]) && (old["type"] == "CNAME" || m["type"] == "CNAME") {
				return no(81053, "An A, AAAA, or CNAME record with that host already exists.")
			}
		}
		return nil
	}

	s.Handle("GET /zones/{zone}/dns_records", func(r *Request) Response { return Page(r, zones[r.PathValue("zone")]) })
	s.Handle("POST /zones/{zone}/dns_records", func(r *Request) Response {
		m := record("A", "", "", false)
		r.Decode(&m)
		if no := check(r.PathValue("zone"), m); no != nil {
			return *no
		}
		m["proxiable"] = m["type"] == "A" || m["type"] == "AAAA" || m["type"] == "CNAME"
		zones[r.PathValue("zone")] = append(zones[r.PathValue("zone")], m)
		return Result(m)
	})
	s.Handle("GET /zones/{zone}/dns_records/{record}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		return Result(zones[r.PathValue("zone")][i])
	})
	s.Handle("PATCH /zones/{zone}/dns_records/{record}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		m := maps.Clone(zones[r.PathValue("zone")][i])
		r.Decode(&m)
		if no := check(r.PathValue("zone"), m); no != nil {
			return *no
		}
		zones[r.PathValue("zone")][i] = m
		return Result(m)
	})
	s.Handle("DELETE /zones/{zone}/dns_records/{record}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		zones[r.PathValue("zone")] = slices.Delete(zones[r.PathValue("zone")], i, i+1)
		return Result(map[string]any{"id": r.PathValue("record")})
	})
	s.Handle("GET /zones/{zone}/dns_records/export", func(r *Request) Response {
		var b strings.Builder
		for _, m := range zones[r.PathValue("zone")] {
			b.WriteString(m["name"].(string) + ".\t1\tIN\t" + m["type"].(string) + "\t" + m["content"].(string) + "\n")
		}
		return Raw("text/plain", []byte(b.String()))
	})
	s.Handle("POST /zones/{zone}/dns_records/import", func(r *Request) Response {
		added := 0
		for line := range strings.Lines(string(r.Body)) {
			f := strings.Fields(line)
			if len(f) == 5 && f[2] == "IN" {
				zones[r.PathValue("zone")] = append(zones[r.PathValue("zone")], record(f[3], strings.TrimSuffix(f[0], "."), f[4], false))
				added++
			}
		}
		return Result(map[string]any{"recs_added": added, "total_records_parsed": added})
	})
}
