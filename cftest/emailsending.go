package cftest

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// emailSending answers Email Sending. The first zone sends from its own domain and from one under it, whose DKIM record is gone. nameOf is the domain of a zone.
func emailSending(s *Server, nameOf func(zone string) string) {
	type object = map[string]any
	type record struct {
		ID       string `json:"id,omitempty"`
		Type     string `json:"type"`
		Name     string `json:"name"`
		Content  string `json:"content"`
		Priority int    `json:"priority,omitempty"`
		TTL      int    `json:"ttl"`
	}
	records := func(zone string) (has []record) {
		emailAsk(s, http.MethodGet, "/zones/"+zone+"/dns_records?per_page=5000", nil, &has)
		return has
	}
	needed := func(domain string) []record {
		bounce := "cf-bounce." + domain
		return []record{
			{Type: "MX", Name: bounce, Content: "route1.mx.cloudflare.net", Priority: 18, TTL: 1},
			{Type: "MX", Name: bounce, Content: "route2.mx.cloudflare.net", Priority: 42, TTL: 1},
			{Type: "MX", Name: bounce, Content: "route3.mx.cloudflare.net", Priority: 76, TTL: 1},
			{Type: "TXT", Name: bounce, Content: "v=spf1 include:_spf.mx.cloudflare.net ~all", TTL: 1},
			{Type: "TXT", Name: "cf-bounce._domainkey." + domain, TTL: 1, Content: "v=DKIM1; h=sha256; k=rsa; p=MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA" + strings.Repeat("c2VuZGVy", 42) + "IDAQAB"},
			{Type: "TXT", Name: "_dmarc." + domain, Content: "v=DMARC1; p=reject;", TTL: 1},
		}
	}
	isDMARC := func(r record) bool { return strings.HasPrefix(strings.Trim(r.Content, `"`), "v=DMARC1") }
	domains := map[string][]object{}
	add := func(zone, name string) object {
		has := records(zone)
		for _, n := range needed(name) {
			if !slices.ContainsFunc(has, func(r record) bool {
				return r.Type == n.Type && r.Name == n.Name && (r.Content == n.Content || isDMARC(n) && isDMARC(r))
			}) {
				emailAsk(s, http.MethodPost, "/zones/"+zone+"/dns_records", n, nil)
			}
		}
		i := slices.IndexFunc(domains[zone], func(d object) bool { return d["name"] == name })
		if i < 0 {
			i = len(domains[zone])
			domains[zone] = append(domains[zone], object{"tag": s.ID(), "name": name, "created": demoTime.AddDate(0, -2, 0), "modified": demoTime, "dkim_selector": "cf-bounce", "return_path_domain": "cf-bounce." + name, "drop_suppressed_recipients": false, "preview_enabled": true})
		}
		domains[zone][i]["enabled"] = true
		return domains[zone][i]
	}
	// The demo's records come with the first question about sending: until then its zone has those that other pages show.
	begun := false
	begin := func() {
		if begun {
			return
		}
		begun = true
		add(ZoneID, "example.com")
		add(ZoneID, "news.example.com")
		for _, r := range records(ZoneID) {
			if r.Name == "cf-bounce._domainkey.news.example.com" {
				emailAsk(s, http.MethodDelete, "/zones/"+ZoneID+"/dns_records/"+r.ID, nil, nil)
			}
		}
	}
	index := func(r *Request) int {
		begin()
		return slices.IndexFunc(domains[r.PathValue("zone")], func(d object) bool { return d["tag"] == r.PathValue("domain") })
	}
	unknown := Refuse(http.StatusNotFound, 10000, "email.sending.error.not_found")
	s.Handle("GET /zones/{zone}/email/sending/subdomains", func(r *Request) Response {
		begin()
		return Result(append([]object{}, domains[r.PathValue("zone")]...))
	})
	s.Handle("POST /zones/{zone}/email/sending/subdomains", func(r *Request) Response {
		begin()
		var in struct {
			Name string `json:"name"`
		}
		r.Decode(&in)
		zone := r.PathValue("zone")
		if name := nameOf(zone); in.Name != name && !strings.HasSuffix(in.Name, "."+name) {
			return Refuse(http.StatusBadRequest, 10001, "email.sending.error.invalid_request_schema")
		}
		return Result(add(zone, in.Name))
	})
	s.Handle("DELETE /zones/{zone}/email/sending/subdomains/{domain}", func(r *Request) Response {
		i, zone := index(r), r.PathValue("zone")
		if i < 0 {
			return unknown
		}
		added := needed(domains[zone][i]["name"].(string))
		for _, has := range records(zone) {
			if slices.ContainsFunc(added, func(n record) bool {
				return !isDMARC(n) && n.Type == has.Type && n.Name == has.Name && n.Content == has.Content
			}) {
				emailAsk(s, http.MethodDelete, "/zones/"+zone+"/dns_records/"+has.ID, nil, nil)
			}
		}
		domains[zone] = slices.Delete(domains[zone], i, i+1)
		return Result(nil)
	})
	s.Handle("GET /zones/{zone}/email/sending/subdomains/{domain}/dns", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return unknown
		}
		return Result(needed(domains[r.PathValue("zone")][i]["name"].(string)))
	})

	now := time.Now().UTC().Truncate(time.Minute)
	entry := func(email, reason, domain, note string, created time.Time, expires any, readOnly bool) object {
		scope := object{"type": "account"}
		if domain != "" {
			scope = object{"type": "sending_domain", "value": domain}
		}
		id := s.ID()
		return object{"id": id[:8] + "-" + id[8:12] + "-4" + id[13:16] + "-8" + id[17:20] + "-" + id[20:], "email": email, "reason": reason, "scope": scope, "note": note, "created_at": created, "expires_at": expires, "read_only": readOnly}
	}
	suppressed := map[string][]object{AccountID: {
		entry("k.brandt@example.org", "soft_bounce", "news.example.com", "", now.Add(-5*time.Hour), now.Add(19*time.Hour), false),
		entry("amira@studio-north.example", "complaint", "news.example.com", "", now.AddDate(0, 0, -9), nil, false),
		entry("old-inbox@supplier.example", "hard_bounce", "example.com", "", now.AddDate(0, 0, -23), nil, false),
		entry("jonas@example.net", "manual", "", "Asked for no more mail, by phone", now.AddDate(0, -3, 0), nil, false),
		entry("trap@lists.example", "policy", "", "", now.AddDate(0, -5, 0), nil, true),
	}}
	// The suppressions' own refusals have no number, unlike those of the domains.
	refuse := func(status int, message string) Response {
		return envelope(status, object{"success": false, "result": object{}, "errors": []object{{"message": message}}})
	}
	s.Handle("GET /accounts/{account}/email/sending/suppressions", func(r *Request) Response {
		q := r.URL.Query()
		var found []object
		for _, e := range suppressed[r.PathValue("account")] {
			email, search := e["email"].(string), strings.ToLower(q.Get("search"))
			if search == "" || email == search || strings.HasSuffix(search, "@") && strings.HasPrefix(email, search) {
				found = append(found, e)
			}
		}
		limit, start := 100, 0
		if n, err := strconv.Atoi(q.Get("per_page")); err == nil {
			limit = n
		}
		if limit < 1 || limit > 1000 {
			return refuse(http.StatusBadRequest, "Invalid list parameters.")
		}
		if c := q.Get("cursor"); c != "" {
			start, _ = strconv.Atoi(strings.TrimPrefix(c, "from-"))
		}
		start = min(start, len(found))
		end := min(start+limit, len(found))
		var next any
		if end < len(found) {
			next = "from-" + strconv.Itoa(end)
		}
		return envelope(http.StatusOK, object{"result": append([]object{}, found[start:end]...), "result_info": object{"count": end - start, "per_page": limit, "next_cursor": next}})
	})
	s.Handle("DELETE /accounts/{account}/email/sending/suppressions/{entry}", func(r *Request) Response {
		account := r.PathValue("account")
		i := slices.IndexFunc(suppressed[account], func(e object) bool { return e["id"] == r.PathValue("entry") })
		switch {
		case i < 0:
			return refuse(http.StatusNotFound, "Suppression not found.")
		case suppressed[account][i]["read_only"] == true:
			return refuse(http.StatusForbidden, "This suppression is read-only.")
		}
		suppressed[account] = slices.Delete(suppressed[account], i, i+1)
		return Result(object{"id": r.PathValue("entry")})
	})
	sent := 0
	s.Handle("POST /accounts/{account}/email/sending/send", func(r *Request) Response {
		begin()
		var in struct{ From, To, Subject, Text, HTML string }
		r.Decode(&in)
		_, domain, ok := strings.Cut(in.From, "@")
		_, host, to := strings.Cut(in.To, "@")
		if !ok || !to || !strings.Contains(host, ".") || in.Subject == "" || len(in.Subject) > 998 || in.Text == "" && in.HTML == "" {
			return Refuse(http.StatusBadRequest, 10001, "email.sending.error.invalid_request_schema")
		}
		if !slices.ContainsFunc(domains[ZoneID], func(d object) bool { return d["name"] == domain && d["enabled"] == true }) {
			return Refuse(http.StatusForbidden, 10204, "email.sending.error.email.sender_not_configured")
		}
		if slices.ContainsFunc(suppressed[r.PathValue("account")], func(e object) bool {
			value := e["scope"].(object)["value"]
			return e["email"] == strings.ToLower(in.To) && (value == nil || value == domain)
		}) {
			return Refuse(http.StatusBadRequest, 10205, "email.sending.error.email.recipient_suppressed")
		}
		sent++
		none := []string{}
		return Result(object{"message_id": "<k7Qm2vXc9TdW" + strconv.Itoa(4000+sent) + "@" + domain + ">", "delivered": []string{in.To}, "permanent_bounces": none, "queued": none, "suppressed_recipients": none})
	})
}
