package zones

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/origin_ca_certificates"
	"github.com/cloudflare/cloudflare-go/v7/shared"
	"github.com/cloudflare/cloudflare-go/v7/ssl"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// What OriginCertificate.Key holds.
const (
	KeyRSA   = "origin-rsa"
	KeyECDSA = "origin-ecc"
)

// OriginValidities are the days an origin certificate can be valid for.
var OriginValidities = []int{7, 30, 90, 365, 730, 1095, 5475}

// OriginCertificate is a certificate for the website's own server, signed by Cloudflare. Only Cloudflare trusts it: a browser that reaches the server by another way warns of it.
type OriginCertificate struct {
	// ID is its serial number.
	ID    string
	Hosts []string
	// Key is KeyRSA or KeyECDSA, or "keyless-certificate" for a key server.
	Key string
	// PEM is the certificate as a server takes it.
	PEM string
	// Expires is zero when Cloudflare does not say.
	Expires time.Time
}

func originCertificateOf(c *origin_ca_certificates.OriginCACertificate) OriginCertificate {
	one := OriginCertificate{ID: c.ID, Hosts: c.Hostnames, Key: string(c.RequestType), PEM: c.Certificate}
	// What the certificate itself says holds; the field beside it is a text whose form Cloudflare does not document.
	if block, _ := pem.Decode([]byte(c.Certificate)); block != nil {
		if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
			one.Expires = cert.NotAfter
			return one
		}
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05 -0700 MST"} {
		if t, err := time.Parse(layout, c.ExpiresOn); err == nil {
			one.Expires = t
			break
		}
	}
	return one
}

// OriginCertificates returns the certificates for the zone's hosts that are not revoked, those that expire first at the top.
func (c *Client) OriginCertificates(ctx context.Context, zoneID string) ([]OriginCertificate, error) {
	found, err := session.All(ctx, c.origin.ListAutoPaging(ctx, origin_ca_certificates.OriginCACertificateListParams{ZoneID: sdk.String(zoneID)}))
	if err != nil {
		return nil, err
	}
	list := make([]OriginCertificate, 0, len(found))
	for _, one := range found {
		list = append(list, originCertificateOf(&one))
	}
	slices.SortStableFunc(list, func(a, b OriginCertificate) int { return a.Expires.Compare(b.Expires) })
	return list, nil
}

// CreateOriginCertificate makes a key of the kind KeyRSA (2048 bits) or KeyECDSA (P-256) on this device and has Cloudflare sign a certificate over it for hosts, valid for one of OriginValidities. Cloudflare gets no more than the signing request: privateKey, in PKCS #8 as PEM, is nowhere but in what this returns.
func (c *Client) CreateOriginCertificate(ctx context.Context, hosts []string, key string, days int) (made OriginCertificate, privateKey string, err error) {
	signer, err := newKey(key)
	if err != nil {
		return OriginCertificate{}, "", err
	}
	request := x509.CertificateRequest{DNSNames: hosts}
	// A subject's name has no room for more.
	if i := slices.IndexFunc(hosts, func(h string) bool { return len(h) <= 64 }); i >= 0 {
		request.Subject = pkix.Name{CommonName: hosts[i]}
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &request, signer)
	if err != nil {
		return OriginCertificate{}, "", err
	}
	secret, err := x509.MarshalPKCS8PrivateKey(signer)
	if err != nil {
		return OriginCertificate{}, "", err
	}
	params := origin_ca_certificates.OriginCACertificateNewParams{Csr: sdk.String(encoded("CERTIFICATE REQUEST", csr))}
	params.Hostnames.Value, params.Hostnames.Present = hosts, true
	params.RequestType.Value, params.RequestType.Present = shared.CertificateRequestType(key), true
	params.RequestedValidity.Value, params.RequestedValidity.Present = ssl.RequestValidity(days), true
	answer, err := c.origin.New(ctx, params, session.Once())
	if err != nil {
		return OriginCertificate{}, "", err
	}
	if strings.TrimSpace(answer.Certificate) == "" {
		return OriginCertificate{}, "", errors.New("Cloudflare answered without a certificate")
	}
	return originCertificateOf(answer), encoded("PRIVATE KEY", secret), nil
}

func newKey(kind string) (crypto.Signer, error) {
	if kind == KeyECDSA {
		return ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	}
	return rsa.GenerateKey(rand.Reader, 2048)
}

func encoded(kind string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: kind, Bytes: der}))
}

// RevokeOriginCertificate ends the certificate id for good. A server that still answers with it fails wherever Cloudflare checks certificates.
func (c *Client) RevokeOriginCertificate(ctx context.Context, id string) error {
	_, err := c.origin.Delete(ctx, id)
	return session.Gone(err)
}
