package cftest

import (
	"net/http"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, registrarData) }

// registrarData answers the domains the account registered with Cloudflare, who they are registered to, and what others cost.
func registrarData(s *Server) {
	const at = "/accounts/{account}/registrar/"
	now := time.Now().UTC().Truncate(time.Second)
	domain := func(name, status string, years, days int, renews, locked, private bool) map[string]any {
		privacy := "off"
		if private {
			privacy = "redaction"
		}
		return map[string]any{"domain_name": name, "status": status, "created_at": now.AddDate(-years, 0, days), "expires_at": now.AddDate(0, 0, days), "auto_renew": renews, "locked": locked, "privacy_mode": privacy}
	}
	domains := []map[string]any{
		domain("example.com", "active", 9, 212, true, true, true),
		domain("example.net", "active", 6, 301, true, true, true),
		domain("example.org", "active", 4, 19, false, true, true),
		domain("acme-labs.example", "active", 2, 88, false, false, true),
		domain("acme-events.example", "expired", 3, -6, false, true, false),
		domain("acme-beta.example", "redemption_period", 2, -47, false, true, true),
	}
	missing := func() Response { return Refuse(http.StatusNotFound, 10000, "Domain not found") }
	find := func(r *Request) map[string]any {
		i := slices.IndexFunc(domains, func(d map[string]any) bool { return d["domain_name"] == r.PathValue("domain") })
		if i < 0 || r.PathValue("account") != AccountID {
			return nil
		}
		return domains[i]
	}
	// workflow is a change to name that is done.
	workflow := func(name, status string, d map[string]any) map[string]any {
		self := "/accounts/" + AccountID + "/registrar/registrations/" + name
		return map[string]any{"domain_name": name, "state": "succeeded", "completed": true, "created_at": time.Now().UTC(), "updated_at": time.Now().UTC(),
			"context": map[string]any{"domain_name": name, "registration": d}, "links": map[string]any{"self": self + "/" + status, "resource": self}}
	}

	s.Handle("GET "+at+"registrations", func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Page(r, []any{})
		}
		return Page(r, domains)
	})
	s.Handle("GET "+at+"registrations/{domain}", func(r *Request) Response {
		if d := find(r); d != nil {
			return Result(d)
		}
		return missing()
	})
	s.Handle("PATCH "+at+"registrations/{domain}", func(r *Request) Response {
		d := find(r)
		if d == nil {
			return missing()
		}
		var in struct {
			AutoRenew *bool `json:"auto_renew"`
		}
		if r.Decode(&in); in.AutoRenew != nil {
			d["auto_renew"] = *in.AutoRenew
		}
		return Result(workflow(r.PathValue("domain"), "update-status", d))
	})
	person := func(name, organization, email string) map[string]any {
		postal := map[string]any{"name": name, "address": map[string]any{"street": "100 Example Street", "city": "Austin", "state": "TX", "postal_code": "78701", "country_code": "US"}}
		if organization != "" {
			postal["organization"] = organization
		}
		return map[string]any{"email": email, "phone": "+1.5125550100", "postal_info": postal}
	}
	s.Handle("GET "+at+"registrations/{domain}/contacts", func(r *Request) Response {
		if find(r) == nil {
			return missing()
		}
		dana := person("Dana Reyes", "Acme Labs", "dana@example.com")
		return Result(map[string]any{"contacts": map[string]any{"registrant": dana, "administrator": dana, "billing": dana, "technical": person("Lee Park", "", "lee@example.com")}})
	})

	prices := []struct{ extension, price string }{{"com", "10.46"}, {"net", "11.86"}, {"org", "10.13"}, {"dev", "12.20"}, {"app", "14.20"}, {"xyz", "11.18"}, {"io", "50.00"}, {"ai", "80.00"}, {"co.uk", "5.29"}}
	// offer is what a registry says of name. The words that are no domains yet stand for those that are taken or dear.
	offer := func(name string) map[string]any {
		label, extension, _ := strings.Cut(name, ".")
		no := func(reason string) map[string]any {
			return map[string]any{"name": name, "registrable": false, "reason": reason}
		}
		if slices.Contains([]string{"giving", "mom", "inc", "lol", "sh", "link", "cc", "new"}, extension) {
			return no("extension_not_supported_via_api")
		}
		i := slices.IndexFunc(prices, func(p struct{ extension, price string }) bool { return p.extension == extension })
		if i < 0 {
			return no("extension_not_supported")
		}
		if label == "example" || label == "acme" || slices.ContainsFunc(domains, func(d map[string]any) bool { return d["domain_name"] == name }) {
			return no("domain_unavailable")
		}
		if len(label) < 4 {
			o := no("domain_premium")
			o["tier"] = "premium"
			return o
		}
		first := prices[i].price
		if extension == "xyz" {
			first = "2.04"
		}
		return map[string]any{"name": name, "registrable": true, "tier": "standard", "pricing": map[string]any{"currency": "USD", "registration_cost": first, "renewal_cost": prices[i].price}}
	}
	s.Handle("GET "+at+"domain-search", func(r *Request) Response {
		q := r.URL.Query().Get("q")
		if q == "" {
			return Refuse(http.StatusBadRequest, 1001, "Missing required parameter: q")
		}
		if len(q) > 100 {
			return Refuse(http.StatusBadRequest, 1002, "Parameter q exceeds maximum length of 100 characters")
		}
		word, _, _ := strings.Cut(strings.ToLower(q), ".")
		word = strings.Map(func(c rune) rune {
			if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' {
				return c
			}
			return -1
		}, word)
		if word == "" || strings.HasPrefix(word, "xn--") {
			return Refuse(http.StatusBadRequest, 1002, "Invalid search query")
		}
		found := []map[string]any{}
		for _, label := range []string{word, "get" + word, word + "-hq"} {
			for _, p := range prices {
				if o := offer(label + "." + p.extension); o["registrable"] == true && p.extension != "co.uk" {
					found = append(found, o)
				}
			}
		}
		return Result(map[string]any{"domains": found})
	})
	s.Handle("POST "+at+"domain-check", func(r *Request) Response {
		var in struct{ Domains []string }
		r.Decode(&in)
		if len(in.Domains) == 0 {
			return Refuse(http.StatusBadRequest, 1006, "domains array must contain at least one domain")
		}
		if len(in.Domains) > 20 {
			return Refuse(http.StatusBadRequest, 1007, "domains array exceeds maximum of 20 domains")
		}
		found := []map[string]any{}
		for _, name := range in.Domains {
			if strings.Contains(name, ".") && !strings.ContainsAny(name, " /@") {
				found = append(found, offer(strings.ToLower(name)))
			}
		}
		if len(found) == 0 {
			return Refuse(http.StatusBadRequest, 1008, "None of the provided domains are valid or have supported extensions")
		}
		return Result(map[string]any{"domains": found})
	})
}
