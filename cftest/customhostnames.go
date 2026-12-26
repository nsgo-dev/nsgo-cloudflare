package cftest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, customHostnamesData) }

// customHostnamesData answers Cloudflare for SaaS. The first zone has it on, with a hostname in each state; the others have no quota.
func customHostnamesData(s *Server) {
	type object = map[string]any
	const quota = 100
	made := 0
	// id has the form these have, and leaves s.ID's to the others, whose fakes would get other ones.
	id := func() string {
		made++
		return fmt.Sprintf("0d89c70d-ad9f-4843-b99f-%012x", 0x5a5000000000+made)
	}
	// validate has the certificate wait for its owner, with what its method asks for.
	validate := func(h object) {
		ssl, name := h["ssl"].(object), h["hostname"].(string)
		method := ssl["method"]
		record := object{"status": "pending"}
		switch token := fmt.Sprintf("%x", 0x110b7d5f01154524+made); method {
		case "txt":
			record["txt_name"], record["txt_value"] = "_acme-challenge."+name, "gESljTB8fBT1mIuoEASU0qcK-oTd46baarnU_"+token[:6]
			ssl["dcv_delegation_records"] = []object{{"cname": "_acme-challenge." + name, "cname_target": name + ".a1b2c3d4e5f60718.dcv.cloudflare.com"}}
		case "email":
			record["emails"] = []string{"administrator@" + name, "webmaster@" + name}
		default:
			record["http_url"], record["http_body"] = "http://"+name+"/.well-known/acme-challenge/"+token, token+".dLB2nJ1kF5Kqg0xq5m"
		}
		ssl["status"], ssl["validation_records"], ssl["validation_errors"], ssl["expires_on"] = "pending_validation", []object{record}, nil, ""
	}
	hostname := func(name, method string, added time.Time) object {
		token := fmt.Sprintf("ac4a9a9d-5469-44cb-9d76-%012x", 0xcea7541c9f00+made)
		return object{"id": id(), "hostname": name, "status": "pending", "verification_errors": nil, "created_at": added, "custom_origin_server": "",
			"ownership_verification":      object{"type": "txt", "name": "_cf-custom-hostname." + name, "value": token},
			"ownership_verification_http": object{"http_url": "http://" + name + "/.well-known/cf-custom-hostname-challenge/" + token[24:], "http_body": token},
			"ssl":                         object{"id": id(), "type": "dv", "method": method, "status": "initializing", "bundle_method": "ubiquitous", "wildcard": false, "certificate_authority": "google", "settings": object{}, "expires_on": ""}}
	}
	active := func(h object, expires time.Time) object {
		ssl := h["ssl"].(object)
		h["status"], ssl["status"], ssl["expires_on"] = "active", "active", expires
		return h
	}
	books := active(hostname("shop.harborbooks.example", "http", demoTime.AddDate(0, -5, 0)), demoTime.AddDate(0, 2, 11))
	books["ssl"].(object)["settings"] = object{"min_tls_version": "1.2", "http2": "on"}
	studio := active(hostname("www.lumen-studio.example", "txt", demoTime.AddDate(0, -3, 0)), demoTime.AddDate(0, 1, 20))
	studio["custom_origin_server"] = "docs.example.com"
	tea := hostname("store.northwind-tea.example", "txt", demoTime.Add(-40*time.Minute))
	validate(tea)
	paper := active(hostname("app.papertrail.example", "http", demoTime.AddDate(0, 0, -9)), demoTime)
	paper["ssl"].(object)["status"], paper["ssl"].(object)["expires_on"], paper["ssl"].(object)["validation_errors"] = "validation_timed_out", "", []object{{"message": "SERVFAIL looking up CAA for app.papertrail.example"}}
	town := active(hostname("booking.oldtown.example", "http", demoTime.AddDate(0, -8, 0)), demoTime.AddDate(0, 0, 24))
	town["status"], town["verification_errors"] = "moved", []string{"custom hostname does not CNAME to this zone."}
	zones := map[string][]object{ZoneID: {tea, books, studio, paper, town}}
	fallbacks := map[string]object{ZoneID: {"origin": "www.example.com", "status": "active", "errors": []string{}, "created_at": demoTime, "updated_at": demoTime}}

	missing := Refuse(http.StatusNotFound, 1436, "The custom hostname was not found.")
	index := func(r *Request) int {
		return slices.IndexFunc(zones[r.PathValue("zone")], func(h object) bool { return h["id"] == r.PathValue("hostname") })
	}
	// hosts are the names with an address in the zone, which alone can be origins.
	hosts := func(zone string) []string {
		var records []struct{ Type, Name string }
		emailAsk(s, http.MethodGet, "/zones/"+zone+"/dns_records?per_page=1000", nil, &records)
		var names []string
		for _, r := range records {
			if r.Type == "A" || r.Type == "AAAA" || r.Type == "CNAME" {
				names = append(names, r.Name)
			}
		}
		return names
	}
	unknownOrigin := func(zone string) Response {
		return Refuse(http.StatusBadRequest, 1421, "The custom origin hostname you specified does not exist on Cloudflare as a DNS record (A, AAAA or CNAME) in your zone:"+zone+". Check your input and try again.")
	}
	type input struct {
		Hostname string
		Origin   *string `json:"custom_origin_server"`
		SSL      *struct {
			Method   string
			Settings object
		}
	}
	accepted := func(status int, r Response) Response {
		r.Status = status
		return r
	}

	s.Handle("GET /zones/{zone}/custom_hostnames", func(r *Request) Response {
		q := r.URL.Query()
		return Page(r, slices.DeleteFunc(slices.Clone(zones[r.PathValue("zone")]), func(h object) bool {
			return !strings.Contains(h["hostname"].(string), q.Get("hostname.contain"))
		}))
	})
	s.Handle("POST /zones/{zone}/custom_hostnames", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in input
		r.Decode(&in)
		switch {
		case zone != ZoneID:
			return Refuse(http.StatusForbidden, 1404, "No quota has been allocated for this zone. If you are already a paid Cloudflare for SaaS customer, contact your account team for additional provisioning.")
		case len(zones[zone]) >= quota:
			return Refuse(http.StatusForbidden, 1405, "Quota exceeded. If you are already a paid Cloudflare for SaaS customer, contact your account team for additional provisioning.")
		case !zoneName.MatchString(in.Hostname) || len(in.Hostname) > 255:
			return Refuse(http.StatusBadRequest, 1407, "Invalid custom hostname. Custom hostnames have to be smaller than 256 characters in length, cannot be IP addresses, cannot contain any special characters")
		case slices.ContainsFunc([]string{"example.com", "example.net", "example.org"}, func(d string) bool { return strings.HasSuffix("."+in.Hostname, "."+d) }):
			return Refuse(http.StatusBadRequest, 1411, "Custom hostnames ending in example.com, example.net, or example.org are prohibited. Check your input and try again.")
		case slices.ContainsFunc(zones[zone], func(h object) bool { return h["hostname"] == in.Hostname }):
			return Refuse(http.StatusConflict, 1406, "Duplicate custom hostname found.")
		case in.Origin != nil && !slices.Contains(hosts(zone), *in.Origin):
			return unknownOrigin(zone)
		case in.SSL == nil || !slices.Contains([]string{"http", "txt", "email"}, in.SSL.Method):
			return Refuse(http.StatusBadRequest, 1432, "The validation method is not supported. Only http, email, or txt are accepted. Check your input and try again.")
		}
		h := hostname(in.Hostname, in.SSL.Method, time.Now().UTC())
		if in.Origin != nil {
			h["custom_origin_server"] = *in.Origin
		}
		if in.SSL.Settings != nil {
			h["ssl"].(object)["settings"] = in.SSL.Settings
		}
		zones[zone] = append([]object{h}, zones[zone]...)
		answer := accepted(http.StatusCreated, Result(h))
		// The records are there as it is next asked for.
		validate(h)
		return answer
	})
	s.Handle("GET /zones/{zone}/custom_hostnames/{hostname}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		return Result(zones[r.PathValue("zone")][i])
	})
	s.Handle("PATCH /zones/{zone}/custom_hostnames/{hostname}", func(r *Request) Response {
		i, zone := index(r), r.PathValue("zone")
		if i < 0 {
			return missing
		}
		h := zones[zone][i]
		var in input
		r.Decode(&in)
		if in.Origin != nil && *in.Origin != "" && !slices.Contains(hosts(zone), *in.Origin) {
			return unknownOrigin(zone)
		}
		// A field that is null is given up, which a pointer does not tell from one that is not there.
		named := object{}
		r.Decode(&named)
		if _, there := named["custom_origin_server"]; there {
			h["custom_origin_server"] = ""
			if in.Origin != nil {
				h["custom_origin_server"] = *in.Origin
			}
		}
		if in.SSL != nil {
			ssl := h["ssl"].(object)
			ssl["settings"] = in.SSL.Settings
			if ssl["method"] != in.SSL.Method || ssl["status"] != "active" {
				ssl["method"] = in.SSL.Method
				validate(h)
			}
			if h["status"] == "moved" || h["status"] == "deleted" {
				h["status"], h["verification_errors"] = "pending", nil
			}
		}
		return accepted(http.StatusAccepted, Result(h))
	})
	s.Handle("DELETE /zones/{zone}/custom_hostnames/{hostname}", func(r *Request) Response {
		i, zone := index(r), r.PathValue("zone")
		if i < 0 {
			return missing
		}
		zones[zone] = slices.Delete(slices.Clone(zones[zone]), i, i+1)
		return Result(object{"id": r.PathValue("hostname")})
	})
	s.Handle("GET /zones/{zone}/custom_hostnames/quota", func(r *Request) Response {
		if r.PathValue("zone") != ZoneID {
			return Result(object{"allocated": 0, "used": 0, "exceeded": false, "hard_cap": 0})
		}
		used := len(zones[ZoneID])
		return Result(object{"allocated": quota, "used": used, "exceeded": used >= quota, "hard_cap": 50000})
	})
	s.Handle("GET /zones/{zone}/custom_hostnames/fallback_origin", func(r *Request) Response {
		f := fallbacks[r.PathValue("zone")]
		if f == nil {
			return Refuse(http.StatusNotFound, 1551, "Resource not found")
		}
		return Result(f)
	})
	s.Handle("PUT /zones/{zone}/custom_hostnames/fallback_origin", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in struct{ Origin string }
		r.Decode(&in)
		if !slices.Contains(hosts(zone), in.Origin) {
			return unknownOrigin(zone)
		}
		fallbacks[zone] = object{"origin": in.Origin, "status": "initializing", "errors": []string{}, "created_at": demoTime, "updated_at": time.Now().UTC()}
		answer := Result(fallbacks[zone])
		fallbacks[zone]["status"] = "active"
		return answer
	})
	s.Handle("DELETE /zones/{zone}/custom_hostnames/fallback_origin", func(r *Request) Response {
		zone := r.PathValue("zone")
		if fallbacks[zone] == nil {
			return Refuse(http.StatusNotFound, 1551, "Resource not found")
		}
		delete(fallbacks, zone)
		return Result(nil)
	})
}
