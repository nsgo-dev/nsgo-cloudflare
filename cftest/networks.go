package cftest

import (
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// tunnelNetworks answers the routes of private networks and hostnames through the account's tunnels, and the virtual networks they are in. name is a tunnel's, false for one that is gone and takes its routes with it; office and vpn are the demo's tunnels that have some.
func tunnelNetworks(s *Server, uuid func() string, name func(tunnel any) (string, bool), office, vpn any) {
	type fields = map[string]any
	const day = 24 * time.Hour
	var virtual, routes, hostnames []fields
	addVirtual := func(name, comment string, first bool, age time.Duration) fields {
		n := fields{"id": uuid(), "name": name, "comment": comment, "is_default_network": first, "created_at": demoTime.Add(-age), "deleted_at": nil}
		virtual = append(virtual, n)
		return n
	}
	addRoute := func(tunnel any, network, comment string, in fields, age time.Duration) fields {
		r := fields{"id": uuid(), "network": network, "comment": comment, "tunnel_id": tunnel, "tun_type": "cfd_tunnel", "virtual_network_id": in["id"], "created_at": demoTime.Add(-age), "deleted_at": nil}
		routes = append(routes, r)
		return r
	}
	addHostname := func(tunnel any, hostname, match, comment string, age time.Duration) fields {
		r := fields{"id": uuid(), "hostname": hostname, "match_type": match, "comment": comment, "tunnel_id": tunnel, "tun_type": "cfd_tunnel", "created_at": demoTime.Add(-age), "deleted_at": nil}
		hostnames = append(hostnames, r)
		return r
	}
	main := addVirtual("default", "", true, 900*day)
	staging := addVirtual("staging", "Same addresses as production", false, 210*day)
	addRoute(office, "10.20.0.0/16", "Office network", main, 400*day)
	addRoute(office, "10.20.0.0/16", "", staging, 200*day)
	addRoute(office, "2001:db8:20::/48", "", main, 90*day)
	addHostname(office, "corp.example.net", "suffix", "Internal sites", 60*day)
	addHostname(office, "db.example.net", "exact", "", 12*day)
	addRoute(vpn, "192.168.40.0/24", "Warehouse", main, 880*day)

	find := func(list []fields, key string, value any) fields {
		if i := slices.IndexFunc(list, func(f fields) bool { return f[key] == value }); i >= 0 {
			return list[i]
		}
		return nil
	}
	// through answers the routes of list that lead through the tunnel asked for, with the names the lists alone have.
	through := func(r *Request, list []fields) Response {
		found := []fields{}
		for _, one := range list {
			tunnel, ok := name(one["tunnel_id"])
			if id := r.URL.Query().Get("tunnel_id"); !ok || id != "" && one["tunnel_id"] != id {
				continue
			}
			shown := fields{"tunnel_name": tunnel}
			for k, v := range one {
				shown[k] = v
			}
			if in := find(virtual, "id", one["virtual_network_id"]); in != nil {
				shown["virtual_network_name"] = in["name"]
			}
			found = append(found, shown)
		}
		return Page(r, found)
	}
	missing := Refuse(http.StatusNotFound, 1003, "Resource not found")
	const base = "/accounts/{account}/"

	// put checks a virtual network and has it take in's values.
	type network struct {
		Name    *string `json:"name"`
		Comment *string `json:"comment"`
		Default *bool   `json:"is_default_network"`
	}
	put := func(n fields, in network) (Response, bool) {
		if in.Name != nil {
			if other := find(virtual, "name", *in.Name); other != nil && other["id"] != n["id"] {
				return Refuse(http.StatusConflict, 1018, "You already have a virtual network with this name"), false
			}
			n["name"] = *in.Name
		}
		if in.Comment != nil {
			n["comment"] = *in.Comment
		}
		if in.Default != nil && *in.Default != n["is_default_network"] {
			if !*in.Default {
				return Refuse(http.StatusBadRequest, 1019, "The account needs a default virtual network: make another one the default"), false
			}
			for _, other := range virtual {
				other["is_default_network"] = false
			}
			n["is_default_network"] = true
		}
		return Response{}, true
	}
	s.Handle("GET "+base+"teamnet/virtual_networks", func(r *Request) Response { return Page(r, virtual) })
	s.Handle("POST "+base+"teamnet/virtual_networks", func(r *Request) Response {
		var in network
		if r.Decode(&in); in.Name == nil || *in.Name == "" {
			return Refuse(http.StatusBadRequest, 1004, "A virtual network needs a name")
		}
		n := fields{"id": "", "name": "", "is_default_network": false}
		if refused, ok := put(n, in); !ok {
			return refused
		}
		made := addVirtual(*in.Name, "", n["is_default_network"] == true, 0)
		made["comment"], made["created_at"] = n["comment"], time.Now().UTC()
		return Result(made)
	})
	s.Handle("PATCH "+base+"teamnet/virtual_networks/{id}", func(r *Request) Response {
		n := find(virtual, "id", r.PathValue("id"))
		if n == nil {
			return missing
		}
		var in network
		r.Decode(&in)
		if refused, ok := put(n, in); !ok {
			return refused
		}
		return Result(n)
	})
	s.Handle("DELETE "+base+"teamnet/virtual_networks/{id}", func(r *Request) Response {
		n := find(virtual, "id", r.PathValue("id"))
		switch {
		case n == nil:
			return missing
		case n["is_default_network"] == true:
			return Refuse(http.StatusBadRequest, 1020, "Cannot delete the default virtual network")
		case slices.ContainsFunc(routes, func(o fields) bool { _, ok := name(o["tunnel_id"]); return ok && o["virtual_network_id"] == n["id"] }):
			return Refuse(http.StatusBadRequest, 1021, "Cannot delete virtual network because it is used by IP routes")
		}
		virtual = slices.DeleteFunc(virtual, func(o fields) bool { return o["id"] == n["id"] })
		return Result(n)
	})

	type route struct {
		Network  *string `json:"network"`
		Hostname *string `json:"hostname"`
		Match    *string `json:"match_type"`
		Comment  *string `json:"comment"`
		Tunnel   *string `json:"tunnel_id"`
		Virtual  *string `json:"virtual_network_id"`
	}
	// set checks a route and has it take in's values.
	set := func(to fields, in route) (Response, bool) {
		next := fields{}
		for k, v := range to {
			next[k] = v
		}
		for key, v := range map[string]*string{"network": in.Network, "hostname": in.Hostname, "match_type": in.Match, "comment": in.Comment, "tunnel_id": in.Tunnel, "virtual_network_id": in.Virtual} {
			if v != nil {
				next[key] = *v
			}
		}
		if text, _ := next["comment"].(string); len(text) > 100 {
			return Refuse(http.StatusBadRequest, 1004, "A comment has at most 100 characters"), false
		}
		if _, ok := name(next["tunnel_id"]); !ok {
			return Refuse(http.StatusNotFound, 1003, "Tunnel not found"), false
		}
		if text, ok := next["network"].(string); ok {
			prefix, err := netip.ParsePrefix(text)
			if err != nil || prefix != prefix.Masked() {
				return Refuse(http.StatusBadRequest, 1004, strconv.Quote(text)+" is no network in CIDR notation"), false
			}
			if find(virtual, "id", next["virtual_network_id"]) == nil {
				return Refuse(http.StatusNotFound, 1003, "Virtual network not found"), false
			}
			// Cloudflare's own devices have these addresses.
			if own := netip.MustParsePrefix("100.96.0.0/12"); own.Overlaps(prefix) {
				return Refuse(http.StatusBadRequest, 1014, `This route's network is inside an existing subnet's network at "100.96.0.0/12"`), false
			}
			for _, o := range routes {
				if _, ok := name(o["tunnel_id"]); ok && o["id"] != next["id"] && o["network"] == text && o["virtual_network_id"] == next["virtual_network_id"] {
					return Refuse(http.StatusConflict, 1014, "You already have a route defined for this exact IP subnet"), false
				}
			}
		} else {
			hostname, _ := next["hostname"].(string)
			plain := hostname
			if next["match_type"] == "suffix" {
				// A wildcard may stand for one whole part of the name, and goes at the start of it.
				parts := strings.Split(hostname, ".")
				if i := slices.Index(parts, "*"); i >= 0 {
					plain = strings.Join(slices.Delete(parts, i, i+1), ".")
				}
				hostname = strings.TrimPrefix(hostname, "*.")
			}
			if _, err := netip.ParseAddr(plain); err == nil || plain == "" || strings.ContainsAny(plain, "* /:") || len(hostname) > 255 {
				return Refuse(http.StatusBadRequest, 1004, strconv.Quote(hostname)+" is no hostname"), false
			}
			next["hostname"] = hostname
			for _, o := range hostnames {
				if _, ok := name(o["tunnel_id"]); ok && o["id"] != next["id"] && o["hostname"] == hostname {
					return Refuse(http.StatusConflict, 1014, "You already have a route defined for this hostname"), false
				}
			}
		}
		for k, v := range next {
			to[k] = v
		}
		return Response{}, true
	}
	for path, list := range map[string]*[]fields{base + "teamnet/routes": &routes, base + "zerotrust/routes/hostname": &hostnames} {
		s.Handle("GET "+path, func(r *Request) Response { return through(r, *list) })
		s.Handle("POST "+path, func(r *Request) Response {
			var in route
			r.Decode(&in)
			to := fields{"id": uuid(), "comment": "", "tun_type": "cfd_tunnel", "created_at": time.Now().UTC(), "deleted_at": nil}
			if list == &routes {
				to["network"], to["virtual_network_id"] = "", find(virtual, "is_default_network", true)["id"]
			} else {
				to["match_type"] = "suffix"
			}
			if refused, ok := set(to, in); !ok {
				return refused
			}
			*list = append(*list, to)
			return Result(to)
		})
		s.Handle("PATCH "+path+"/{id}", func(r *Request) Response {
			to := find(*list, "id", r.PathValue("id"))
			if to == nil {
				return missing
			}
			var in route
			r.Decode(&in)
			if refused, ok := set(to, in); !ok {
				return refused
			}
			return Result(to)
		})
		s.Handle("DELETE "+path+"/{id}", func(r *Request) Response {
			gone := find(*list, "id", r.PathValue("id"))
			if gone == nil {
				return missing
			}
			*list = slices.DeleteFunc(*list, func(o fields) bool { return o["id"] == gone["id"] })
			return Result(gone)
		})
	}
}
