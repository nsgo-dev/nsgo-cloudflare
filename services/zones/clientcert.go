package zones

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/client_certificates"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The states of a client certificate that last; "pending_revocation" and "pending_reactivation" lead to them.
const (
	ClientActive  = "active"
	ClientRevoked = "revoked"
)

// ClientValidities are the days a client certificate is offered for.
var ClientValidities = []int{30, 90, 365, 1095, 3650}

// ClientCertificate is a certificate by which a visitor's device shows who it is, signed by the authority Cloudflare keeps for the account.
type ClientCertificate struct {
	ID string
	// Name is the common name of its subject, which says whose it is.
	Name string
	// PEM is the certificate as a device takes it.
	PEM string
	// Status is ClientActive, ClientRevoked, or on its way to one of them.
	Status          string
	Serial          string
	Issued, Expires time.Time
}

func clientCertificateOf(c *client_certificates.ClientCertificate) ClientCertificate {
	one := ClientCertificate{ID: c.ID, Name: c.CommonName, PEM: c.Certificate, Status: string(c.Status), Serial: c.SerialNumber}
	one.Issued, _ = time.Parse(time.RFC3339, c.IssuedOn)
	one.Expires, _ = time.Parse(time.RFC3339, c.ExpiresOn)
	// What the certificate itself says holds; the fields beside it are texts whose form Cloudflare does not document.
	if block, _ := pem.Decode([]byte(c.Certificate)); block != nil {
		if cert, err := x509.ParseCertificate(block.Bytes); err == nil {
			one.Issued, one.Expires = cert.NotBefore, cert.NotAfter
			if one.Name == "" {
				one.Name = cert.Subject.CommonName
			}
		}
	}
	return one
}

// ClientCertificates returns the zone's client certificates by name, the revoked ones, which Cloudflare never forgets, at the end.
func (c *Client) ClientCertificates(ctx context.Context, zoneID string) ([]ClientCertificate, error) {
	params := client_certificates.ClientCertificateListParams{ZoneID: sdk.String(zoneID)}
	params.Status.Value, params.Status.Present = client_certificates.ClientCertificateListParamsStatusAll, true
	found, err := session.All(ctx, c.clients.ListAutoPaging(ctx, params))
	if err != nil {
		return nil, err
	}
	list := make([]ClientCertificate, len(found))
	for i := range found {
		list[i] = clientCertificateOf(&found[i])
	}
	rank := func(c ClientCertificate) int {
		if c.Status == ClientRevoked {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(list, func(a, b ClientCertificate) int {
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(a.Name, b.Name)
	})
	return list, nil
}

// CreateClientCertificate makes a key of the kind KeyRSA (2048 bits) or KeyECDSA (P-256) on this device and has Cloudflare sign a certificate over it for name, valid for days. Cloudflare gets no more than the signing request: privateKey, in PKCS #8 as PEM, is nowhere but in what this returns.
func (c *Client) CreateClientCertificate(ctx context.Context, zoneID, name, key string, days int) (made ClientCertificate, privateKey string, err error) {
	signer, err := newKey(key)
	if err != nil {
		return ClientCertificate{}, "", err
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: name}}, signer)
	if err != nil {
		return ClientCertificate{}, "", err
	}
	secret, err := x509.MarshalPKCS8PrivateKey(signer)
	if err != nil {
		return ClientCertificate{}, "", err
	}
	answer, err := c.clients.New(ctx, client_certificates.ClientCertificateNewParams{ZoneID: sdk.String(zoneID), Csr: sdk.String(encoded("CERTIFICATE REQUEST", csr)), ValidityDays: sdk.Int(int64(days))}, session.Once())
	if err != nil {
		return ClientCertificate{}, "", err
	}
	if strings.TrimSpace(answer.Certificate) == "" {
		return ClientCertificate{}, "", errors.New("Cloudflare answered without a certificate")
	}
	made = clientCertificateOf(answer)
	if made.Name == "" {
		made.Name = name
	}
	return made, encoded("PRIVATE KEY", secret), nil
}

// RevokeClientCertificate ends the certificate id until it is restored. A firewall rule that only asks whether there is a certificate goes on taking it: it has to ask whether that is revoked too.
func (c *Client) RevokeClientCertificate(ctx context.Context, zoneID, id string) error {
	_, err := c.clients.Delete(ctx, id, client_certificates.ClientCertificateDeleteParams{ZoneID: sdk.String(zoneID)})
	return err
}

// RestoreClientCertificate makes the revoked certificate id good again.
func (c *Client) RestoreClientCertificate(ctx context.Context, zoneID, id string) error {
	_, err := c.clients.Edit(ctx, id, client_certificates.ClientCertificateEditParams{ZoneID: sdk.String(zoneID), Reactivate: sdk.Bool(true)})
	return err
}

// ClientHosts returns the hosts of the zone that ask visitors for a client certificate of the authority Cloudflare keeps. They only ask: a rule of the firewall turns away who has none.
func (c *Client) ClientHosts(ctx context.Context, zoneID string) ([]string, error) {
	var answer struct {
		Hosts []string `json:"hostnames"`
	}
	err := c.session.JSON(ctx, http.MethodGet, clientHostsPath(zoneID), nil, nil, &answer)
	return answer.Hosts, err
}

// SetClientHosts reads those hosts again, has change make the new list of them, and saves it. An error of change saves nothing.
func (c *Client) SetClientHosts(ctx context.Context, zoneID string, change func(now []string) ([]string, error)) ([]string, error) {
	now, err := c.ClientHosts(ctx, zoneID)
	if err != nil {
		return nil, err
	}
	next, err := change(now)
	if err != nil {
		return nil, err
	}
	var answer struct {
		Hosts []string `json:"hostnames"`
	}
	err = c.session.JSON(ctx, http.MethodPut, clientHostsPath(zoneID), nil, map[string]any{"hostnames": append([]string{}, next...)}, &answer)
	return answer.Hosts, err
}

func clientHostsPath(zoneID string) string {
	return "zones/" + url.PathEscape(zoneID) + "/certificate_authorities/hostname_associations"
}
