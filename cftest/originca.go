package cftest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"time"
)

// originCertificates answers the certificates Cloudflare signs for the servers of the zones named by names: one for years, and one that ends soon.
func originCertificates(s *Server, names func() []string) {
	within := func(host, zone string) bool { return host == zone || strings.HasSuffix(host, "."+zone) }
	// signer is the authority with its key, made when it is first needed.
	var signer *ecdsa.PrivateKey
	issuer := &x509.Certificate{Subject: pkix.Name{Organization: []string{"CloudFlare, Inc."}, OrganizationalUnit: []string{"CloudFlare Origin SSL Certificate Authority"}}}
	sign := func(serial string, hosts []string, public any, from, until time.Time) string {
		if signer == nil {
			signer, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		}
		number, _ := new(big.Int).SetString(serial, 16)
		template := &x509.Certificate{SerialNumber: number, Subject: pkix.Name{Organization: []string{"CloudFlare, Inc."}, CommonName: "CloudFlare Origin Certificate"}, DNSNames: hosts,
			NotBefore: from, NotAfter: until, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth}}
		der, err := x509.CreateCertificate(rand.Reader, template, issuer, public, signer)
		if err != nil {
			panic(err)
		}
		return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	}
	add := func(kind string, hosts []string, public any, from, until time.Time) map[string]any {
		id := s.ID()
		return map[string]any{"id": id, "certificate": sign(id, hosts, public, from, until), "hostnames": hosts, "request_type": kind, "expires_on": until.UTC().Format("2006-01-02 15:04:05 -0700 MST")}
	}
	var all []map[string]any
	filled := false
	list := func() []map[string]any {
		if !filled {
			filled = true
			key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
			all = append(all, add("origin-rsa", []string{"example.com", "*.example.com"}, key.Public(), demoTime.AddDate(-1, 0, 0), demoTime.AddDate(14, 0, 0)),
				add("origin-ecc", []string{"api.example.com"}, key.Public(), demoTime.AddDate(-1, 0, 0), time.Now().AddDate(0, 0, 12)))
		}
		return all
	}

	s.Handle("GET /certificates", func(r *Request) Response {
		zone := r.URL.Query().Get("zone_id")
		if zone == "" {
			return Refuse(http.StatusBadRequest, 1001, "zone_id is required")
		}
		name := s.zoneName(zone)
		return Page(r, slices.DeleteFunc(slices.Clone(list()), func(m map[string]any) bool {
			return !slices.ContainsFunc(m["hostnames"].([]string), func(h string) bool { return within(h, name) })
		}))
	})
	s.Handle("POST /certificates", func(r *Request) Response {
		var in struct {
			CSR      string   `json:"csr"`
			Hosts    []string `json:"hostnames"`
			Kind     string   `json:"request_type"`
			Validity int      `json:"requested_validity"`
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
		_, elliptic := csr.PublicKey.(*ecdsa.PublicKey)
		switch {
		case in.Kind != "origin-rsa" && in.Kind != "origin-ecc" || elliptic != (in.Kind == "origin-ecc"):
			return Refuse(http.StatusBadRequest, 1004, "The request type does not match the key of the certificate signing request")
		case !slices.Contains([]int{7, 30, 90, 365, 730, 1095, 5475}, in.Validity):
			return Refuse(http.StatusBadRequest, 1004, "Invalid requested_validity")
		case len(in.Hosts) == 0 || len(in.Hosts) > 200:
			return Refuse(http.StatusBadRequest, 1004, "A certificate has between 1 and 200 hostnames")
		}
		for _, h := range in.Hosts {
			if strings.Contains(strings.TrimPrefix(h, "*."), "*") || !slices.ContainsFunc(names(), func(zone string) bool { return within(strings.TrimPrefix(h, "*."), zone) }) {
				return Refuse(http.StatusBadRequest, 1010, "Failed to validate requested hostname "+h+": This zone is either not part of your account, or you do not have access to it")
			}
		}
		now := time.Now().UTC().Truncate(time.Second)
		m := add(in.Kind, in.Hosts, csr.PublicKey, now, now.AddDate(0, 0, in.Validity))
		all = append(list(), m)
		created := map[string]any{"csr": in.CSR, "requested_validity": in.Validity}
		for k, v := range m {
			created[k] = v
		}
		return Result(created)
	})
	s.Handle("DELETE /certificates/{certificate}", func(r *Request) Response {
		i := slices.IndexFunc(list(), func(m map[string]any) bool { return m["id"] == r.PathValue("certificate") })
		if i < 0 {
			return Refuse(http.StatusNotFound, 1004, "Certificate not found")
		}
		all = slices.Delete(all, i, i+1)
		return Result(map[string]any{"id": r.PathValue("certificate"), "revoked_at": time.Now().UTC()})
	})
}
