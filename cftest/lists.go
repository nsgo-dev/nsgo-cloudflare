package cftest

import (
	"cmp"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

func init() { services = append(services, listsData) }

// listsData answers the account's lists, their items, the bulk operations that change those, and the bulk redirect rules. A change of items is carried out a moment after it was taken, one at a time. Cloudflare publishes what it refuses here, but neither the codes nor the words for it, so those are this fake's.
func listsData(s *Server) {
	type m = map[string]any
	type list struct {
		id, name, kind, description string
		items                       []m
		modified                    time.Time
	}
	type operation struct {
		id, status, err string
		ready           time.Time
		do              func() string
	}
	const most = 10000
	var lists []*list
	operations := map[string]*operation{}
	var rules []m
	ruleset := ""

	refuse := func(status, code int, format string, args ...any) *Response {
		no := Refuse(status, code, fmt.Sprintf(format, args...))
		return &no
	}
	// value is what an item is found by, of which a list has one.
	value := func(i m) string {
		for _, name := range []string{"hostname", "redirect"} {
			if of, ok := i[name].(m); ok {
				return fmt.Sprint(cmp.Or(of["url_hostname"], of["source_url"]))
			}
		}
		if n, ok := i["asn"]; ok {
			return fmt.Sprint(n)
		}
		return fmt.Sprint(i["ip"])
	}
	order := func(a, b m) int {
		x, y := value(a), value(b)
		if p, err := netip.ParseAddr(strings.Split(x, "/")[0]); err == nil {
			if q, err := netip.ParseAddr(strings.Split(y, "/")[0]); err == nil {
				return cmp.Or(p.Compare(q), strings.Compare(x, y))
			}
		}
		if p, err := strconv.Atoi(x); err == nil {
			if q, err := strconv.Atoi(y); err == nil {
				return p - q
			}
		}
		return strings.Compare(x, y)
	}
	// put has items take the places of those with their values, or join them.
	put := func(l *list, items []m, at time.Time) {
		place := map[string]int{}
		for i, old := range l.items {
			place[value(old)] = i
		}
		for _, item := range items {
			item["created_on"], item["modified_on"] = at, at
			if i, ok := place[value(item)]; ok {
				item["id"], item["created_on"] = l.items[i]["id"], l.items[i]["created_on"]
				l.items[i] = item
				continue
			}
			item["id"], place[value(item)] = s.ID(), len(l.items)
			l.items = append(l.items, item)
		}
		slices.SortFunc(l.items, order)
		l.modified = at
	}
	demo := func(name, kind, description string, days int, items ...m) {
		l := &list{id: s.ID(), name: name, kind: kind, description: description}
		put(l, items, demoTime.Add(-time.Duration(days)*24*time.Hour))
		lists = append(lists, l)
	}
	ip := func(ip, comment string) m { return m{"ip": ip, "comment": comment} }
	host := func(host string, subdomains bool, comment string) m {
		h := m{"url_hostname": host}
		if strings.HasPrefix(host, "*.") {
			h["exclude_exact_hostname"] = subdomains
		}
		return m{"hostname": h, "comment": comment}
	}
	moved := func(source, target string, more m) m {
		r := m{"source_url": source, "target_url": target}
		for k, v := range more {
			r[k] = v
		}
		return m{"redirect": r}
	}
	demo("office_ips", "ip", "Where we work", 40, ip("192.0.2.17", "Lisbon"), ip("192.0.2.64/28", "Osaka, second floor"), ip("198.51.100.4", ""), ip("2001:db8:40::/48", "VPN"))
	var scrapers []m
	for i := range 620 {
		scrapers = append(scrapers, m{"ip": fmt.Sprintf("203.0.%d.%d", 113+i/250, i%250+1)})
	}
	demo("scrapers", "ip", "Seen by the honeypot", 2, scrapers...)
	demo("partner_hosts", "hostname", "", 90, host("status.example.net", false, "Status page"), host("*.partners.example.net", true, ""), host("*.example.org", false, "Everything of theirs"))
	demo("hosting_networks", "asn", "Cloud providers that no visitor comes from", 12, m{"asn": 64496, "comment": "Test network"}, m{"asn": 64511}, m{"asn": 65551, "comment": "From the March incident"})
	demo("old_shop", "redirect", "The shop before the move", 20,
		moved("shop.example.com/", "https://example.com/shop", m{"status_code": 301, "subpath_matching": true, "preserve_query_string": true}),
		moved("shop.example.com/sale", "https://example.com/shop/spring", m{"status_code": 302}),
		moved("https://www.example.net/careers", "https://careers.example.com/", nil),
		moved("example.org/", "https://example.com/", m{"include_subdomains": true, "subpath_matching": true, "preserve_path_suffix": false, "status_code": 308}))
	demo("uk_offers", "redirect", "", 200, moved("example.com/uk", "https://example.com/offers/uk", m{"status_code": 307}))

	rule := func(fields m) m {
		r := m{"id": s.ID(), "version": "1", "last_updated": demoTime, "enabled": true}
		r["ref"] = r["id"]
		for k, v := range fields {
			r[k] = v
		}
		return r
	}
	ruleset = s.ID()
	// The second is as another program made it: with a reference of its own and an expression that asks for more than the list.
	rules = append(rules, rule(m{"action": "redirect", "description": "Old shop", "expression": "http.request.full_uri in $old_shop", "action_parameters": m{"from_list": m{"name": "old_shop", "key": "http.request.full_uri"}}}),
		rule(m{"action": "redirect", "description": "", "enabled": false, "ref": "terraform_uk_offers", "expression": `ip.src.country eq "GB" and raw.http.request.full_uri in $uk_offers`, "action_parameters": m{"from_list": m{"name": "uk_offers", "key": "raw.http.request.full_uri"}}}))

	// named is how many rules' expressions name l, among them a few of the account's firewall that are not here.
	named := func(l *list) int {
		n := map[string]int{"office_ips": 2, "scrapers": 1, "hosting_networks": 1}[l.name]
		for _, r := range rules {
			if slices.Contains(strings.FieldsFunc(fmt.Sprint(r["expression"]), func(r rune) bool { return r == ' ' || r == '(' || r == ')' }), "$"+l.name) {
				n++
			}
		}
		return n
	}
	shown := func(l *list) m {
		return m{"id": l.id, "name": l.name, "kind": l.kind, "description": l.description, "num_items": len(l.items), "num_referencing_filters": named(l), "created_on": demoTime.Add(-300 * 24 * time.Hour), "modified_on": l.modified}
	}
	// settle carries out what is due.
	settle := func() {
		for _, op := range operations {
			if op.do != nil && time.Now().After(op.ready) {
				op.status = "completed"
				if op.err = op.do(); op.err != "" {
					op.status = "failed"
				}
				op.do = nil
			}
		}
	}
	// change takes a change of items unless another is being carried out.
	change := func(do func() string) Response {
		for _, op := range operations {
			if op.do != nil {
				return Refuse(http.StatusTooManyRequests, 10021, "another bulk operation of this account is in progress")
			}
		}
		op := &operation{id: s.ID(), status: "pending", ready: time.Now().Add(100 * time.Millisecond), do: do}
		operations[op.id] = op
		return Result(m{"operation_id": op.id})
	}
	mine := func(pattern string, do func(r *Request) Response) {
		s.Handle(pattern, func(r *Request) Response {
			settle()
			if r.PathValue("account") != AccountID && r.Method != http.MethodGet {
				return Refuse(http.StatusForbidden, 10000, "Authentication error")
			}
			return do(r)
		})
	}
	on := func(pattern string, do func(r *Request, l *list) Response) {
		mine(pattern, func(r *Request) Response {
			i := slices.IndexFunc(lists, func(l *list) bool { return l.id == r.PathValue("list") })
			if i < 0 || r.PathValue("account") != AccountID {
				return Refuse(http.StatusNotFound, 10001, "list not found")
			}
			return do(r, lists[i])
		})
	}

	const all = "/accounts/{account}/rules/lists"
	const one = all + "/{list}"
	mine("GET "+all, func(r *Request) Response {
		out := []m{}
		if r.PathValue("account") == AccountID {
			for _, l := range lists {
				out = append(out, shown(l))
			}
		}
		return Result(out)
	})
	mine("POST "+all, func(r *Request) Response {
		var in struct{ Name, Kind, Description string }
		r.Decode(&in)
		switch {
		case in.Name == "" || len(in.Name) > 50 || strings.Trim(in.Name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_") != "":
			return Refuse(http.StatusBadRequest, 10010, "invalid list name: only letters, digits and underscores, at most 50")
		case !slices.Contains([]string{"ip", "hostname", "asn", "redirect"}, in.Kind):
			return Refuse(http.StatusBadRequest, 10011, "invalid list kind")
		case utf8.RuneCountInString(in.Description) > 500:
			return Refuse(http.StatusBadRequest, 10012, "the description is longer than 500 characters")
		case slices.ContainsFunc(lists, func(l *list) bool { return l.name == in.Name }):
			return Refuse(http.StatusBadRequest, 10013, "a list with this name already exists")
		}
		l := &list{id: s.ID(), name: in.Name, kind: in.Kind, description: in.Description, modified: time.Now().UTC()}
		lists = append(lists, l)
		return Result(shown(l))
	})
	on("GET "+one, func(_ *Request, l *list) Response { return Result(shown(l)) })
	on("PUT "+one, func(r *Request, l *list) Response {
		var in struct{ Description string }
		r.Decode(&in)
		if utf8.RuneCountInString(in.Description) > 500 {
			return Refuse(http.StatusBadRequest, 10012, "the description is longer than 500 characters")
		}
		l.description, l.modified = in.Description, time.Now().UTC()
		return Result(shown(l))
	})
	on("DELETE "+one, func(_ *Request, l *list) Response {
		if named(l) > 0 {
			return Refuse(http.StatusBadRequest, 10014, "the list is used by a rule and cannot be deleted")
		}
		lists = slices.DeleteFunc(lists, func(o *list) bool { return o == l })
		return Result(m{"id": l.id})
	})
	page := func(r *Request, l *list) Response {
		q := r.URL.Query()
		size := 25
		if q.Has("per_page") {
			if n, err := strconv.Atoi(q.Get("per_page")); err == nil && n >= 1 && n <= 500 {
				size = n
			} else {
				return Refuse(http.StatusBadRequest, 10015, "per_page is a number from 1 to 500")
			}
		}
		found := []m{}
		search := strings.ToLower(q.Get("search"))
		for _, item := range l.items {
			v := value(item)
			if to, ok := item["redirect"].(m); ok {
				v += " " + fmt.Sprint(to["target_url"])
			}
			if l.kind == "ip" && strings.HasPrefix(v, search) || l.kind == "asn" && (search == "" || v == search) || (l.kind == "hostname" || l.kind == "redirect") && strings.Contains(strings.ToLower(v), search) {
				found = append(found, item)
			}
		}
		start := 0
		if after := q.Get("cursor"); after != "" {
			n, err := strconv.Atoi(strings.TrimPrefix(after, "after-"))
			if err != nil {
				return Refuse(http.StatusBadRequest, 10016, "invalid cursor")
			}
			start = min(n, len(found))
		}
		end := min(start+size, len(found))
		cursors := m{}
		if start > 0 {
			cursors["before"] = fmt.Sprintf("after-%d", max(0, start-size))
		}
		if end < len(found) {
			cursors["after"] = fmt.Sprintf("after-%d", end)
		}
		return envelope(http.StatusOK, m{"result": found[start:end], "result_info": m{"cursors": cursors}})
	}
	on("GET "+one+"/items/{item}", func(r *Request, l *list) Response {
		if i := slices.IndexFunc(l.items, func(i m) bool { return i["id"] == r.PathValue("item") }); i >= 0 {
			return Result(l.items[i])
		}
		return Refuse(http.StatusNotFound, 10017, "list item not found")
	})
	// check refuses an item that a list of kind cannot have, and gives what it lacks the documented default.
	check := func(kind string, item m) *Response {
		if comment, _ := item["comment"].(string); utf8.RuneCountInString(comment) > 500 {
			return refuse(http.StatusBadRequest, 10018, "the comment is longer than 500 characters")
		}
		bad := func(v any) *Response {
			return refuse(http.StatusBadRequest, 10019, "'%v' is not a valid item of a list of kind %s", v, kind)
		}
		switch kind {
		case "ip":
			v, _ := item["ip"].(string)
			_, one := netip.ParseAddr(v)
			if p, err := netip.ParsePrefix(v); one != nil && (err != nil || p.Addr().Is4() && p.Bits() < 8 || p.Addr().Is6() && p.Bits() < 12) {
				return bad(v)
			}
		case "asn":
			if n, ok := item["asn"].(float64); !ok || n < 0 || n > 1<<32-1 {
				return bad(item["asn"])
			} else {
				item["asn"] = int64(n)
			}
		case "hostname":
			h, _ := item["hostname"].(m)
			name, _ := h["url_hostname"].(string)
			bare := strings.TrimPrefix(name, "*.")
			if !strings.Contains(bare, ".") || strings.ContainsAny(bare, "/:*? ") {
				return bad(name)
			}
			if _, set := h["exclude_exact_hostname"]; set && bare == name {
				return refuse(http.StatusBadRequest, 10019, "exclude_exact_hostname is for hostnames with a wildcard")
			}
		case "redirect":
			r, _ := item["redirect"].(m)
			source, _ := r["source_url"].(string)
			target, _ := r["target_url"].(string)
			whole := source
			if !strings.Contains(source, "://") {
				whole = "https://" + source
			}
			if u, err := url.Parse(whole); err != nil || !strings.Contains(u.Host, ".") || u.Port() != "" || u.User != nil || strings.ContainsAny(source, "?#") {
				return bad(source)
			}
			if u, err := url.Parse(target); err != nil || u.Scheme == "" {
				return bad(target)
			}
			if code, ok := r["status_code"].(float64); ok {
				if !slices.Contains([]float64{301, 302, 307, 308}, code) {
					return refuse(http.StatusBadRequest, 10019, "'%v' is not a valid status_code", code)
				}
				r["status_code"] = int(code)
			}
		}
		return nil
	}
	on("POST "+one+"/items", func(r *Request, l *list) Response {
		var items []m
		r.Decode(&items)
		if len(items) == 0 {
			return Refuse(http.StatusBadRequest, 10020, "at least one item is needed")
		}
		for _, item := range items {
			if no := check(l.kind, item); no != nil {
				return *no
			}
		}
		return change(func() string {
			total := 0
			for _, other := range lists {
				if (other.kind == "redirect") == (l.kind == "redirect") {
					total += len(other.items)
				}
			}
			if total+len(items) > most {
				return fmt.Sprintf("the lists of this account can hold %d items", most)
			}
			put(l, items, time.Now().UTC())
			return ""
		})
	})
	on("DELETE "+one+"/items", func(r *Request, l *list) Response {
		var in struct{ Items []struct{ ID string } }
		r.Decode(&in)
		if len(in.Items) == 0 {
			return Refuse(http.StatusBadRequest, 10020, "at least one item is needed")
		}
		return change(func() string {
			l.items = slices.DeleteFunc(l.items, func(i m) bool {
				return slices.ContainsFunc(in.Items, func(gone struct{ ID string }) bool { return gone.ID == i["id"] })
			})
			l.modified = time.Now().UTC()
			return ""
		})
	})
	// The mux takes no pattern for the bulk operations beside one for a list's items, as the path bulk_operations/items would be both.
	mine("GET "+one+"/{part}", func(r *Request) Response {
		if r.PathValue("list") != "bulk_operations" {
			i := slices.IndexFunc(lists, func(l *list) bool { return l.id == r.PathValue("list") })
			if i < 0 || r.PathValue("part") != "items" || r.PathValue("account") != AccountID {
				return Refuse(http.StatusNotFound, 10001, "list not found")
			}
			return page(r, lists[i])
		}
		op := operations[r.PathValue("part")]
		if op == nil {
			return Refuse(http.StatusNotFound, 10022, "bulk operation not found")
		}
		out := m{"id": op.id, "status": op.status}
		if op.err != "" {
			out["error"] = op.err
		}
		if op.do == nil {
			out["completed"] = op.ready.UTC()
		}
		return Result(out)
	})

	const phase = "http_request_redirect"
	answer := func() Response {
		return Result(m{"id": ruleset, "name": "default", "description": "", "kind": "root", "phase": phase, "version": "3", "last_updated": demoTime, "rules": rules})
	}
	valid := func(fields m) *Response {
		bad := func(format string, args ...any) *Response {
			return refuse(http.StatusBadRequest, 20127, format, args...)
		}
		expression, _ := fields["expression"].(string)
		params, _ := fields["action_parameters"].(m)
		from, _ := params["from_list"].(m)
		name, _ := from["name"].(string)
		key, _ := from["key"].(string)
		switch {
		case strings.TrimSpace(expression) == "" || strings.Count(expression, `"`)%2 != 0 || strings.Count(expression, "(") != strings.Count(expression, ")"):
			return bad("'%s' is not a valid value for expression because the expression is invalid: Filter parsing error", expression)
		case fields["action"] != "redirect":
			return bad("'%v' is not a valid value for action because it is not supported in the phase %s", fields["action"], phase)
		case !slices.ContainsFunc(lists, func(l *list) bool { return l.kind == "redirect" && l.name == name }):
			return bad("'%s' is not a valid value for name because the list does not exist", name)
		case key != "http.request.full_uri" && key != "raw.http.request.full_uri" || !strings.Contains(expression, key):
			return bad("'%s' is not a valid value for key because the expression does not use it", key)
		}
		return nil
	}
	mine("GET /accounts/{account}/rulesets/phases/{phase}/entrypoint", func(r *Request) Response {
		if r.PathValue("account") != AccountID || r.PathValue("phase") != phase || ruleset == "" {
			return Refuse(http.StatusNotFound, 10003, fmt.Sprintf("could not find entrypoint ruleset in the %q phase at the account level", r.PathValue("phase")))
		}
		return answer()
	})
	mine("POST /accounts/{account}/rulesets", func(r *Request) Response {
		var in struct {
			Kind, Phase string
			Rules       []m
		}
		r.Decode(&in)
		if in.Kind != "root" || in.Phase != phase {
			return Refuse(http.StatusBadRequest, 20217, fmt.Sprintf("'%s' is not a valid value for kind", in.Kind))
		}
		if ruleset != "" {
			return Refuse(http.StatusBadRequest, 20217, "'root' is not a valid value for kind because exceeded maximum number of root rulesets for phase "+phase)
		}
		for _, fields := range in.Rules {
			if no := valid(fields); no != nil {
				return *no
			}
			rules = append(rules, rule(fields))
		}
		ruleset = s.ID()
		return answer()
	})
	const set = "/accounts/{account}/rulesets/{ruleset}"
	at := func(pattern string, do func(r *Request, i int) Response) {
		mine(pattern, func(r *Request) Response {
			if r.PathValue("ruleset") != ruleset {
				return Refuse(http.StatusNotFound, 10001, "could not find ruleset")
			}
			i := slices.IndexFunc(rules, func(rule m) bool { return rule["id"] == r.PathValue("rule") })
			if i < 0 && r.PathValue("rule") != "" {
				return Refuse(http.StatusNotFound, 10007, "could not find rule in the ruleset")
			}
			return do(r, i)
		})
	}
	at("POST "+set+"/rules", func(r *Request, _ int) Response {
		fields := m{}
		r.Decode(&fields)
		if no := valid(fields); no != nil {
			return *no
		}
		rules = append(rules, rule(fields))
		return answer()
	})
	at("PATCH "+set+"/rules/{rule}", func(r *Request, i int) Response {
		fields := m{}
		r.Decode(&fields)
		if no := valid(fields); no != nil {
			return *no
		}
		// A definition replaces the whole rule: what it leaves out is gone.
		fields["id"], fields["last_updated"] = rules[i]["id"], time.Now().UTC()
		rules[i] = rule(fields)
		return answer()
	})
	at("DELETE "+set+"/rules/{rule}", func(_ *Request, i int) Response {
		rules = slices.Delete(rules, i, i+1)
		return answer()
	})
}
