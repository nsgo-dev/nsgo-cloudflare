package cftest

import (
	"encoding/json"
	"net/http"
	"net/netip"
	"slices"
	"time"
)

func init() { services = append(services, vpcData) }

// VPCServiceID is the demo's Workers VPC service of a PostgreSQL database.
const VPCServiceID = "0198f1c2-6d3e-7a45-9b8c-1e2f3a4b5c6d"

// vpcData answers the account's Workers VPC services. The reference says what they take and not with which words they refuse the rest, so those are the demo's own.
func vpcData(s *Server) {
	type object = map[string]any
	var list []object
	add := func(id string, fields object, age time.Duration) object {
		o := object{"service_id": id, "http_port": nil, "https_port": nil, "tcp_port": nil, "app_protocol": nil, "tls_settings": nil, "created_at": demoTime.Add(-age), "updated_at": demoTime.Add(-age / 3)}
		for name, v := range fields {
			o[name] = v
		}
		list = append(list, o)
		return o
	}
	day := 24 * time.Hour
	network := object{"tunnel_id": TunnelID}
	add(VPCServiceID, object{"name": "orders-db", "type": "tcp", "app_protocol": "postgresql", "tcp_port": 5432, "host": object{"hostname": "orders.db.internal", "resolver_network": object{"tunnel_id": TunnelID, "resolver_ips": []string{"10.0.0.53"}}},
		"tls_settings": object{"cert_verification_mode": "verify_full", "certificate_authority": "2458ce5a-0c35-4c7f-82c7-8e9487d3ff60"}}, 40*day)
	add("0198f1c2-7e4f-7b56-8c9d-2f3a4b5c6d7e", object{"name": "inventory-api", "type": "http", "https_port": 8443, "host": object{"ipv4": "10.0.4.20", "network": network}, "tls_settings": object{"cert_verification_mode": "disabled"}}, 25*day)
	add("0198f1c2-8f50-7c67-9dae-3a4b5c6d7e8f", object{"name": "wiki", "type": "http", "host": object{"ipv4": "10.0.4.31", "ipv6": "fd00:4::31", "network": network}}, 3*day)

	refuse := func(message string) *Response {
		r := Refuse(http.StatusBadRequest, 1001, message)
		return &r
	}
	// read checks what a creation or a replacement sends.
	read := func(r *Request) (object, *Response) {
		var in struct {
			Name, Type string
			Host       struct {
				Hostname, IPv4, IPv6 string
				Network              *struct {
					Tunnel string `json:"tunnel_id"`
				}
				Resolver *struct {
					Tunnel string   `json:"tunnel_id"`
					IPs    []string `json:"resolver_ips"`
				} `json:"resolver_network"`
			}
			HTTP     *int   `json:"http_port"`
			HTTPS    *int   `json:"https_port"`
			TCP      *int   `json:"tcp_port"`
			Protocol string `json:"app_protocol"`
			TLS      *struct {
				Mode string `json:"cert_verification_mode"`
				CA   string `json:"certificate_authority"`
			} `json:"tls_settings"`
		}
		if json.Unmarshal(r.Body, &in) != nil {
			return nil, refuse("Invalid request body")
		}
		address := func(s string, four bool) bool {
			ip, err := netip.ParseAddr(s)
			return s == "" || err == nil && ip.Is4() == four
		}
		port := func(n *int) bool { return n == nil || *n >= 1 && *n <= 65535 }
		h := in.Host
		byName := h.Hostname != "" && h.IPv4+h.IPv6 == "" && h.Resolver != nil && h.Resolver.Tunnel != "" && h.Network == nil
		byAddress := h.Hostname == "" && h.IPv4+h.IPv6 != "" && h.Network != nil && h.Network.Tunnel != "" && h.Resolver == nil
		switch {
		case in.Name == "":
			return nil, refuse("name is required")
		case in.Type != "http" && in.Type != "tcp":
			return nil, refuse("type must be http or tcp")
		case !byName && !byAddress || !address(h.IPv4, true) || !address(h.IPv6, false):
			return nil, refuse("Invalid host")
		case !port(in.HTTP) || !port(in.HTTPS) || !port(in.TCP) || in.Type == "tcp" && (in.TCP == nil || in.HTTP != nil || in.HTTPS != nil) || in.Type == "http" && in.TCP != nil:
			return nil, refuse("Invalid port")
		case !slices.Contains([]string{"", "postgresql", "mysql"}, in.Protocol) || in.Type == "http" && in.Protocol != "":
			return nil, refuse("Invalid app_protocol")
		case in.TLS != nil && (!slices.Contains([]string{"verify_full", "verify_ca", "disabled"}, in.TLS.Mode) || in.TLS.Mode == "disabled" && in.TLS.CA != ""):
			return nil, refuse("Invalid tls_settings")
		}
		var fields object
		r.Decode(&fields)
		return fields, nil
	}
	const all, one = "/accounts/{account}/connectivity/directory/services", "/accounts/{account}/connectivity/directory/services/{service}"
	find := func(r *Request) int {
		return slices.IndexFunc(list, func(o object) bool {
			return r.PathValue("account") == AccountID && o["service_id"] == r.PathValue("service")
		})
	}
	missing := Refuse(http.StatusNotFound, 1002, "Service not found")
	s.Handle("GET "+all, func(r *Request) Response {
		found := []object{}
		for _, o := range list {
			if kind := r.URL.Query().Get("type"); r.PathValue("account") == AccountID && (kind == "" || o["type"] == kind) {
				found = append(found, o)
			}
		}
		return Page(r, found)
	})
	s.Handle("POST "+all, func(r *Request) Response {
		fields, no := read(r)
		if no != nil {
			return *no
		}
		id := s.ID()
		o := add(id[:8]+"-"+id[8:12]+"-7"+id[13:16]+"-9"+id[17:20]+"-"+id[20:], fields, 0)
		o["created_at"], o["updated_at"] = time.Now().UTC(), time.Now().UTC()
		return Result(o)
	})
	s.Handle("GET "+one, func(r *Request) Response {
		if i := find(r); i >= 0 {
			return Result(list[i])
		}
		return missing
	})
	s.Handle("PUT "+one, func(r *Request) Response {
		i := find(r)
		if i < 0 {
			return missing
		}
		fields, no := read(r)
		if no != nil {
			return *no
		}
		// A replacement clears what it leaves out.
		next := object{"service_id": list[i]["service_id"], "http_port": nil, "https_port": nil, "tcp_port": nil, "app_protocol": nil, "tls_settings": nil, "created_at": list[i]["created_at"], "updated_at": time.Now().UTC()}
		for name, v := range fields {
			next[name] = v
		}
		list[i] = next
		return Result(next)
	})
	s.Handle("DELETE "+one, func(r *Request) Response {
		i := find(r)
		if i < 0 {
			return missing
		}
		list = slices.Delete(list, i, i+1)
		return Result(nil)
	})
}
