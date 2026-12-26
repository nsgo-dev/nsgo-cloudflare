package cftest

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, emailData) }

// emailData answers Email Routing. The first zone has it on, with a few rules; the others have it off. Its DNS records are those of the zone, so a record deleted there is missing here.
func emailData(s *Server) {
	type object = map[string]any
	type zone struct {
		enabled, locked bool
		rules           []object
		catchAll        object
		// managed are the DNS records Cloudflare added, by ID. They stay its own when they are edited.
		managed map[string]bool
	}
	names := map[string]string{ZoneID: "example.com"}
	nameOf := func(id string) string {
		if names[id] == "" {
			var z struct {
				Name string `json:"name"`
			}
			emailAsk(s, http.MethodGet, "/zones/"+id, nil, &z)
			names[id] = z.Name
		}
		return names[id]
	}
	address := func(email string, added time.Time, verified any) object {
		id, status := s.ID(), "verified"
		if verified == nil {
			status = "unverified"
		}
		return object{"id": id, "tag": id, "email": email, "created": added, "modified": added, "verified": verified, "status": status}
	}
	addresses := map[string][]object{AccountID: {
		address("maya@acme.example", demoTime.AddDate(0, -9, 0), demoTime.AddDate(0, -9, 0).Add(4*time.Minute)),
		address("support@acme.example", demoTime.AddDate(0, -7, 0), demoTime.AddDate(0, -7, 0).Add(time.Hour)),
		address("finance@acme.example", demoTime.AddDate(0, 0, -2), nil),
	}}
	rule := func(name, to, kind, target string, enabled bool) object {
		id, action := s.ID(), object{"type": kind}
		if target != "" {
			action["value"] = []string{target}
		}
		return object{"id": id, "tag": id, "name": name, "enabled": enabled, "priority": 0, "source": "api", "actions": []object{action}, "matchers": []object{{"type": "literal", "field": "to", "value": to}}}
	}
	zones := map[string]*zone{}
	of := func(id string) *zone {
		z := zones[id]
		if z == nil {
			tag := s.ID()
			z = &zone{managed: map[string]bool{}, catchAll: object{"id": tag, "tag": tag, "name": "", "enabled": false, "priority": 2147483647, "source": "api", "actions": []object{{"type": "drop"}}, "matchers": []object{{"type": "all"}}}}
			zones[id] = z
		}
		return z
	}

	type record struct {
		ID       string `json:"id,omitempty"`
		Type     string `json:"type"`
		Name     string `json:"name"`
		Content  string `json:"content"`
		Priority int    `json:"priority,omitempty"`
		TTL      int    `json:"ttl"`
	}
	const spf = "v=spf1 include:_spf.mx.cloudflare.net ~all"
	needed := func(id string) []record {
		name := nameOf(id)
		return []record{
			{Type: "MX", Name: name, Content: "route1.mx.cloudflare.net", Priority: 14, TTL: 1},
			{Type: "MX", Name: name, Content: "route2.mx.cloudflare.net", Priority: 49, TTL: 1},
			{Type: "MX", Name: name, Content: "route3.mx.cloudflare.net", Priority: 83, TTL: 1},
			{Type: "TXT", Name: name, Content: spf, TTL: 1},
			{Type: "TXT", Name: "cf2024-1._domainkey." + name, TTL: 1, Content: "v=DKIM1; h=sha256; k=rsa; p=MIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEA" + strings.Repeat("Y2Z0ZXN0", 42) + "IDAQAB"},
		}
	}
	records := func(id string) (has []record) {
		emailAsk(s, http.MethodGet, "/zones/"+id+"/dns_records?per_page=5000", nil, &has)
		return has
	}
	isSPF := func(r record) bool {
		return r.Type == "TXT" && strings.HasPrefix(strings.Trim(r.Content, `"`), "v=spf1")
	}
	// missing are the records of a zone that turning routing on adds, and foreign whether another provider's MX records stand in the way.
	missing := func(id string) (add []record, foreign bool) {
		has := records(id)
		for _, n := range needed(id) {
			if !slices.ContainsFunc(has, func(r record) bool {
				return r.Type == n.Type && r.Name == n.Name && (r.Content == n.Content || isSPF(n) && isSPF(r))
			}) {
				add = append(add, n)
			}
		}
		foreign = slices.ContainsFunc(has, func(r record) bool {
			return r.Type == "MX" && r.Name == nameOf(id) && !strings.HasSuffix(r.Content, ".mx.cloudflare.net")
		})
		return add, foreign
	}
	settings := func(id string) object {
		z, status := of(id), "unconfigured"
		if z.enabled {
			add, foreign := missing(id)
			wrong := len(add) > 0 || foreign || slices.ContainsFunc(records(id), func(r record) bool {
				return isSPF(r) && r.Name == nameOf(id) && !strings.Contains(r.Content, "_spf.mx.cloudflare.net")
			})
			switch {
			case wrong && z.locked:
				status = "misconfigured/locked"
			case wrong:
				status = "misconfigured"
			case z.locked:
				status = "ready"
			default:
				status = "unlocked"
			}
		}
		return object{"id": "75610dab9e69410a82cf7e400a09ecec", "tag": "75610dab9e69410a82cf7e400a09ecec", "name": nameOf(id), "enabled": z.enabled, "status": status, "created": demoTime.AddDate(0, -9, 0), "modified": demoTime, "skip_wizard": true, "support_subaddress": false, "synced": true, "admin_locked": false}
	}
	enable := func(id string) bool {
		add, foreign := missing(id)
		if foreign {
			return false
		}
		for _, r := range add {
			var made record
			emailAsk(s, http.MethodPost, "/zones/"+id+"/dns_records", r, &made)
			of(id).managed[made.ID] = true
		}
		of(id).enabled, of(id).locked = true, true
		return true
	}

	// The demo's website has moved its mail from the server the DNS data starts with.
	for _, r := range records(ZoneID) {
		switch {
		case r.Type == "MX":
			emailAsk(s, http.MethodDelete, "/zones/"+ZoneID+"/dns_records/"+r.ID, nil, nil)
		case isSPF(r):
			emailAsk(s, http.MethodPatch, "/zones/"+ZoneID+"/dns_records/"+r.ID, object{"content": "v=spf1 include:_spf.mx.cloudflare.net include:_spf.example.net ~all"}, nil)
		}
	}
	enable(ZoneID)
	deploys := rule("", "deploys@example.com", "worker", "webhooks", true)
	deploys["source"] = "wrangler"
	main := of(ZoneID)
	main.rules = []object{
		rule("Front desk", "hello@example.com", "forward", "maya@acme.example", true),
		rule("Support", "support@example.com", "forward", "support@acme.example", true),
		rule("", "press@example.com", "forward", "maya@acme.example", false),
		deploys,
		rule("Old newsletter", "news@example.com", "drop", "", true),
	}
	emailActivity(s, main.rules)
	emailSending(s, nameOf)
	emailAuth(s, nameOf)

	s.Handle("GET /zones/{zone}/email/routing", func(r *Request) Response { return Result(settings(r.PathValue("zone"))) })
	s.Handle("GET /zones/{zone}/email/routing/dns", func(r *Request) Response {
		// The answer writes them as a zone file does: hosts with a dot at the end, texts in quotes.
		list := needed(r.PathValue("zone"))
		for i := range list {
			if list[i].Type == "MX" {
				list[i].Content += "."
			} else {
				list[i].Content = strconv.Quote(list[i].Content)
			}
		}
		return Result(list)
	})
	s.Handle("POST /zones/{zone}/email/routing/dns", func(r *Request) Response {
		if !enable(r.PathValue("zone")) {
			return Refuse(http.StatusBadRequest, 2008, "Non-Cloudflare MX records exist")
		}
		return Result(settings(r.PathValue("zone")))
	})
	s.Handle("PATCH /zones/{zone}/email/routing/dns", func(r *Request) Response {
		of(r.PathValue("zone")).locked = false
		return Result(settings(r.PathValue("zone")))
	})
	s.Handle("DELETE /zones/{zone}/email/routing/dns", func(r *Request) Response {
		id := r.PathValue("zone")
		for _, has := range records(id) {
			if of(id).managed[has.ID] || slices.ContainsFunc(needed(id), func(n record) bool { return n.Type == has.Type && n.Name == has.Name && n.Content == has.Content }) {
				emailAsk(s, http.MethodDelete, "/zones/"+id+"/dns_records/"+has.ID, nil, nil)
			}
		}
		of(id).enabled, of(id).locked = false, false
		return Result(settings(id))
	})

	// page answers a page of 5 to 50, all this API gives.
	page := func(r *Request, items []object) Response {
		if n, err := strconv.Atoi(r.URL.Query().Get("per_page")); err == nil && (n < 5 || n > 50) {
			return Refuse(http.StatusUnprocessableEntity, 2007, "Invalid Input")
		}
		return Page(r, items)
	}
	// refused is why Cloudflare does not take what r says of a rule, if it does not.
	refused := func(m object, all bool) *Response {
		var in struct {
			Name    string `json:"name"`
			Actions []struct {
				Type  string   `json:"type"`
				Value []string `json:"value"`
			} `json:"actions"`
			Matchers []struct {
				Type, Field, Value string
			} `json:"matchers"`
		}
		body, _ := json.Marshal(m)
		_ = json.Unmarshal(body, &in)
		no := func(status, code int, message string) *Response { r := Refuse(status, code, message); return &r }
		if len(in.Matchers) != 1 || len(in.Actions) != 1 || len(in.Name) > 256 || len(in.Matchers[0].Value) > 90 || all != (in.Matchers[0].Type == "all") || in.Matchers[0].Type == "literal" && (in.Matchers[0].Field != "to" || !strings.Contains(in.Matchers[0].Value, "@")) {
			return no(http.StatusUnprocessableEntity, 2007, "Invalid Input")
		}
		for _, a := range in.Actions {
			if a.Type != "forward" {
				continue
			}
			if len(a.Value) != 1 {
				return no(http.StatusUnprocessableEntity, 2007, "Invalid Input. Forward actions must contain exactly one destination address.")
			}
			if !slices.ContainsFunc(addresses[AccountID], func(m object) bool { return m["email"] == a.Value[0] && m["verified"] != nil }) {
				return no(http.StatusBadRequest, 2054, "Destination address is not verified. A forward action destination address must be verified before it can be used in a rule.")
			}
		}
		return nil
	}
	unknown := Refuse(http.StatusNotFound, 2017, "ID not found.")
	index := func(r *Request) int {
		return slices.IndexFunc(of(r.PathValue("zone")).rules, func(m object) bool { return m["id"] == r.PathValue("rule") })
	}
	// replaced is a rule after a PUT, which writes the defaults for what it leaves out.
	replaced := func(r *Request, old object) object {
		m := object{"name": "", "enabled": true, "priority": 0, "source": "api"}
		r.Decode(&m)
		m["id"], m["tag"] = old["id"], old["tag"]
		return m
	}
	s.Handle("GET /zones/{zone}/email/routing/rules", func(r *Request) Response {
		z := of(r.PathValue("zone"))
		return page(r, append(slices.Clone(z.rules), z.catchAll))
	})
	s.Handle("POST /zones/{zone}/email/routing/rules", func(r *Request) Response {
		id := s.ID()
		m := replaced(r, object{"id": id, "tag": id})
		if no := refused(m, false); no != nil {
			return *no
		}
		z := of(r.PathValue("zone"))
		z.rules = append(z.rules, m)
		return Result(m)
	})
	s.Handle("GET /zones/{zone}/email/routing/rules/{rule}", func(r *Request) Response {
		if i := index(r); i >= 0 {
			return Result(of(r.PathValue("zone")).rules[i])
		}
		return unknown
	})
	s.Handle("PUT /zones/{zone}/email/routing/rules/{rule}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return unknown
		}
		z := of(r.PathValue("zone"))
		m := replaced(r, z.rules[i])
		if no := refused(m, false); no != nil {
			return *no
		}
		z.rules[i] = m
		return Result(m)
	})
	s.Handle("DELETE /zones/{zone}/email/routing/rules/{rule}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return unknown
		}
		z := of(r.PathValue("zone"))
		gone := z.rules[i]
		z.rules = slices.Delete(z.rules, i, i+1)
		return Result(gone)
	})
	s.Handle("GET /zones/{zone}/email/routing/rules/catch_all", func(r *Request) Response { return Result(of(r.PathValue("zone")).catchAll) })
	s.Handle("PUT /zones/{zone}/email/routing/rules/catch_all", func(r *Request) Response {
		z := of(r.PathValue("zone"))
		m := replaced(r, z.catchAll)
		m["priority"] = z.catchAll["priority"]
		if no := refused(m, true); no != nil {
			return *no
		}
		z.catchAll = m
		return Result(m)
	})

	// added are the addresses of this session, which Cloudflare does not delete in their first minutes.
	added := map[string]bool{}
	s.Handle("GET /accounts/{account}/email/routing/addresses", func(r *Request) Response {
		verified := r.URL.Query().Get("verified") != "false"
		return page(r, slices.DeleteFunc(slices.Clone(addresses[r.PathValue("account")]), func(m object) bool { return (m["verified"] != nil) != verified }))
	})
	s.Handle("POST /accounts/{account}/email/routing/addresses", func(r *Request) Response {
		var in struct {
			Email string `json:"email"`
		}
		r.Decode(&in)
		name, host, ok := strings.Cut(in.Email, "@")
		if !ok || name == "" || !strings.Contains(host, ".") || len(in.Email) > 90 {
			return Refuse(http.StatusUnprocessableEntity, 2007, "Invalid Input.")
		}
		account := r.PathValue("account")
		if i := slices.IndexFunc(addresses[account], func(m object) bool { return m["email"] == in.Email }); i >= 0 {
			return Result(addresses[account][i])
		}
		m := address(in.Email, demoTime, nil)
		added[m["id"].(string)] = true
		addresses[account] = append(addresses[account], m)
		return Result(m)
	})
	s.Handle("DELETE /accounts/{account}/email/routing/addresses/{address}", func(r *Request) Response {
		account := r.PathValue("account")
		i := slices.IndexFunc(addresses[account], func(m object) bool { return m["id"] == r.PathValue("address") })
		if i < 0 {
			return Refuse(http.StatusNotFound, 2015, "Address not found.")
		}
		gone := addresses[account][i]
		if added[gone["id"].(string)] {
			return Refuse(http.StatusBadRequest, 2032, "Email address was created too recently.")
		}
		addresses[account] = slices.Delete(addresses[account], i, i+1)
		// The rules that forward to it stop.
		for _, z := range zones {
			for i, m := range append(slices.Clone(z.rules), z.catchAll) {
				body, _ := json.Marshal(m["actions"])
				if !bytes.Contains(body, []byte(strconv.Quote(gone["email"].(string)))) {
					continue
				}
				m = maps.Clone(m)
				m["enabled"] = false
				if i < len(z.rules) {
					z.rules[i] = m
				} else {
					z.catchAll = m
				}
			}
		}
		return Result(gone)
	})
}

// emailAsk has another of s's handlers answer, as Email Routing and Email Sending change a zone's DNS records themselves, and decodes the result into out unless nil. The caller holds the server's lock, or is still filling it.
func emailAsk(s *Server, method, path string, in, out any) {
	body := []byte{}
	if in != nil {
		body, _ = json.Marshal(in)
	}
	r, err := http.NewRequest(method, base+path, bytes.NewReader(body))
	if err != nil {
		panic("cftest: " + err.Error())
	}
	w := &recorder{header: http.Header{}}
	s.mux.ServeHTTP(w, r)
	var answer struct {
		Result json.RawMessage `json:"result"`
	}
	if w.status < http.StatusBadRequest && out != nil && json.Unmarshal(w.body.Bytes(), &answer) == nil {
		_ = json.Unmarshal(answer.Result, out)
	}
}
