package cftest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
)

func init() { services = append(services, clientCertificatesData, customCertificatesData) }

// clientCertificatesData answers the certificates by which devices show who they are, and the hosts that ask for one. The first zone has one of each state.
func clientCertificatesData(s *Server) {
	type object = map[string]any
	const most = 100
	made := 0
	// The authority with its key is made when it is first needed.
	var signer *ecdsa.PrivateKey
	issuer := &x509.Certificate{Subject: pkix.Name{Organization: []string{"Cloudflare, Inc."}, CommonName: "Managed CA 5f1c0de"}}
	sign := func(subject pkix.Name, public any, from, until time.Time, status string) object {
		if signer == nil {
			signer, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		}
		made++
		serial := big.NewInt(0x3a11c0de5000 + int64(made))
		der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: serial, Subject: subject, NotBefore: from, NotAfter: until, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}, issuer, public, signer)
		if err != nil {
			panic(err)
		}
		return object{"id": fmt.Sprintf("023e105f-4ecf-48ad-9ca3-%012x", 0x1a8d2d0c2100+made), "certificate": string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), "common_name": subject.CommonName, "organization": "", "status": status,
			"serial_number": serial.Text(16), "issued_on": from.UTC().Format(time.RFC3339), "expires_on": until.UTC().Format(time.RFC3339), "validity_days": int(until.Sub(from).Hours() / 24), "certificate_authority": object{"id": "568b6b74-7b0c-4755-8840-4e3b8c24adeb", "name": "Cloudflare Managed CA for account"}}
	}
	zones := map[string][]object{}
	list := func(zone string) []object {
		if zone == ZoneID && signer == nil {
			key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			one := func(name string, from, until time.Time, status string) object {
				return sign(pkix.Name{CommonName: name}, key.Public(), from, until, status)
			}
			zones[zone] = []object{one("build-agent", demoTime.AddDate(-1, 0, 0), demoTime.AddDate(9, 0, 0), "active"), one("maya-phone", demoTime.AddDate(-1, 0, 0), time.Now().AddDate(0, 0, 20), "active"), one("lost-laptop", demoTime.AddDate(0, -7, 0), demoTime.AddDate(9, 5, 0), "revoked")}
		}
		return zones[zone]
	}
	find := func(r *Request) object {
		for _, c := range list(r.PathValue("zone")) {
			if c["id"] == r.PathValue("certificate") {
				return c
			}
		}
		return nil
	}
	missing := Refuse(http.StatusNotFound, 1434, "Client certificate not found")
	s.Handle("GET /zones/{zone}/client_certificates", func(r *Request) Response {
		want := r.URL.Query().Get("status")
		return Page(r, slices.DeleteFunc(slices.Clone(list(r.PathValue("zone"))), func(c object) bool { return want != "" && want != "all" && c["status"] != want }))
	})
	s.Handle("POST /zones/{zone}/client_certificates", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in struct {
			CSR  string `json:"csr"`
			Days int    `json:"validity_days"`
		}
		r.Decode(&in)
		block, _ := pem.Decode([]byte(in.CSR))
		if block == nil {
			return Refuse(http.StatusBadRequest, 1004, "Failed to decode the certificate signing request")
		}
		csr, err := x509.ParseCertificateRequest(block.Bytes)
		if err != nil || csr.CheckSignature() != nil {
			return Refuse(http.StatusBadRequest, 1004, "Failed to parse the certificate signing request")
		}
		active := 0
		for _, c := range list(zone) {
			if c["status"] == "active" {
				active++
			}
		}
		if active >= most {
			return Refuse(http.StatusBadRequest, 1445, "Hit maximum certificate allocation: 100 certificates per zone are allowed")
		}
		now := time.Now().UTC().Truncate(time.Second)
		c := sign(csr.Subject, csr.PublicKey, now, now.AddDate(0, 0, in.Days), "active")
		zones[zone] = append(list(zone), c)
		return Result(c)
	})
	for method, status := range map[string]string{"DELETE": "revoked", "PATCH": "active"} {
		s.Handle(method+" /zones/{zone}/client_certificates/{certificate}", func(r *Request) Response {
			c := find(r)
			if c == nil {
				return missing
			}
			c["status"] = status
			return Result(c)
		})
	}

	hosts := map[string][]string{ZoneID: {"api.example.com"}}
	s.Handle("GET /zones/{zone}/certificate_authorities/hostname_associations", func(r *Request) Response {
		return Result(object{"hostnames": hosts[r.PathValue("zone")]})
	})
	s.Handle("PUT /zones/{zone}/certificate_authorities/hostname_associations", func(r *Request) Response {
		zone := r.PathValue("zone")
		var in struct{ Hostnames []string }
		r.Decode(&in)
		name := s.zoneName(zone)
		for _, h := range in.Hostnames {
			if h != name && !strings.HasSuffix(h, "."+name) {
				return Refuse(http.StatusBadRequest, 1000, "hostname "+h+" does not belong to the zone")
			}
		}
		hosts[zone] = in.Hostnames
		return Result(object{"hostnames": in.Hostnames})
	})
}

