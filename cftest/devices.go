package cftest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

func init() { services = append(services, devicesData) }

// devicesData answers the account's devices, their registrations and the profiles of the client. What Cloudflare says to a request it refuses is not in its reference, so the messages here say what is wrong in words of their own.
func devicesData(s *Server) {
	type object = map[string]any
	const day = 24 * time.Hour
	// Its own count, so that the other services' IDs stay as they are.
	made := 0
	uuid := func() string {
		made++
		sum := sha256.Sum256([]byte("devices" + strconv.Itoa(made)))
		id := hex.EncodeToString(sum[:])
		return id[:8] + "-" + id[8:12] + "-4" + id[13:16] + "-b" + id[17:20] + "-" + id[20:32]
	}
	refuse := func(status int, message string) *Response { r := Refuse(status, 2000, message); return &r }
	missing := func(what string) Response { return Refuse(http.StatusNotFound, 2001, what+" not found") }
	text := func(o object, key string) string { v, _ := o[key].(string); return v }

	// Profiles, with the lists that have paths of their own.
	usual := object{"default": true, "enabled": true, "description": "", "gateway_unique_id": "1f5b2c", "service_mode_v2": object{"mode": "warp"}, "tunnel_protocol": "masque", "switch_locked": false, "allow_mode_switch": false, "allowed_to_leave": true, "allow_updates": false, "exclude_office_ips": false, "disable_auto_fallback": false, "auto_connect": 0, "captive_portal": 180, "support_url": "https://support.example.com", "lan_allow_minutes": nil, "virtual_networks": nil}
	profile := func(name string, precedence int, match string, more object) object {
		o := maps.Clone(usual)
		maps.Copy(o, object{"default": false, "policy_id": uuid(), "name": name, "precedence": precedence, "match": match, "profile_type": "warp"})
		maps.Copy(o, more)
		return o
	}
	engineers := profile("Engineers", 100, `any(identity.groups.name[*] in {"Engineering"})`, object{"description": "Private networks of all offices", "allow_mode_switch": true, "lan_allow_minutes": 30})
	contractors := profile("Contractors", 200, `identity.email matches ".*@contractors.example.com"`, object{"switch_locked": true, "allowed_to_leave": false, "auto_connect": 300, "tunnel_protocol": "wireguard"})
	kiosks := profile("Kiosks", 300, `os.name == "windows" and network == "Berlin office"`, object{"enabled": false, "service_mode_v2": object{"mode": "proxy", "port": 40000}, "allowed_to_leave": false, "switch_locked": true})
	profiles := []object{engineers, contractors, kiosks}

	route := func(to, description string) object {
		key := "host"
		if _, err := netip.ParsePrefix(to); err == nil {
			key = "address"
		}
		o := object{key: to}
		if description != "" {
			o["description"] = description
		}
		return o
	}
	local := func(suffix, description string, servers ...string) object {
		o := object{"suffix": suffix}
		if description != "" {
			o["description"] = description
		}
		if len(servers) > 0 {
			o["dns_server"] = servers
		}
		return o
	}
	usualRoutes := []object{route("10.0.0.0/8", "Private network"), route("100.64.0.0/10", "Carrier-grade NAT"), route("169.254.0.0/16", "Link-local"), route("172.16.0.0/12", "Private network"), route("192.168.0.0/16", "Private network"), route("224.0.0.0/24", "Multicast"), route("240.0.0.0/4", ""), route("255.255.255.255/32", "Broadcast"), route("fe80::/10", "Link-local"), route("fd00::/8", "Private network"), route("ff02::/16", "Multicast"), route("meet.example.org", "Video calls")}
	usualLocals := []object{local("intranet", ""), local("internal", ""), local("private", ""), local("localdomain", ""), local("domain", ""), local("lan", ""), local("home", ""), local("host", ""), local("corp", ""), local("local", ""), local("localhost", ""), local("home.arpa", ""), local("invalid", ""), local("test", "")}
	// lists are the split tunnels and the local domains by profile, the default one's under "". A profile has either an include or an exclude.
	lists := map[string]map[string][]object{
		"":                             {"exclude": usualRoutes, "fallback_domains": usualLocals},
		text(engineers, "policy_id"):   {"include": {route("10.20.0.0/16", "Offices"), route("2001:db8:40::/48", ""), route("*.intra.example.com", "Wiki and tickets")}, "fallback_domains": append(slices.Clone(usualLocals), local("intra.example.com", "Wiki and tickets", "10.20.0.53", "10.20.1.53"))},
		text(contractors, "policy_id"): {"exclude": usualRoutes[:4], "fallback_domains": usualLocals},
		text(kiosks, "policy_id"):      {"exclude": usualRoutes, "fallback_domains": {}},
	}

	// Devices.
	var devices, registrations []object
	device := func(name, email, user, system, version, extra, maker, model, serial, client string, under object, seen time.Duration, revoked bool) {
		id, created := uuid(), demoTime.Add(-time.Duration(90+len(devices)*11)*day)
		var last any
		if seen >= 0 {
			last = demoTime.Add(-seen)
		}
		owner := object{"id": uuid(), "email": email, "name": user}
		named := object{"id": under["policy_id"], "name": under["name"], "default": under["default"], "deleted": false, "updated_at": created}
		if under["default"] == true {
			named["id"], named["name"] = "default", "Default"
		}
		n := len(devices) + 2
		r := object{"id": uuid(), "created_at": created, "updated_at": created, "last_seen_at": last, "device": object{"id": id, "name": name, "client_version": client}, "key": "demo-public-key-" + strconv.Itoa(n), "key_type": "secp256r1", "tunnel_type": "masque", "registration_type": "warp", "policy": named, "user": owner, "virtual_ipv4": fmt.Sprintf("100.96.0.%d", n), "virtual_ipv6": fmt.Sprintf("2606:4700:0:cf1:db8::%x", n), "revoked_at": nil, "deleted_at": nil}
		if revoked {
			r["revoked_at"] = demoTime.Add(-2 * day)
		}
		registrations = append(registrations, r)
		o := object{"id": id, "name": name, "created_at": created, "updated_at": created, "last_seen_at": last, "device_type": system, "os_version": version, "os_version_extra": extra, "manufacturer": maker, "model": model, "serial_number": serial, "client_version": client, "mac_address": fmt.Sprintf("00-00-5e-00-53-%02x", n), "hardware_id": uuid(), "tags": object{}, "deleted_at": nil, "last_seen_user": owner, "last_seen_registration": object{"policy": named}}
		if email == "" {
			o["last_seen_user"], r["user"] = nil, nil
		}
		devices = append(devices, o)
	}
	device("Maya's MacBook Pro", "maya@example.com", "Maya Lindqvist", "mac", "15.6.0", "", "Apple Inc.", "MacBookPro18,3", "C02ACME0001", "2026.4.1350.0", engineers, 4*time.Minute, false)
	device("ACME-LT-014", "leo@example.com", "Leo Fontaine", "windows", "10.0.26100", "4652", "LENOVO", "ThinkPad X1 Carbon Gen 12", "PF4ACME14", "2026.4.1350.0", usual, 26*time.Minute, false)
	device("ines-workstation", "ines@example.com", "Inês Duarte", "linux", "6.8.0", "Ubuntu 24.04", "Framework", "Laptop 13", "FRACME0007", "2026.3.980.0", engineers, 5*time.Hour, false)
	device("Pixel 9", "leo@example.com", "Leo Fontaine", "android", "16", "", "Google", "Pixel 9", "", "2.4.2", usual, 9*time.Hour, false)
	device("Aiko's iPhone", "aiko@example.com", "Aiko Mori", "ios", "26.1", "", "Apple", "iPhone17,1", "", "1.13", usual, 30*time.Hour, false)
	device("CONTRACT-03", "sam@contractors.example.com", "Sam Okafor", "windows", "10.0.22631", "5909", "Dell Inc.", "Latitude 5450", "ACME5450", "2026.1.150.0", contractors, 6*day, true)
	device("berlin-scanner", "", "", "linux", "6.1.0", "Debian 12", "", "", "", "2026.1.150.0", usual, 19*day, false)
	device("", "tomas@example.com", "Tomás Rey", "chromeos", "137.0", "", "Google", "Chromebook", "", "2.3.9", usual, -1, false)
	for i := range 50 {
		device(fmt.Sprintf("training-%02d", i+1), "training@example.com", "Training room", "windows", "10.0.22631", "5909", "HP", "ProBook 440", fmt.Sprintf("ACMETR%02d", i+1), "2025.9.558.0", usual, time.Duration(60+i)*day, i%10 == 9)
	}
	// Maya had her laptop before it was set up anew.
	old := maps.Clone(registrations[0])
	maps.Copy(old, object{"id": uuid(), "created_at": demoTime.Add(-400 * day), "last_seen_at": demoTime.Add(-91 * day), "revoked_at": demoTime.Add(-90 * day), "virtual_ipv4": "100.96.0.201", "virtual_ipv6": "2606:4700:0:cf1:db8::c9"})
	registrations = append(registrations, old)

	active := func(id any) (n int) {
		for _, r := range registrations {
			if r["device"].(object)["id"] == id && r["revoked_at"] == nil {
				n++
			}
		}
		return n
	}
	shown := func(d object) object {
		out := maps.Clone(d)
		out["active_registrations"] = active(d["id"])
		return out
	}
	const base = "/accounts/{account}/devices/"
	mine := func(r *Request, list []object) []object {
		if r.PathValue("account") != AccountID {
			return []object{}
		}
		return list
	}
	find := func(r *Request, list []object, key string) object {
		for _, o := range mine(r, list) {
			if o[key] == r.PathValue("id") {
				return o
			}
		}
		return nil
	}
	s.Handle("GET "+base+"physical-devices", func(r *Request) Response {
		q := r.URL.Query()
		out := []object{}
		for _, d := range mine(r, devices) {
			d = shown(d)
			user, _ := d["last_seen_user"].(object)
			about := strings.ToLower(strings.Join([]string{text(d, "name"), text(d, "model"), text(d, "serial_number"), text(user, "email"), text(user, "name")}, "\n"))
			some := d["active_registrations"].(int) > 0
			if access := q.Get("active_registrations"); strings.Contains(about, strings.ToLower(q.Get("search"))) && (access == "include" || some == (access != "exclude")) {
				out = append(out, d)
			}
		}
		if q.Get("sort_by") == "last_seen_at" {
			slices.SortStableFunc(out, func(a, b object) int {
				at := func(o object) time.Time { t, _ := o["last_seen_at"].(time.Time); return t }
				return at(b).Compare(at(a))
			})
		}
		return Page(r, out)
	})
	s.Handle("GET "+base+"physical-devices/{id}", func(r *Request) Response {
		if d := find(r, devices, "id"); d != nil {
			return Result(shown(d))
		}
		return missing("device")
	})
	s.Handle("POST "+base+"physical-devices/{id}/revoke", func(r *Request) Response {
		d := find(r, devices, "id")
		if d == nil {
			return missing("device")
		}
		for _, o := range registrations {
			if o["device"].(object)["id"] == d["id"] && o["revoked_at"] == nil {
				o["revoked_at"] = time.Now().UTC()
			}
		}
		return Result(nil)
	})
	s.Handle("DELETE "+base+"physical-devices/{id}", func(r *Request) Response {
		d := find(r, devices, "id")
		if d == nil {
			return missing("device")
		}
		devices = slices.DeleteFunc(devices, func(o object) bool { return o["id"] == d["id"] })
		registrations = slices.DeleteFunc(registrations, func(o object) bool { return o["device"].(object)["id"] == d["id"] })
		return Result(nil)
	})
	s.Handle("GET "+base+"registrations", func(r *Request) Response {
		q := r.URL.Query()
		out := []object{}
		for _, o := range mine(r, registrations) {
			revoked := o["revoked_at"] != nil
			if status := q.Get("status"); (q.Get("device.id") == "" || o["device"].(object)["id"] == q.Get("device.id")) && (status == "all" || revoked == (status == "revoked")) {
				out = append(out, o)
			}
		}
		return Page(r, out)
	})
	s.Handle("POST "+base+"registrations/unrevoke", func(r *Request) Response {
		ids := r.URL.Query()["id"]
		if len(ids) == 0 {
			return *refuse(http.StatusBadRequest, "at least one registration ID is required")
		}
		for _, o := range mine(r, registrations) {
			if slices.Contains(ids, text(o, "id")) {
				o["revoked_at"] = nil
			}
		}
		return Result(nil)
	})

	// Profiles. whole is how one shows, with its lists.
	whole := func(o object) object {
		out := maps.Clone(o)
		for name, list := range lists[text(o, "policy_id")] {
			out[name] = list
		}
		return out
	}
	settings := []string{"name", "description", "match", "enabled", "precedence", "service_mode_v2", "tunnel_protocol", "switch_locked", "allow_mode_switch", "allowed_to_leave", "allow_updates", "exclude_office_ips", "support_url", "auto_connect", "captive_portal", "disable_auto_fallback", "lan_allow_minutes"}
	fill := func(o, in object) *Response {
		if o["default"] == true {
			for _, k := range []string{"name", "match", "enabled", "precedence"} {
				if in[k] != nil {
					return refuse(http.StatusBadRequest, k+" cannot be set on the default profile")
				}
			}
		} else {
			for k, message := range map[string]string{"name": "name is required", "match": "match is required"} {
				if v, given := in[k]; o[k] == nil && !given || given && v == "" {
					return refuse(http.StatusBadRequest, message)
				}
			}
			if why := gatewayWrong(text(in, "match")); why != "" {
				return refuse(http.StatusBadRequest, "invalid match expression: "+why)
			}
		}
		for _, other := range profiles {
			at, given := in["precedence"].(float64)
			if n, _ := other["precedence"].(int); given && other["policy_id"] != o["policy_id"] && n == int(at) {
				return refuse(http.StatusConflict, "another profile has this precedence")
			}
		}
		if mode, given := in["service_mode_v2"].(object); given && (!slices.Contains([]string{"warp", "1dot1", "proxy", "posture_only", "warp_tunnel_only"}, text(mode, "mode")) || mode["mode"] == "proxy" && mode["port"] == nil) {
			return refuse(http.StatusBadRequest, "invalid service mode")
		}
		for _, k := range settings {
			if v, given := in[k]; given {
				o[k] = v
			}
		}
		if at, ok := o["precedence"].(float64); ok {
			o["precedence"] = int(at)
		}
		return nil
	}
	// Every account has a default profile, one without devices too.
	others := maps.Clone(usual)
	named := func(r *Request) object {
		if r.PathValue("id") == "" {
			if r.PathValue("account") != AccountID {
				return others
			}
			return usual
		}
		return find(r, profiles, "policy_id")
	}
	get := func(r *Request) Response {
		if o := named(r); o != nil {
			return Result(whole(o))
		}
		return missing("profile")
	}
	edit := func(r *Request) Response {
		o, in := named(r), object{}
		if o == nil {
			return missing("profile")
		}
		r.Decode(&in)
		if no := fill(o, in); no != nil {
			return *no
		}
		return Result(whole(o))
	}
	s.Handle("GET "+base+"policies", func(r *Request) Response {
		out := []object{}
		for _, o := range mine(r, profiles) {
			out = append(out, whole(o))
		}
		return Result(out)
	})
	s.Handle("GET "+strings.TrimSuffix(base, "/")+"/policy", get)
	s.Handle("GET "+base+"policy/{id}", get)
	s.Handle("PATCH "+base+"policy", edit)
	s.Handle("PATCH "+base+"policy/{id}", edit)
	s.Handle("POST "+base+"policy", func(r *Request) Response {
		in := object{}
		r.Decode(&in)
		o := maps.Clone(usual)
		maps.Copy(o, object{"default": false, "policy_id": uuid(), "enabled": true, "profile_type": "warp", "description": "", "support_url": ""})
		if no := fill(o, in); no != nil {
			return *no
		}
		profiles = append(profiles, o)
		lists[text(o, "policy_id")] = map[string][]object{"exclude": usualRoutes, "fallback_domains": usualLocals}
		return Result(whole(o))
	})
	s.Handle("DELETE "+base+"policy/{id}", func(r *Request) Response {
		o := find(r, profiles, "policy_id")
		if o == nil {
			return missing("profile")
		}
		profiles = slices.DeleteFunc(profiles, func(x object) bool { return x["policy_id"] == o["policy_id"] })
		delete(lists, text(o, "policy_id"))
		return Result(append([]object{}, profiles...))
	})
	for _, name := range []string{"include", "exclude", "fallback_domains"} {
		read := func(r *Request) Response {
			o := named(r)
			if o == nil {
				return missing("profile")
			}
			return Result(append([]object{}, lists[text(o, "policy_id")][name]...))
		}
		write := func(r *Request) Response {
			o := named(r)
			if o == nil {
				return missing("profile")
			}
			var raw json.RawMessage
			r.Decode(&raw)
			var in []object
			if json.Unmarshal(raw, &in) != nil {
				return *refuse(http.StatusBadRequest, "a list is required")
			}
			seen := map[string]bool{}
			for _, one := range in {
				key := text(one, "suffix")
				if name != "fallback_domains" {
					address, host := text(one, "address"), text(one, "host")
					if key = address + host; (address == "") == (host == "") {
						return *refuse(http.StatusBadRequest, "either address or host is required")
					}
					_, noAddr := netip.ParseAddr(address)
					if _, noPrefix := netip.ParsePrefix(address); address != "" && noAddr != nil && noPrefix != nil {
						return *refuse(http.StatusBadRequest, "invalid address: "+address)
					}
				}
				if key == "" || seen[key] {
					return *refuse(http.StatusBadRequest, "empty or duplicate entry: "+key)
				}
				seen[key] = true
			}
			mine := lists[text(o, "policy_id")]
			switch name {
			case "include":
				delete(mine, "exclude")
			case "exclude":
				delete(mine, "include")
			}
			mine[name] = in
			return Result(append([]object{}, in...))
		}
		s.Handle("GET "+base+"policy/"+name, read)
		s.Handle("PUT "+base+"policy/"+name, write)
		s.Handle("GET "+base+"policy/{id}/"+name, read)
		s.Handle("PUT "+base+"policy/{id}/"+name, write)
	}
}
