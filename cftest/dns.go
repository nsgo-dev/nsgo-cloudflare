package cftest

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"mime"
	"mime/multipart"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, dnsData, dnssecData) }

// demoTime is when the demo's things were last changed.
var demoTime = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)

// structures are the types whose records have data: what has to be in it, in the order that format writes it as the record's content.
var structures = map[string]*struct {
	keys   []string
	format string
}{
	"CAA":    {[]string{"flags", "tag", "value"}, "%v %v %q"},
	"SRV":    {[]string{"weight", "port", "target"}, "%v %v %v"},
	"HTTPS":  {[]string{"priority", "target", "value"}, "%v %v %v"},
	"SVCB":   {[]string{"priority", "target", "value"}, "%v %v %v"},
	"TLSA":   {[]string{"usage", "selector", "matching_type", "certificate"}, "%v %v %v %v"},
	"SMIMEA": {[]string{"usage", "selector", "matching_type", "certificate"}, "%v %v %v %v"},
	"DS":     {[]string{"key_tag", "algorithm", "digest_type", "digest"}, "%v %v %v %v"},
	"DNSKEY": {[]string{"flags", "protocol", "algorithm", "public_key"}, "%v %v %v %v"},
	"SSHFP":  {[]string{"algorithm", "type", "fingerprint"}, "%v %v %v"},
	"URI":    {[]string{"weight", "target"}, "%v %q"},
	"NAPTR":  {[]string{"order", "preference", "flags", "service", "regex", "replacement"}, "%v %v %q %q %q %v"},
	"CERT":   {[]string{"type", "key_tag", "algorithm", "certificate"}, "%v %v %v %v"},
	"LOC": {[]string{"lat_degrees", "lat_minutes", "lat_seconds", "lat_direction", "long_degrees", "long_minutes", "long_seconds", "long_direction", "altitude", "size", "precision_horz", "precision_vert"},
		"IN LOC %v %v %v %v %v %v %v %v %vm %vm %vm %vm"},
}