// customCertificatesData answers the certificates uploaded to the zones. Those on the Business and Enterprise plans can have some, which the demo's are not.
func customCertificatesData(s *Server) {
	type object = map[string]any
	made := 0
	zones := map[string][]object{}
	// save checks what is uploaded into c as Cloudflare does.
	save := func(r *Request, c object) (object, *Response) {
		no := func(code int, message string) (object, *Response) {
			refused := Refuse(http.StatusBadRequest, code, message)
			return nil, &refused
		}
		var zone struct{ Plan struct{ Name string } }
		emailAsk(s, http.MethodGet, "/zones/"+r.PathValue("zone"), nil, &zone)
		if zone.Plan.Name != "Business Website" && zone.Plan.Name != "Enterprise Website" {
			return no(1212, "You have reached the maximum number of custom certificates.")
		}
		var in struct {
			Certificate string
			PrivateKey  string `json:"private_key"`
			Bundle      string `json:"bundle_method"`
		}
		r.Decode(&in)
		pair, err := tls.X509KeyPair([]byte(in.Certificate), []byte(in.PrivateKey))
		if err != nil {
			return no(1210, "The key you provided does not match the certificate")
		}
		cert, err := x509.ParseCertificate(pair.Certificate[0])
		name := s.zoneName(r.PathValue("zone"))
		switch {
		case err != nil:
			return no(1211, "Failed to parse the certificate")
		case !slices.ContainsFunc(cert.DNSNames, func(h string) bool { return h == name || strings.HasSuffix(h, "."+name) }):
			return no(1220, "The certificate has no host of this zone")
		case time.Until(cert.NotAfter) < 14*24*time.Hour:
			return no(1221, "The certificate expires in less than 14 days")
		case cert.Issuer.String() == cert.Subject.String() && in.Bundle != "force":
			return no(1222, "The certificate chain cannot be verified. Use the bundle method force for a certificate that is not publicly trusted.")
		}
		c["hosts"], c["issuer"], c["bundle_method"], c["expires_on"], c["uploaded_on"], c["status"] = cert.DNSNames, strings.Join(cert.Issuer.Organization, ", "), in.Bundle, cert.NotAfter, time.Now().UTC(), "active"
		return c, nil
	}
	index := func(r *Request) int {
		return slices.IndexFunc(zones[r.PathValue("zone")], func(c object) bool { return c["id"] == r.PathValue("certificate") })
	}
	missing := Refuse(http.StatusNotFound, 1200, "Custom certificate not found")
	s.Handle("GET /zones/{zone}/custom_certificates", func(r *Request) Response { return Page(r, zones[r.PathValue("zone")]) })
	s.Handle("POST /zones/{zone}/custom_certificates", func(r *Request) Response {
		made++
		c, no := save(r, object{"id": fmt.Sprintf("2458ce5a-0c35-4c7f-82c7-%012x", 0x8e9487d3ff00+made), "zone_id": r.PathValue("zone"), "signature": "SHA256WithRSA", "priority": 1})
		if no != nil {
			return *no
		}
		zones[r.PathValue("zone")] = append(zones[r.PathValue("zone")], c)
		return Result(c)
	})
	s.Handle("PATCH /zones/{zone}/custom_certificates/{certificate}", func(r *Request) Response {
		i := index(r)
		if i < 0 {
			return missing
		}
		c, no := save(r, zones[r.PathValue("zone")][i])
		if no != nil {
			return *no
		}
		return Result(c)
	})
	s.Handle("DELETE /zones/{zone}/custom_certificates/{certificate}", func(r *Request) Response {
		i, zone := index(r), r.PathValue("zone")
		if i < 0 {
			return missing
		}
		zones[zone] = slices.Delete(slices.Clone(zones[zone]), i, i+1)
		return Result(object{"id": r.PathValue("certificate")})
	})
}
