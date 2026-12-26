package cftest

import (
	"net/http"
	"slices"
	"strings"
)

// emailAuth answers DMARC Management: whether a zone's DMARC reports go to Cloudflare, and what following an SPF record finds. Both look at the zone's DNS records as they are. nameOf is the domain of a zone.
func emailAuth(s *Server, nameOf func(zone string) string) {
	type object = map[string]any
	type record struct {
		ID      string `json:"id"`
		Type    string `json:"type"`
		Name    string `json:"name"`
		Content string `json:"content"`
		TTL     int    `json:"ttl"`
	}
	text := func(r record) string { return strings.Trim(r.Content, `"`) }
	// at are the records of a zone at name that are aliases or begin with prefix.
	at := func(zone, name, prefix string) (texts, aliases []record) {
		var has []record
		emailAsk(s, http.MethodGet, "/zones/"+zone+"/dns_records?per_page=5000", nil, &has)
		for _, r := range has {
			switch {
			case r.Name != name:
			case r.Type == "TXT" && strings.HasPrefix(text(r), prefix):
				texts = append(texts, r)
			case r.Type == "CNAME":
				aliases = append(aliases, r)
			}
		}
		return texts, aliases
	}
	enabled, prefixes := map[string]bool{}, map[string]string{}
	address := func(zone string) string {
		if prefixes[zone] == "" {
			prefixes[zone] = s.ID()
		}
		return "mailto:" + prefixes[zone] + "@dmarc-reports.cloudflare.net"
	}
	reports := func(zone string) object {
		uri := address(zone)
		dmarc, aliases := at(zone, "_dmarc."+nameOf(zone), "v=DMARC1")
		spf, _ := at(zone, nameOf(zone), "v=spf1")
		// Behind an alias counts the record it leads to, which is only known here for a name of the zone.
		counts := dmarc
		if len(aliases) > 0 {
			counts, _ = at(zone, aliases[0].Content, "v=DMARC1")
		}
		m := object{"created": demoTime, "modified": demoTime, "enabled": enabled[zone], "rua_prefix": prefixes[zone], "skip_wizard": true, "tag": zone, "zone_id": zone, "approved_sources": []object{},
			"records": object{"dmarc_records": append([]record{}, dmarc...), "spf_records": append([]record{}, spf...), "cname_dmarc_records": append([]record{}, aliases...), "dkim_records": []record{}, "bimi_records": []record{}}}
		switch {
		case len(aliases) > 0 && len(counts) == 0:
			m["status"] = "cname-on-dmarc-record"
		case len(counts) == 0:
			m["status"] = "missing-dmarc-report"
		case len(counts) > 1:
			m["status"] = "multiple-dmarc-reports"
		case !strings.Contains(counts[0].Content, uri):
			m["status"] = "missing-dmarc-rua"
		}
		return m
	}
	s.Handle("GET /zones/{zone}/email/auth/dmarc-reports", func(r *Request) Response { return Result(reports(r.PathValue("zone"))) })
	s.Handle("PATCH /zones/{zone}/email/auth/dmarc-reports", func(r *Request) Response {
		var in struct {
			Enabled    *bool `json:"enabled"`
			SkipWizard *bool `json:"skip_wizard"`
		}
		r.Decode(&in)
		zone := r.PathValue("zone")
		if in.Enabled == nil && in.SkipWizard == nil {
			return Refuse(http.StatusBadRequest, 10001, "At least one of enabled or skip_wizard must be provided.")
		}
		if in.Enabled != nil {
			enabled[zone] = *in.Enabled
		}
		dmarc, aliases := at(zone, "_dmarc."+nameOf(zone), "v=DMARC1")
		uri := address(zone)
		if enabled[zone] && len(aliases) == 0 {
			switch {
			case len(dmarc) == 0:
				emailAsk(s, http.MethodPost, "/zones/"+zone+"/dns_records", object{"type": "TXT", "name": "_dmarc." + nameOf(zone), "content": `"v=DMARC1; p=none; rua=` + uri + `"`, "ttl": 1}, nil)
			case len(dmarc) == 1 && !strings.Contains(dmarc[0].Content, uri):
				now := text(dmarc[0])
				if before, after, ok := strings.Cut(now, "rua="); ok {
					now = before + "rua=" + uri + "," + after
				} else {
					now = strings.TrimRight(now, "; ") + "; rua=" + uri
				}
				emailAsk(s, http.MethodPatch, "/zones/"+zone+"/dns_records/"+dmarc[0].ID, object{"content": `"` + now + `"`}, nil)
			}
		}
		return Result(reports(zone))
	})

	// further is how many lookups the SPF records of other domains take beyond their own.
	further := map[string]int{"_spf.example.net": 2}
	s.Handle("GET /zones/{zone}/email/auth/spf/inspect", func(r *Request) Response {
		zone := r.PathValue("zone")
		spf, _ := at(zone, nameOf(zone), "v=spf1")
		i := slices.IndexFunc(spf, func(has record) bool { return has.ID == r.URL.Query().Get("id") })
		if i < 0 {
			return Refuse(http.StatusNotFound, 81044, "Record does not exist.")
		}
		lookups, components, problems := 0, []object{}, []object{}
		problem := func(code, domain, message string) {
			problems = append(problems, object{"code": code, "domain": domain, "message": message})
		}
		for _, f := range strings.Fields(text(spf[i]))[1:] {
			name, value, _ := strings.Cut(strings.TrimLeft(f, "+-~?"), ":")
			components = append(components, object{"type": name, "value": value})
			switch name {
			case "include":
				lookups += 1 + further[value]
				if strings.HasSuffix(value, ".invalid") {
					problem("spf_not_found", value, "no SPF record found")
				}
			case "a", "mx", "ptr", "exists":
				lookups++
			case "ip4", "ip6", "all":
			default:
				if !strings.Contains(f, "=") {
					problem("invalid_mechanism", spf[i].Name, "unknown mechanism "+name)
				}
			}
		}
		if lookups > 10 {
			problem("max_lookups", spf[i].Name, "too many DNS lookups")
		}
		return Result(object{"domain": spf[i].Name, "record": text(spf[i]), "total_lookups": lookups, "components": components, "errors": problems})
	})
}
