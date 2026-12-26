package cftest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, gatewayData) }

// gatewayShared is the ID of the pair of IPv4 addresses that locations share.
const gatewayShared = "0e4a32c6-6fb8-4858-9296-98f51631e8e6"

// gatewayAsked is a domain that is asked for about hourly times an hour, with the decision and the name of the policy it gets.
type gatewayAsked struct {
	name             string
	hourly, decision int
	policy           string
}

// gatewayData answers the account's Gateway policies, DNS locations, lists, categories, applications and DNS queries. What Cloudflare says to a request it refuses is not in its reference, so the messages here say what is wrong in words of their own.
func gatewayData(s *Server) {
	type object = map[string]any
	const day = 24 * time.Hour
	// Its own count, so that the other services' IDs stay as they are.
	made := 0
	digest := func() string {
		made++
		sum := sha256.Sum256([]byte("gateway" + strconv.Itoa(made)))
		return hex.EncodeToString(sum[:])
	}
	uuid := func() string {
		id := digest()
		return id[:8] + "-" + id[8:12] + "-4" + id[13:16] + "-b" + id[17:20] + "-" + id[20:32]
	}
	parse := func(text string) (v any) {
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			panic("cftest: " + err.Error())
		}
		return v
	}
	add := func(list *[]object, o object) string {
		o["id"] = uuid()
		o["created_at"], o["updated_at"] = demoTime.Add(-200*day), demoTime.Add(-time.Duration(3+len(*list)*9)*day)
		*list = append(*list, o)
		return o["id"].(string)
	}
	copied := func(o object) object { return maps.Clone(o) }
	refuse := func(status int, message string) *Response { r := Refuse(status, 1000, message); return &r }

	categories := parse(`[
		{"id":1,"name":"Ads","class":"free","beta":false,"subcategories":[{"id":66,"name":"Advertisements","class":"free"}]},
		{"id":2,"name":"Adult Themes","class":"free","subcategories":[{"id":67,"name":"Adult Themes","class":"free"},{"id":125,"name":"Nudity","class":"free"},{"id":133,"name":"Pornography","class":"free"}]},
		{"id":3,"name":"Business & Economy","class":"free","subcategories":[{"id":75,"name":"Business","class":"free"},{"id":89,"name":"Economy & Finance","class":"free"}]},
		{"id":7,"name":"Entertainment","class":"free","subcategories":[{"id":100,"name":"Gaming","class":"free"},{"id":164,"name":"Video Streaming","class":"free"}]},
		{"id":8,"name":"Gambling","class":"free","subcategories":[{"id":99,"name":"Gambling","class":"free"}]},
		{"id":21,"name":"Security threats","class":"premium","subcategories":[{"id":68,"name":"Anonymizer","class":"premium"},{"id":80,"name":"Command and Control & Botnet","class":"premium"},{"id":83,"name":"Cryptomining","class":"premium"},{"id":117,"name":"Malware","class":"premium"},{"id":131,"name":"Phishing","class":"premium"},{"id":151,"name":"Spam","class":"premium"},{"id":175,"name":"DNS Tunneling","class":"premium"}]},
		{"id":24,"name":"Society & Lifestyle","class":"free","subcategories":[{"id":149,"name":"Social Networks","class":"free"}]},
		{"id":26,"name":"Technology","class":"free","subcategories":[{"id":184,"name":"Artificial Intelligence","class":"free"}]},
		{"id":31,"name":"Always blocked","class":"blocked","subcategories":[{"id":170,"name":"Child Abuse","class":"blocked"}]},
		{"id":32,"name":"Security Risks","class":"premium","subcategories":[{"id":128,"name":"Parked & For Sale Domains","class":"premium"},{"id":169,"name":"New Domains","class":"premium"},{"id":177,"name":"Newly Seen Domains","class":"premium"}]}]`)
	apps := parse(`[
		{"id":25,"name":"Artificial Intelligence","description":"Assistants and models"},{"id":7,"name":"File Sharing","description":"Storage and transfer"},{"id":3,"name":"Collaboration & Online Meetings","description":"Chat and calls"},{"id":12,"name":"Social Networking","description":"Networks"},
		{"id":505,"name":"Slack","application_type_id":3},{"id":519,"name":"Zoom","application_type_id":3},{"id":554,"name":"Dropbox","application_type_id":7},{"id":556,"name":"WeTransfer","application_type_id":7},{"id":1199,"name":"ChatGPT","application_type_id":25},{"id":2020,"name":"Claude","application_type_id":25},{"id":784,"name":"Reddit","application_type_id":12}]`)

	var lists, locations, rules []object
	items := map[string][]object{}
	list := func(kind, name, description string, values ...string) string {
		id := add(&lists, object{"name": name, "description": description, "type": kind})
		for i, v := range values {
			value, note, _ := strings.Cut(v, "|")
			item := object{"value": value, "created_at": demoTime.Add(-time.Duration(i) * time.Hour)}
			if note != "" {
				item["description"] = note
			}
			items[id] = append(items[id], item)
		}
		return id
	}
	var many []string
	for i := range 124 {
		many = append(many, fmt.Sprintf("tracker-%03d.example.net", i+1))
	}
	blocked := list("DOMAIN", "Blocked domains", "Reported by the team", append([]string{"free-gifts.example.org|Phishing, reported in May", "login-acme.example.net|Imitates our sign-in"}, many...)...)
	vendors := list("DOMAIN", "Vendors", "", "status.example.org", "billing.example.org|Invoices", "xn--fsqu00a.example")
	list("IP", "Office networks", "", "203.0.113.0/24|Berlin", "198.51.100.0/24|Lisbon", "2001:db8:40::/48")
	list("URL", "Risky downloads", "", "https://files.example.net/tools/")
	list("SERIAL", "Company laptops", "", "C02ACME0001|Maya", "C02ACME0002|Leo")
	list("CATEGORY", "Distractions", "Social and video", "149", "164")
	for _, l := range accessLists {
		lists = append(lists, object{"id": l.id, "name": l.name, "description": "", "type": l.kind, "created_at": demoTime.Add(-300 * day), "updated_at": demoTime.Add(-20 * day)})
		for _, v := range l.items {
			items[l.id] = append(items[l.id], object{"value": v, "created_at": demoTime.Add(-300 * day)})
		}
	}

	location := func(name string, more object) string {
		sub := digest()[:10]
		o := object{"name": name, "client_default": false, "ecs_support": false, "dns64_enabled": false, "doh_subdomain": sub, "ip": "2001:db8:a8::" + sub[:4] + ":" + sub[4:8], "ipv4_destination": "192.0.2.5", "ipv4_destination_backup": "192.0.2.6", "dns_destination_ips_id": gatewayShared, "dns_destination_ipv6_block_id": nil,
			"networks": nil, "endpoints": parse(`{"doh":{"enabled":true,"networks":null,"require_token":false},"dot":{"enabled":true,"networks":null},"ipv4":{"enabled":false},"ipv6":{"enabled":false,"networks":null}}`)}
		maps.Copy(o, more)
		return add(&locations, o)
	}
	location("Berlin office", object{"networks": parse(`[{"network":"203.0.113.0/24"},{"network":"203.0.113.128/25"}]`), "ecs_support": true, "max_ttl": object{"mode": "override", "ttl_secs": 300},
		"endpoints": parse(`{"doh":{"enabled":true,"networks":[{"network":"203.0.113.0/24"}],"require_token":false},"dot":{"enabled":true,"networks":null},"ipv4":{"enabled":true},"ipv6":{"enabled":true,"networks":null}}`)})
	guests := location("Guest Wi-Fi", object{"networks": parse(`[{"network":"198.51.100.24/32"}]`), "endpoints": parse(`{"doh":{"enabled":false},"dot":{"enabled":false},"ipv4":{"enabled":true},"ipv6":{"enabled":false}}`)})
	location("Roaming devices", object{"client_default": true, "dns64_enabled": true})
	// One from before endpoints were a choice.
	location("Warehouse", object{"endpoints": nil, "ipv4_destination": "198.51.100.140", "ipv4_destination_backup": "198.51.100.141", "dns_destination_ips_id": uuid()})

	rule := func(kind, action, name string, precedence int, traffic string, more object) string {
		o := object{"name": name, "description": "", "action": action, "enabled": true, "filters": []any{kind}, "precedence": precedence, "traffic": traffic, "identity": "", "device_posture": "", "version": 1, "read_only": false, "sharable": false, "source_account": "", "warning_status": nil, "expiration": nil, "schedule": nil, "deleted_at": nil,
			"rule_settings": object{"block_page_enabled": false, "block_reason": "", "override_ips": nil, "override_host": "", "ip_categories": false, "notification_settings": nil}}
		maps.Copy(o, more)
		return add(&rules, o)
	}
	rule("dns", "block", "Acme Group baseline", 1, `any(dns.security_category[*] in {80 117 131})`, object{"read_only": true, "source_account": "Acme Group"})
	rule("dns", "allow", "Vendors", 1000, `any(domains[*] in $`+vendors+`)`, object{"rule_settings": object{"insecure_disable_dnssec_validation": true, "ip_categories": true}})
	rule("dns", "block", "Security threats", 2000, `any(security_categories[*] in {68 80 83 117 131 151 175})`, object{"description": "Malware, phishing and the like", "rule_settings": object{"block_page_enabled": true, "block_reason": "This site is not safe.", "ip_categories": true, "notification_settings": object{"enabled": true, "msg": "Blocked by Acme IT"}}})
	rule("dns", "block", "Blocked domains", 2001, `any(dns.domains[*] in $`+strings.ReplaceAll(blocked, "-", "")+`)`, nil)
	rule("dns", "override", "Wiki inside", 3000, `host == "wiki.example.com"`, object{"rule_settings": object{"override_ips": []any{"10.20.0.15", "10.20.0.16"}}})
	rule("dns", "safesearch", "Safe search for guests", 4000, `dns.location in {"`+guests+`"}`, nil)
	rule("dns", "block", "No file sharing for contractors", 5000, `any(app.type.ids[*] in {7}) and not(any(app.ids[*] in {554}))`, object{"identity": `any(identity.groups.name[*] in {"Contractors"})`})
	rule("dns", "block", "Work hours", 6000, `any(content_categories[*] in {7 100 164 149})`, object{"enabled": false, "schedule": object{"mon": "09:00-17:00", "tue": "09:00-17:00", "time_zone": "Europe/Berlin"}})
	rule("dns", "block", "Archives and odd records", 7000, `any(domains[*] matches ".*\\.zip$") or dns.query_rtype == "TXT" and not(any(domains[*] == "example.com"))`, nil)
	rule("l4", "block", "No SMB to the internet", 8000, `net.dst.port == 445 and not(net.dst.ip in {10.0.0.0/8})`, nil)
	rule("l4", "allow", "Production SSH", 9000, `net.dst.ip in {10.20.0.0/24} and net.dst.port == 22`, object{"identity": `any(identity.groups.name[*] in {"Engineering"})`, "device_posture": `any(device_posture.checks.passed[*] in {"` + uuid() + `"})`, "rule_settings": object{"audit_ssh": object{"command_logging": true}, "check_session": object{"enforce": true, "duration": "12h0m0s"}}})
	rule("http", "off", "Do not inspect banks", 10000, `any(content_categories[*] in {89})`, nil)
	rule("http", "isolate", "Isolate unknown sites", 11000, `any(content_categories[*] in {169 177})`, object{"rule_settings": object{"biso_admin_controls": object{"dcp": true, "dp": true}}})
	rule("http", "block", "Uploads to AI", 12000, `any(app.type.ids[*] in {25}) and http.request.method == "POST"`, object{"enabled": false})
	rule("egress", "egress", "Fixed address for the bank", 13000, `any(net.sni.domains[*] == "bank.example.org")`, object{"rule_settings": object{"egress": object{"ipv4": "203.0.113.77"}}})

	const base = "/accounts/{account}/gateway/"
	mine := func(r *Request, list []object) []object {
		if r.PathValue("account") != AccountID {
			return []object{}
		}
		return append([]object{}, list...)
	}
	find := func(r *Request, list []object) object {
		for _, o := range mine(r, list) {
			if o["id"] == r.PathValue("id") {
				return o
			}
		}
		return nil
	}
	body := func(r *Request) object {
		in := object{}
		r.Decode(&in)
		return in
	}
	text := func(o object, key string) string { v, _ := o[key].(string); return v }
	missing := func(what string) Response { return Refuse(http.StatusNotFound, 1001, what+" not found") }

	// Policies. check is what the API would say of a request, nil when it takes it.
	actions := map[string][]string{"dns": {"allow", "block", "override", "safesearch", "ytrestricted"}, "l4": {"allow", "block", "audit_ssh", "l4_override"}, "http": {"allow", "block", "scan", "noscan", "isolate", "noisolate", "off", "quarantine", "redirect"}, "egress": {"egress"}, "dns_resolver": {"resolve"}}
	check := func(in object, self any) *Response {
		if text(in, "name") == "" {
			return refuse(http.StatusBadRequest, "invalid rule: name is required")
		}
		kinds, _ := in["filters"].([]any)
		if len(kinds) != 1 {
			return refuse(http.StatusBadRequest, "invalid rule: exactly one filter is required")
		}
		kind, _ := kinds[0].(string)
		if !slices.Contains(actions[kind], text(in, "action")) {
			return refuse(http.StatusBadRequest, "invalid rule: action "+text(in, "action")+" is not supported for "+kind)
		}
		if text(in, "traffic")+text(in, "identity")+text(in, "device_posture") == "" {
			return refuse(http.StatusBadRequest, "invalid rule: a filter expression is required")
		}
		if why := gatewayWrong(text(in, "traffic")); why != "" {
			return refuse(http.StatusBadRequest, "invalid rule: filter parsing error: "+why)
		}
		for _, m := range regexp.MustCompile(`\$([0-9a-f-]+)`).FindAllStringSubmatch(text(in, "traffic")+" "+text(in, "identity")+" "+text(in, "device_posture"), -1) {
			if !slices.ContainsFunc(lists, func(l object) bool {
				return strings.ReplaceAll(l["id"].(string), "-", "") == strings.ReplaceAll(m[1], "-", "")
			}) {
				return refuse(http.StatusBadRequest, "invalid rule: list "+m[1]+" does not exist")
			}
		}
		settings, _ := in["rule_settings"].(object)
		ips, _ := settings["override_ips"].([]any)
		if in["action"] == "override" && (len(ips) > 0) == (text(settings, "override_host") != "") {
			return refuse(http.StatusBadRequest, "invalid rule: override takes either override_host or override_ips")
		}
		if in["action"] != "override" && (len(ips) > 0 || text(settings, "override_host") != "") {
			return refuse(http.StatusBadRequest, "invalid rule: override settings need the action override")
		}
		if in["action"] != "block" && settings["block_page_enabled"] == true {
			return refuse(http.StatusBadRequest, "invalid rule: the block page needs the action block")
		}
		for _, o := range rules {
			at, given := in["precedence"].(float64)
			if other, _ := o["precedence"].(int); given && o["id"] != self && float64(other) == at {
				return refuse(http.StatusBadRequest, "invalid rule: precedence is already in use")
			}
		}
		return nil
	}
	fill := func(o, in object) {
		at := o["precedence"]
		for _, k := range []string{"name", "description", "action", "enabled", "filters", "traffic", "identity", "device_posture", "expiration", "schedule", "rule_settings"} {
			o[k] = in[k]
		}
		if v, ok := in["precedence"].(float64); ok {
			at = int(v)
		}
		if o["enabled"] == nil {
			o["enabled"] = false
		}
		o["precedence"], o["updated_at"] = at, time.Now().UTC()
		o["version"] = o["version"].(int) + 1
	}
	s.Handle("GET "+base+"rules", func(r *Request) Response { return Result(mine(r, rules)) })
	s.Handle("GET "+base+"rules/{id}", func(r *Request) Response {
		if o := find(r, rules); o != nil {
			return Result(o)
		}
		return missing("rule")
	})
	s.Handle("POST "+base+"rules", func(r *Request) Response {
		in := body(r)
		if no := check(in, nil); no != nil {
			return *no
		}
		last := 0
		for _, o := range rules {
			last = max(last, o["precedence"].(int))
		}
		o := object{"id": uuid(), "created_at": time.Now().UTC(), "version": 0, "read_only": false, "sharable": false, "source_account": "", "precedence": last + 1000 + made%100}
		fill(o, in)
		rules = append(rules, o)
		return Result(o)
	})
	s.Handle("PUT "+base+"rules/{id}", func(r *Request) Response {
		o := find(r, rules)
		if o == nil {
			return missing("rule")
		}
		if o["read_only"] == true {
			return *refuse(http.StatusForbidden, "rule is shared from another account and cannot be changed")
		}
		in := body(r)
		if no := check(in, o["id"]); no != nil {
			return *no
		}
		fill(o, in)
		return Result(o)
	})
	s.Handle("DELETE "+base+"rules/{id}", func(r *Request) Response {
		o := find(r, rules)
		if o == nil {
			return missing("rule")
		}
		if o["read_only"] == true {
			return *refuse(http.StatusForbidden, "rule is shared from another account and cannot be deleted")
		}
		rules = slices.DeleteFunc(rules, func(x object) bool { return x["id"] == o["id"] })
		return Result(object{})
	})

	// Lists. added checks values for the list id and adds them.
	shownList := func(l object) object {
		out := copied(l)
		out["count"] = len(items[l["id"].(string)])
		return out
	}
	added := func(id, kind string, list any) *Response {
		values, _ := list.([]any)
		now := slices.Clone(items[id])
		for _, v := range values {
			in, _ := v.(object)
			value := text(in, "value")
			ok := value != ""
			switch kind {
			case "IP":
				_, noAddr := netip.ParseAddr(value)
				_, noPrefix := netip.ParsePrefix(value)
				ok = noAddr == nil || noPrefix == nil
			case "DOMAIN":
				ok = strings.Contains(value, ".") && !strings.ContainsAny(value, "*/ :")
			case "URL":
				ok = strings.Contains(value, "://")
			}
			if !ok {
				return refuse(http.StatusBadRequest, "invalid list item: "+value)
			}
			if slices.ContainsFunc(now, func(o object) bool { return o["value"] == value }) {
				return refuse(http.StatusBadRequest, "duplicate list item: "+value)
			}
			in["created_at"] = time.Now().UTC()
			now = append(now, in)
		}
		if len(now) > 1000 {
			return refuse(http.StatusBadRequest, "list exceeds the maximum of 1000 items")
		}
		items[id] = now
		return nil
	}
	s.Handle("GET "+base+"lists", func(r *Request) Response {
		out := []object{}
		for _, l := range mine(r, lists) {
			out = append(out, shownList(l))
		}
		return Result(out)
	})
	s.Handle("GET "+base+"lists/{id}", func(r *Request) Response {
		if l := find(r, lists); l != nil {
			return Result(shownList(l))
		}
		return missing("list")
	})
	s.Handle("GET "+base+"lists/{id}/items", func(r *Request) Response {
		if l := find(r, lists); l != nil {
			return Page(r, items[l["id"].(string)])
		}
		return missing("list")
	})
	s.Handle("POST "+base+"lists", func(r *Request) Response {
		in := body(r)
		kind := text(in, "type")
		if text(in, "name") == "" || !slices.Contains([]string{"SERIAL", "URL", "DOMAIN", "EMAIL", "IP", "CATEGORY", "LOCATION", "DEVICE", "AAGUID"}, kind) {
			return *refuse(http.StatusBadRequest, "invalid list: name and type are required")
		}
		l := object{"id": uuid(), "name": in["name"], "description": text(in, "description"), "type": kind, "created_at": time.Now().UTC(), "updated_at": time.Now().UTC()}
		if no := added(l["id"].(string), kind, in["items"]); no != nil {
			return *no
		}
		lists = append(lists, l)
		return Result(shownList(l))
	})
	s.Handle("PUT "+base+"lists/{id}", func(r *Request) Response {
		l, in := find(r, lists), body(r)
		if l == nil {
			return missing("list")
		}
		if text(in, "name") == "" {
			return *refuse(http.StatusBadRequest, "invalid list: name is required")
		}
		l["name"], l["description"], l["updated_at"] = in["name"], text(in, "description"), time.Now().UTC()
		return Result(shownList(l))
	})
	s.Handle("PATCH "+base+"lists/{id}", func(r *Request) Response {
		l, in := find(r, lists), body(r)
		if l == nil {
			return missing("list")
		}
		id := l["id"].(string)
		if no := added(id, text(l, "type"), in["append"]); no != nil {
			return *no
		}
		gone, _ := in["remove"].([]any)
		items[id] = slices.DeleteFunc(items[id], func(o object) bool { return slices.Contains(gone, o["value"]) })
		l["updated_at"] = time.Now().UTC()
		return Result(shownList(l))
	})
	s.Handle("DELETE "+base+"lists/{id}", func(r *Request) Response {
		l := find(r, lists)
		if l == nil {
			return missing("list")
		}
		id := l["id"].(string)
		for _, o := range rules {
			if strings.Contains(strings.ReplaceAll(text(o, "traffic")+text(o, "identity")+text(o, "device_posture"), "-", ""), strings.ReplaceAll(id, "-", "")) {
				return *refuse(http.StatusBadRequest, "list is used by the rule "+text(o, "name"))
			}
		}
		lists = slices.DeleteFunc(lists, func(x object) bool { return x["id"] == id })
		delete(items, id)
		return Result(object{})
	})

	// Locations.
	place := func(o, in object, self any) *Response {
		if text(in, "name") == "" {
			return refuse(http.StatusBadRequest, "invalid location: name is required")
		}
		on := func(e string) bool {
			endpoints, _ := in["endpoints"].(object)
			one, _ := endpoints[e].(object)
			return in["endpoints"] == nil || one["enabled"] == true
		}
		networks, _ := in["networks"].([]any)
		shared := in["dns_destination_ips_id"] == nil || in["dns_destination_ips_id"] == gatewayShared
		if on("ipv4") && in["endpoints"] != nil && len(networks) == 0 && shared {
			return refuse(http.StatusBadRequest, "invalid location: the IPv4 endpoint needs at least one source network")
		}
		if in["client_default"] == true && !on("doh") {
			return refuse(http.StatusBadRequest, "invalid location: the default location needs the DoH endpoint")
		}
		for _, n := range networks {
			value, _ := n.(object)["network"].(string)
			if _, err := netip.ParsePrefix(value); err != nil {
				return refuse(http.StatusBadRequest, "invalid location: "+value+" is not a network")
			}
			for _, other := range locations {
				theirs, _ := other["networks"].([]any)
				if other["id"] != self && slices.ContainsFunc(theirs, func(t any) bool { return t.(object)["network"] == value }) {
					return refuse(http.StatusConflict, "Your source IPv4 address is taken")
				}
			}
		}
		for _, k := range []string{"name", "client_default", "ecs_support", "dns64_enabled", "endpoints", "networks", "max_ttl"} {
			o[k] = in[k]
		}
		if in["client_default"] == true {
			for _, other := range locations {
				other["client_default"] = other["id"] == self
			}
		}
		o["updated_at"] = time.Now().UTC()
		return nil
	}
	s.Handle("GET "+base+"locations", func(r *Request) Response { return Result(mine(r, locations)) })
	s.Handle("GET "+base+"locations/{id}", func(r *Request) Response {
		if o := find(r, locations); o != nil {
			return Result(o)
		}
		return missing("location")
	})
	s.Handle("POST "+base+"locations", func(r *Request) Response {
		sub := digest()[:10]
		o := object{"id": uuid(), "created_at": time.Now().UTC(), "doh_subdomain": sub, "ip": "2001:db8:a8::" + sub[:4] + ":" + sub[4:8], "ipv4_destination": "192.0.2.5", "ipv4_destination_backup": "192.0.2.6", "dns_destination_ips_id": gatewayShared}
		if no := place(o, body(r), nil); no != nil {
			return *no
		}
		locations = append(locations, o)
		return Result(o)
	})
	s.Handle("PUT "+base+"locations/{id}", func(r *Request) Response {
		o := find(r, locations)
		if o == nil {
			return missing("location")
		}
		if no := place(o, body(r), o["id"]); no != nil {
			return *no
		}
		return Result(o)
	})
	s.Handle("DELETE "+base+"locations/{id}", func(r *Request) Response {
		o := find(r, locations)
		if o == nil {
			return missing("location")
		}
		if o["client_default"] == true {
			return *refuse(http.StatusBadRequest, "the default location cannot be deleted")
		}
		locations = slices.DeleteFunc(locations, func(x object) bool { return x["id"] == o["id"] })
		return Result(object{})
	})

	s.Handle("GET "+base+"categories", func(*Request) Response { return Result(categories) })
	s.Handle("GET "+base+"app_types", func(*Request) Response { return Result(apps) })

	// The DNS queries, as groups by whichever dimensions are asked for. Each hour has some for every name below.
	id := func(name string) string {
		for _, o := range rules {
			if o["name"] == name {
				return o["id"].(string)
			}
		}
		return ""
	}
	asked := []gatewayAsked{{"app.example.com", 940, 5, ""}, {"www.example.com", 610, 5, ""}, {"api.example.com", 580, 5, ""}, {"telemetry.example.net", 330, 5, ""}, {"wiki.example.com", 210, 8, "Wiki inside"}, {"status.example.org", 190, 10, "Vendors"}, {"billing.example.org", 60, 10, "Vendors"},
		{"tracker-007.example.net", 240, 9, "Blocked domains"}, {"tracker-031.example.net", 120, 9, "Blocked domains"}, {"free-gifts.example.org", 14, 9, "Blocked domains"}, {"login-acme.example.net", 9, 9, "Blocked domains"}, {"miner.example.net", 22, 9, "Security threats"}, {"beacon.example.org", 7, 9, "Acme Group baseline"}, {"search.example.org", 85, 7, "Safe search for guests"}, {"printer.example.com", 40, 4, ""}, {"never.example.net", 1, 6, ""}}
	for i := range 60 {
		asked = append(asked, gatewayAsked{fmt.Sprintf("host-%02d.example.com", i+1), 36 - i/2, 5, ""})
	}
	s.HandleGraphQL("gatewayResolverQueriesAdaptiveGroups", func(r *Request) Response {
		var in struct {
			Query     string
			Variables struct{ Account, From, To string }
		}
		r.Decode(&in)
		groups := []object{}
		from, _ := time.Parse(time.RFC3339, in.Variables.From)
		to, _ := time.Parse(time.RFC3339, in.Variables.To)
		_, dimensions, _ := strings.Cut(in.Query, "dimensions {")
		blocked := func(decision int) bool { return slices.Contains([]int{2, 3, 6, 9}, decision) }
		at := map[string]object{}
		for hour := from.Truncate(time.Hour); in.Variables.Account == AccountID && !hour.After(to); hour = hour.Add(time.Hour) {
			// Busy by day and calm by night, and never twice the same.
			shape := 0.55 + 0.35*math.Sin(float64(hour.Hour()-9)*math.Pi/12) + 0.1*float64(hour.Hour()*7%10)/10
			for _, a := range asked {
				if strings.Contains(in.Query, "resolverDecision_in:") && !blocked(a.decision) || strings.Contains(in.Query, "resolverDecision_notin:") && blocked(a.decision) {
					continue
				}
				d := object{}
				for _, name := range strings.Fields(dimensions) {
					switch name {
					case "datetimeHour":
						d["time"] = hour.Format(time.RFC3339)
					case "date":
						d["time"] = hour.Format(time.DateOnly)
					case "resolverDecision":
						d[name] = a.decision
					case "queryName":
						d[name] = a.name
					case "policyId":
						d[name] = id(a.policy)
					case "policyName":
						d[name] = a.policy
					}
				}
				key := fmt.Sprint(d)
				if at[key] == nil {
					at[key] = object{"count": 0, "dimensions": d}
					groups = append(groups, at[key])
				}
				at[key]["count"] = at[key]["count"].(int) + int(math.Ceil(float64(a.hourly)*shape))
			}
		}
		slices.SortStableFunc(groups, func(a, b object) int { return b["count"].(int) - a["count"].(int) })
		if m := regexp.MustCompile(`limit: (\d+)`).FindStringSubmatch(in.Query); m != nil {
			limit, _ := strconv.Atoi(m[1])
			groups = groups[:min(len(groups), limit)]
		}
		out, _ := json.Marshal(object{"data": object{"viewer": object{"accounts": []any{object{"groups": groups}}}}, "errors": nil})
		return Raw("application/json", out)
	})
}

// gatewayWrong is what is wrong with the form of an expression, empty for nothing: a quote or a bracket that has no other, or words that compare nothing.
func gatewayWrong(expression string) string {
	if expression == "" {
		return ""
	}
	var open []byte
	quoted := false
	for i := 0; i < len(expression); i++ {
		switch b := expression[i]; {
		case quoted && b == '\\':
			i++
		case b == '"':
			quoted = !quoted
		case quoted:
		case b == '(' || b == '{' || b == '[':
			open = append(open, map[byte]byte{'(': ')', '{': '}', '[': ']'}[b])
		case b == ')' || b == '}' || b == ']':
			if len(open) == 0 || open[len(open)-1] != b {
				return "unexpected " + string(b)
			}
			open = open[:len(open)-1]
		}
	}
	switch {
	case quoted:
		return "missing ending quote"
	case len(open) > 0:
		return "expected " + string(open[len(open)-1])
	case !regexp.MustCompile(`[=<>&~]| in | matches | contains `).MatchString(expression):
		return "expected an operator"
	}
	return ""
}