// dnsData answers the records of every zone; only the first zone has some to start with.
func dnsData(s *Server) {
	record := func(typ, name, content string, proxied bool) map[string]any {
		return map[string]any{"id": s.ID(), "type": typ, "name": name, "content": content, "proxied": proxied, "proxiable": typ == "A" || typ == "AAAA" || typ == "CNAME",
			"ttl": 1, "created_on": demoTime, "modified_on": demoTime, "comment": "", "tags": []string{}, "settings": map[string]any{}, "meta": map[string]any{}}
	}
	mx := record("MX", "example.com", "mail.example.com", false)
	mx["priority"] = 10
	srv := record("SRV", "_sip._tcp.example.com", "5 5060 sip.example.com", false)
	srv["priority"], srv["data"] = 10, map[string]any{"port": 5060, "priority": 10, "target": "sip.example.com", "weight": 5}
	caa := record("CAA", "example.com", `0 issue "letsencrypt.org"`, false)
	caa["data"] = map[string]any{"flags": 0, "tag": "issue", "value": "letsencrypt.org"}
	staging := record("A", "staging.example.com", "192.0.2.24", false)
	staging["tags"] = []string{"team:web", "temporary"}
	zones := map[string][]map[string]any{ZoneID: {
		record("A", "example.com", "192.0.2.10", true),
		record("AAAA", "example.com", "2001:db8::10", true),
		record("CNAME", "www.example.com", "example.com", true),
		record("CNAME", "docs.example.com", "acme-docs.pages.dev", true),
		staging,
		mx,
		record("TXT", "example.com", "v=spf1 include:_spf.example.net ~all", false),
		srv,
		caa,
	}}
	index := func(r *Request) int {
		return slices.IndexFunc(zones[r.PathValue("zone")], func(m map[string]any) bool { return m["id"] == r.PathValue("record") })
	}
	missing := Refuse(http.StatusNotFound, 81044, "Record does not exist.")
	// check is what the API would say of m among the zone's other records, nil when it takes it.
	check := func(zone string, m map[string]any) *Response {
		no := func(code int, message string) *Response { r := Refuse(http.StatusBadRequest, code, message); return &r }
		if parts := structures[fmt.Sprint(m["type"])]; parts != nil {
			data, _ := m["data"].(map[string]any)
			said := make([]any, len(parts.keys))
			for i, key := range parts.keys {
				v, ok := data[key]
				if !ok {
					return no(9101, key+" is a required data field.")
				}
				said[i] = v
			}
			// Cloudflare writes the content, which what is sent as such does not change.
			m["content"] = strings.TrimSpace(fmt.Sprintf(parts.format, said...))
			if m["type"] == "SRV" {
				m["priority"] = data["priority"]
				if target := fmt.Sprint(data["target"]); !strings.Contains(target, ".") || strings.ContainsAny(target, " /:") {
					return no(9101, "Invalid SRV target. Target must be a hostname")
				}
			}
		} else {
			delete(m, "data")
		}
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
		case "MX", "URI":
			if n, ok := m["priority"].(float64); ok && (n < 0 || n > 65535) {
				return no(9102, "Priority must be between 0 and 65535.")
			}
		}
		if n, ok := m["ttl"].(float64); ok && n != 1 && (n < 30 || n > 86400) {
			return no(9021, "Invalid TTL. Must be between 60 and 86400 seconds, or 1 for Automatic.")
		}
		// Only the demo's first zone has a paid plan.
		paid := zone == ZoneID
		tags, _ := m["tags"].([]any)
		if quota := map[bool]int{true: 20}[paid]; len(tags) > quota {
			return no(9300, fmt.Sprintf("DNS record has %d tags, exceeding the quota of %d.", len(tags), quota))
		}
		if settings, _ := m["settings"].(map[string]any); settings["flatten_cname"] == true && !paid {
			return no(9301, "CNAME flattening of single records is not available on this plan.")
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
	s.Handle("POST /zones/{zone}/dns_records/batch", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in struct{ Deletes, Patches, Posts, Puts []map[string]any }
		r.Decode(&in)
		if n, most := len(in.Deletes)+len(in.Patches)+len(in.Posts)+len(in.Puts), map[bool]int{true: 3500, false: 200}[zone == ZoneID]; n > most {
			return Refuse(http.StatusBadRequest, 9205, fmt.Sprintf("Batch has %d operations, exceeding the limit of %d.", n, most))
		}
		before, deleted, patched, put, posted := slices.Clone(zones[zone]), []map[string]any{}, []map[string]any{}, []map[string]any{}, []map[string]any{}
		no := func(why Response) Response {
			zones[zone] = before
			return why
		}
		at := func(one map[string]any) int {
			return slices.IndexFunc(zones[zone], func(m map[string]any) bool { return m["id"] == one["id"] })
		}
		for _, one := range in.Deletes {
			i := at(one)
			if i < 0 {
				return no(missing)
			}
			deleted = append(deleted, zones[zone][i])
			zones[zone] = slices.Delete(slices.Clone(zones[zone]), i, i+1)
		}
		change := func(one map[string]any, whole bool) *Response {
			i := at(one)
			if i < 0 {
				return &missing
			}
			full := record("A", "", "", false)
			if !whole {
				full = maps.Clone(zones[zone][i])
			}
			maps.Copy(full, one)
			if why := check(zone, full); why != nil {
				return why
			}
			zones[zone] = slices.Clone(zones[zone])
			zones[zone][i] = full
			return nil
		}
		for _, one := range in.Patches {
			if why := change(one, false); why != nil {
				return no(*why)
			}
			patched = append(patched, zones[zone][at(one)])
		}
		for _, one := range in.Puts {
			if why := change(one, true); why != nil {
				return no(*why)
			}
			put = append(put, zones[zone][at(one)])
		}
		for _, one := range in.Posts {
			full := record("A", "", "", false)
			maps.Copy(full, one)
			if why := check(zone, full); why != nil {
				return no(*why)
			}
			zones[zone] = append(slices.Clone(zones[zone]), full)
			posted = append(posted, full)
		}
		return Result(map[string]any{"deletes": deleted, "patches": patched, "puts": put, "posts": posted})
	})
	s.Handle("GET /zones/{zone}/dns_records/export", func(r *Request) Response {
		var b strings.Builder
		for _, m := range zones[r.PathValue("zone")] {
			b.WriteString(m["name"].(string) + ".\t1\tIN\t" + m["type"].(string) + "\t" + m["content"].(string) + "\n")
		}
		return Raw("text/plain", []byte(b.String()))
	})
	s.Handle("POST /zones/{zone}/dns_records/import", func(r *Request) Response {
		added, file, proxied := 0, string(r.Body), false
		if _, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); params["boundary"] != "" {
			form := multipart.NewReader(bytes.NewReader(r.Body), params["boundary"])
			for part, err := form.NextPart(); err == nil; part, err = form.NextPart() {
				text, _ := io.ReadAll(part)
				switch part.FormName() {
				case "file":
					file = string(text)
				case "proxied":
					proxied = string(text) == "true"
				}
			}
		}
		for line := range strings.Lines(file) {
			f := strings.Fields(line)
			if len(f) == 5 && f[2] == "IN" {
				one := record(f[3], strings.TrimSuffix(f[0], "."), f[4], false)
				one["proxied"] = proxied && one["proxiable"] == true
				zones[r.PathValue("zone")] = append(zones[r.PathValue("zone")], one)
				added++
			}
		}
		return Result(map[string]any{"recs_added": added, "total_records_parsed": added})
	})

	// scan is what a zone's scan finds at the domain's other DNS provider, two more each time that someone looks.
	type scan struct {
		found []map[string]any
		looks int
	}
	scans := map[string]*scan{}
	same := func(m map[string]any) func(map[string]any) bool {
		return func(old map[string]any) bool {
			return old["type"] == m["type"] && old["content"] == m["content"] && strings.EqualFold(fmt.Sprint(old["name"]), fmt.Sprint(m["name"]))
		}
	}
	s.Handle("POST /zones/{zone}/dns_records/scan/trigger", func(r *Request) Response {
		zone := r.PathValue("zone")
		name := s.zoneName(zone)
		mx := record("MX", name, "mail."+name, false)
		mx["priority"] = 10
		scans[zone] = &scan{found: slices.DeleteFunc([]map[string]any{
			record("A", name, "198.51.100.7", true),
			record("CNAME", "www."+name, name, true),
			record("A", "mail."+name, "198.51.100.25", false),
			mx,
			record("TXT", name, "v=spf1 mx -all", false),
			record("TXT", "_dmarc."+name, "v=DMARC1; p=quarantine", false),
		}, func(m map[string]any) bool { return slices.ContainsFunc(zones[zone], same(m)) })}
		return envelope(http.StatusOK, nil)
	})
	s.Handle("GET /zones/{zone}/dns_records/scan/review", func(r *Request) Response {
		now := scans[r.PathValue("zone")]
		if now == nil {
			return Result([]any{})
		}
		now.looks++
		return Result(now.found[:min(2*now.looks, len(now.found))])
	})
	s.Handle("POST /zones/{zone}/dns_records/scan/review", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in struct {
			Accepts []map[string]any
			Rejects []struct{ ID string }
		}
		r.Decode(&in)
		before, accepted, rejected := slices.Clone(zones[zone]), []map[string]any{}, []string{}
		for _, m := range in.Accepts {
			full := record(fmt.Sprint(m["type"]), "", "", false)
			maps.Copy(full, m)
			if no := check(zone, full); no != nil {
				zones[zone] = before
				return *no
			}
			zones[zone] = append(zones[zone], full)
			accepted = append(accepted, full)
		}
		for _, one := range in.Rejects {
			rejected = append(rejected, one.ID)
		}
		if now := scans[zone]; now != nil {
			now.found = slices.DeleteFunc(now.found, func(m map[string]any) bool {
				return slices.Contains(rejected, fmt.Sprint(m["id"])) || slices.ContainsFunc(accepted, same(m))
			})
		}
		return Result(map[string]any{"accepts": accepted, "rejects": rejected})
	})
}

