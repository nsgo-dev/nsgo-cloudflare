package cftest

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, hyperdriveData) }

// hyperdriveData answers the account's Hyperdrive configurations and its uploaded certificates. No answer has a password, and what Hyperdrive refuses has the codes and words of its troubleshooting page: nothing answers at down.example.net, and no database takes the password "wrong".
func hyperdriveData(s *Server) {
	type object = map[string]any
	var configs []object
	add := func(name string, origin, caching, mtls object, limit int) object {
		c := object{"id": s.ID(), "name": name, "origin": origin, "caching": caching, "origin_connection_limit": limit, "created_on": demoTime.Add(-60 * 24 * time.Hour), "modified_on": demoTime}
		if mtls != nil {
			c["mtls"] = mtls
		}
		configs = append(configs, c)
		return c
	}
	certificates := []object{
		{"id": "2458ce5a-0c35-4c7f-82c7-8e9487d3ff60", "name": "acme-database-ca", "ca": true, "type": "custom", "issuer": "CN=Acme Database CA", "uploaded_on": demoTime, "expires_on": demoTime.AddDate(5, 0, 0)},
		{"id": "7b0c1f5e-93a4-4f0b-a1a5-0d5f3a4a6c11", "name": "hyperdrive-client", "ca": false, "type": "custom", "issuer": "CN=Acme Database CA", "uploaded_on": demoTime, "expires_on": demoTime.AddDate(1, 0, 0)},
	}
	// Hyperdrive takes the certificates that were enabled for it alone.
	enabled := map[string]bool{"2458ce5a-0c35-4c7f-82c7-8e9487d3ff60": true, "7b0c1f5e-93a4-4f0b-a1a5-0d5f3a4a6c11": true}
	add("acme-orders", object{"scheme": "postgres", "host": "orders.db.example.com", "port": 5432, "database": "orders", "user": "hyperdrive"}, object{"disabled": false}, nil, 60)["restarted_on"] = demoTime.Add(-5 * time.Hour)
	add("acme-billing", object{"scheme": "postgresql", "host": "billing.db.example.com", "port": 5432, "database": "billing", "user": "billing_reader"}, object{"disabled": true},
		object{"sslmode": "verify-full", "ca_certificate_id": certificates[0]["id"]}, 20)
	add("acme-warehouse", object{"scheme": "mysql", "host": "warehouse-tunnel.example.com", "database": "warehouse", "user": "reports", "access_client_id": "88bf3b6d86161464f6509f7219099e57.access"},
		object{"disabled": false, "max_age": 600, "stale_while_revalidate": 30}, nil, 25)
	add("acme-catalog", object{"scheme": "postgres", "host": "aws.connect.example.net", "port": 5432, "database": "catalog", "user": "pscale_api"}, object{"disabled": false}, nil, 60)["integration"] = object{"provider": "planetscale", "scheme": "postgres", "organization_name": "acme", "database_name": "catalog", "database_branch_name": "main"}

	refuse := func(code int, message string) *Response {
		r := Refuse(http.StatusBadRequest, code, message)
		return &r
	}
	text := func(o object, key string) string { v, _ := o[key].(string); return v }
	// location checks that o names one place, with all of it: Cloudflare takes no part of a place alone.
	location := func(o object) *Response {
		switch {
		case o["service_id"] != nil:
			if o["host"] == nil && o["port"] == nil && o["access_client_id"] == nil {
				return nil
			}
		case o["access_client_id"] != nil || o["access_client_secret"] != nil:
			if text(o, "access_client_id") != "" && text(o, "access_client_secret") != "" && text(o, "host") != "" && o["port"] == nil {
				return nil
			}
		default:
			if port, _ := o["port"].(float64); text(o, "host") != "" && port >= 1 && port <= 65535 {
				return nil
			}
		}
		return refuse(1001, "Invalid origin")
	}
	places := []string{"host", "port", "service_id", "access_client_id", "access_client_secret"}
	// connect is the test connection to the origin.
	connect := func(o object, password string) *Response {
		if ip, err := netip.ParseAddr(text(o, "host")); err == nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast()) && o["access_client_id"] == nil {
			return refuse(2009, "The hostname does not resolve to a public IP address, or the IP address is not a public address.")
		}
		if text(o, "host") == "down.example.net" {
			return refuse(2011, "Connection refused.")
		}
		if password == "wrong" {
			return refuse(2013, "Invalid database credentials.")
		}
		return nil
	}
	checkCaching := func(c object) *Response {
		if age, ok := c["max_age"].(float64); ok && (age < 1 || age > 3600) {
			return refuse(1001, "Invalid max_age")
		}
		if stale, ok := c["stale_while_revalidate"].(float64); ok && stale < 0 {
			return refuse(1001, "Invalid stale_while_revalidate")
		}
		if c["disabled"] == true && (c["max_age"] != nil || c["stale_while_revalidate"] != nil) {
			return refuse(1001, "Caching settings cannot be set when caching is disabled")
		}
		return nil
	}
	checkTLS := func(m, origin object) *Response {
		mode, ca := text(m, "sslmode"), text(m, "ca_certificate_id")
		names := []string{"", "require", "verify-ca", "verify-full"}
		if text(origin, "scheme") == "mysql" {
			names = []string{"", "REQUIRED", "VERIFY_CA", "VERIFY_IDENTITY"}
		}
		i := slices.Index(names, mode)
		known := func(id string, ca bool) bool {
			return id == "" || enabled[id] && slices.ContainsFunc(certificates, func(c object) bool { return c["id"] == id && c["ca"] == ca })
		}
		if i < 0 || (i >= 2) != (ca != "") || origin["service_id"] != nil || !known(ca, true) || !known(text(m, "mtls_certificate_id"), false) {
			return refuse(1001, "Invalid mTLS configuration")
		}
		return nil
	}
	// checkDatabase holds the database and its user to the reference and the limits page.
	checkDatabase := func(origin object) *Response {
		switch {
		case !slices.Contains([]string{"postgres", "postgresql", "mysql"}, text(origin, "scheme")):
			return refuse(1001, "Invalid scheme")
		case len(text(origin, "database")) > 63 || len(text(origin, "user")) > 63:
			return refuse(1001, "The names of a database and of its user have at most 63 bytes")
		}
		return nil
	}
	checkLimit := func(v any) *Response {
		if n, ok := v.(float64); ok && (n < 5 || n > 100) {
			return refuse(1001, "Invalid origin_connection_limit")
		}
		return nil
	}
	first := func(checks ...func() *Response) *Response {
		for _, check := range checks {
			if r := check(); r != nil {
				return r
			}
		}
		return nil
	}
	const all, one = "/accounts/{account}/hyperdrive/configs", "/accounts/{account}/hyperdrive/configs/{config}"
	s.Handle("GET "+all, func(r *Request) Response {
		if r.PathValue("account") != AccountID {
			return Page(r, []object{})
		}
		return Page(r, configs)
	})
	s.Handle("POST "+all, func(r *Request) Response {
		var in struct {
			Name                  string
			Origin, Caching, MTLS object
			Limit                 any `json:"origin_connection_limit"`
		}
		r.Decode(&in)
		password := text(in.Origin, "password")
		if in.Name == "" || password == "" || text(in.Origin, "scheme") == "" || text(in.Origin, "database") == "" || text(in.Origin, "user") == "" {
			return Refuse(http.StatusBadRequest, 1001, "Missing required fields")
		}
		if in.MTLS == nil {
			in.MTLS = object{}
		}
		if no := first(func() *Response { return checkDatabase(in.Origin) }, func() *Response { return location(in.Origin) }, func() *Response { return checkCaching(in.Caching) }, func() *Response {
			if len(in.MTLS) == 0 {
				return nil
			}
			return checkTLS(in.MTLS, in.Origin)
		}, func() *Response { return checkLimit(in.Limit) }, func() *Response { return connect(in.Origin, password) }); no != nil {
			return *no
		}
		delete(in.Origin, "password")
		delete(in.Origin, "access_client_secret")
		if in.Caching == nil {
			in.Caching = object{"disabled": false}
		}
		c := add(in.Name, in.Origin, in.Caching, in.MTLS, 60)
		if in.Limit != nil {
			c["origin_connection_limit"] = in.Limit
		}
		c["created_on"], c["modified_on"] = time.Now().UTC(), time.Now().UTC()
		return Result(c)
	})
	on := func(pattern string, do func(r *Request, c object) Response) {
		s.Handle(pattern, func(r *Request) Response {
			i := slices.IndexFunc(configs, func(c object) bool { return c["id"] == r.PathValue("config") })
			if i < 0 || r.PathValue("account") != AccountID {
				return Refuse(http.StatusNotFound, 2001, "Hyperdrive config not found")
			}
			return do(r, configs[i])
		})
	}
	on("GET "+one, func(_ *Request, c object) Response { return Result(c) })
	on("PATCH "+one, func(r *Request, c object) Response {
		var in struct {
			Name                  string
			Origin, Caching, MTLS object
			Limit                 any `json:"origin_connection_limit"`
		}
		r.Decode(&in)
		origin, caching, mtls := object{}, c["caching"].(object), c["mtls"]
		for k, v := range c["origin"].(object) {
			origin[k] = v
		}
		if in.Origin != nil {
			if slices.ContainsFunc(places, func(k string) bool { return in.Origin[k] != nil }) {
				if no := location(in.Origin); no != nil {
					return *no
				}
				for _, k := range places {
					delete(origin, k)
				}
			}
			for k, v := range in.Origin {
				if !strings.HasSuffix(k, "secret") && k != "password" {
					origin[k] = v
				}
			}
			if no := first(func() *Response { return checkDatabase(origin) }, func() *Response { return connect(origin, text(in.Origin, "password")) }); no != nil {
				return *no
			}
		}
		if in.Caching != nil {
			if no := checkCaching(in.Caching); no != nil {
				return *no
			}
			caching = in.Caching
		}
		if in.MTLS != nil {
			mtls = in.MTLS
		}
		if m, ok := mtls.(object); ok && len(m) > 0 {
			if no := checkTLS(m, origin); no != nil {
				return *no
			}
			c["mtls"] = m
		}
		if no := checkLimit(in.Limit); no != nil {
			return *no
		}
		if in.Limit != nil {
			c["origin_connection_limit"] = in.Limit
		}
		if in.Name != "" {
			c["name"] = in.Name
		}
		c["origin"], c["caching"], c["modified_on"] = origin, caching, time.Now().UTC()
		return Result(c)
	})
	on("DELETE "+one, func(_ *Request, c object) Response {
		configs = slices.DeleteFunc(configs, func(o object) bool { return o["id"] == c["id"] })
		return Result(nil)
	})
	on("POST "+one+"/restart", func(_ *Request, c object) Response {
		c["restarted_on"] = time.Now().UTC()
		return Result(c)
	})
	s.Handle("GET /accounts/{account}/mtls_certificates", func(r *Request) Response { return Page(r, certificates) })
	s.Handle("POST /accounts/{account}/mtls_certificates", func(r *Request) Response {
		var in struct {
			CA                 bool
			Certificates, Name string
			PrivateKey         string `json:"private_key"`
		}
		r.Decode(&in)
		block, _ := pem.Decode([]byte(in.Certificates))
		if block == nil {
			return *refuse(1400, "The certificate is not valid PEM")
		}
		parsed, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return *refuse(1400, "The certificate could not be read")
		}
		if _, err := tls.X509KeyPair([]byte(in.Certificates), []byte(in.PrivateKey)); !in.CA && err != nil {
			return *refuse(1400, "The private key does not belong to the certificate")
		}
		c := object{"id": s.ID(), "name": in.Name, "ca": in.CA, "type": "custom", "issuer": parsed.Issuer.String(), "certificates": in.Certificates, "uploaded_on": time.Now().UTC(), "expires_on": parsed.NotAfter}
		certificates = append(certificates, c)
		return Result(c)
	})
	s.Handle("POST /accounts/{account}/hyperdrive/mtls/bind", func(r *Request) Response {
		var in struct {
			ID      string `json:"mtls_certificate_id"`
			Enabled bool
		}
		r.Decode(&in)
		if !slices.ContainsFunc(certificates, func(c object) bool { return c["id"] == in.ID }) {
			return Refuse(http.StatusNotFound, 2002, "Certificate not found")
		}
		enabled[in.ID] = in.Enabled
		status := "pending_deployment"
		if !in.Enabled {
			status = "pending_deletion"
		}
		return Result(object{"id": in.ID, "mtls_certificate_id": in.ID, "binding_status": status})
	})
}