// dnssecData answers the DNSSEC of every zone: the first one's registrar has the DS record, and the others never had it on.
func dnssecData(s *Server) {
	status := map[string]string{ZoneID: "active"}
	state := func(zone string) Response {
		m := map[string]any{"status": "disabled", "dnssec_multi_signer": false, "dnssec_presigned": false, "dnssec_use_nsec3": false, "algorithm": nil, "digest": nil, "digest_algorithm": nil, "digest_type": nil,
			"ds": nil, "flags": nil, "key_tag": nil, "key_type": nil, "modified_on": nil, "public_key": nil}
		if now := status[zone]; now != "" {
			const digest = "48E939042E82C22542CB377B580DFDC52A361CEFDC72E7F9107E2B6BD9306A45"
			maps.Copy(m, map[string]any{"status": now, "algorithm": "13", "digest": digest, "digest_algorithm": "SHA256", "digest_type": "2", "ds": s.zoneName(zone) + ". 3600 IN DS 16953 13 2 " + digest, "flags": 257, "key_tag": 16953,
				"key_type": "ECDSAP256SHA256", "modified_on": demoTime, "public_key": "oXiGYrSTO+LSCJ3mohc8EP+CzF9KxBj8/ydXJ22pKuZP3VAC3/Md/k7xZfz470CoRyZJ6gV6vml07IC3d8xqhA=="})
		}
		return Result(m)
	}
	s.Handle("GET /zones/{zone}/dnssec", func(r *Request) Response { return state(r.PathValue("zone")) })
	s.Handle("PATCH /zones/{zone}/dnssec", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in struct{ Status string }
		r.Decode(&in)
		// What it becomes hangs on whether the registrar has the DS record, which is so for the first zone alone.
		switch registered := zone == ZoneID; {
		case in.Status == "active" && registered:
			status[zone] = "active"
		case in.Status == "active":
			status[zone] = "pending"
		case in.Status == "disabled" && registered:
			status[zone] = "pending-disabled"
		case in.Status == "disabled":
			status[zone] = "disabled"
		}
		return state(zone)
	})
}
