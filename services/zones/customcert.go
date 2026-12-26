package zones

import (
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/custom_certificates"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// How Cloudflare completes the chain of an uploaded certificate.
const (
	// BundleCompatible leads to the root that the most clients know, BundleModern to the nearest one.
	BundleCompatible = "ubiquitous"
	BundleModern     = "optimal"
	// BundleAsIs serves the chain as uploaded, which a certificate that no browser trusts needs.
	BundleAsIs = "force"
)

// CustomCertificate is a certificate from elsewhere that Cloudflare serves visitors. Its owner has to replace it before it expires.
type CustomCertificate struct {
	ID    string
	Hosts []string
	// Issuer is who signed it, and Bundle one of the constants above.
	Issuer, Bundle string
	// Status is "active", or on its way there, such as "pending".
	Status            string
	Uploaded, Expires time.Time
}

func customCertificateOf(c *custom_certificates.CustomCertificate) CustomCertificate {
	return CustomCertificate{ID: c.ID, Hosts: c.Hosts, Issuer: c.Issuer, Bundle: string(c.BundleMethod), Status: string(c.Status), Uploaded: c.UploadedOn, Expires: c.ExpiresOn}
}

// CustomCertificates returns the certificates uploaded to the zone, those that expire first at the top. Only the Business and Enterprise plans take any.
func (c *Client) CustomCertificates(ctx context.Context, zoneID string) ([]CustomCertificate, error) {
	found, err := session.All(ctx, c.custom.ListAutoPaging(ctx, custom_certificates.CustomCertificateListParams{ZoneID: cloudflare.F(zoneID)}))
	if err != nil {
		return nil, err
	}
	list := make([]CustomCertificate, len(found))
	for i := range found {
		list[i] = customCertificateOf(&found[i])
	}
	slices.SortStableFunc(list, func(a, b CustomCertificate) int { return a.Expires.Compare(b.Expires) })
	return list, nil
}

// errKeyMismatch says so before Cloudflare gets a key that is not the certificate's.
var errKeyMismatch = errors.New("the private key is not the one of this certificate")

// UploadCertificate has Cloudflare serve certificate, a chain as PEM text that begins with the site's own, with its privateKey, which has no password. bundle is one of the Bundle constants. Cloudflare gets the chain only for BundleAsIs, since it makes its own for the others. With an id it takes the place of that uploaded certificate, else it is a new one, for clients that name the host they want, as all of today's do.
func (c *Client) UploadCertificate(ctx context.Context, zoneID, id, certificate, privateKey, bundle string) (CustomCertificate, error) {
	if !KeyFits(certificate, privateKey) {
		return CustomCertificate{}, errKeyMismatch
	}
	key := onlyKey(privateKey)
	if bundle != BundleAsIs {
		certificate = onlySite(certificate)
	}
	method, path := http.MethodPost, "zones/"+url.PathEscape(zoneID)+"/custom_certificates"
	body := map[string]any{"certificate": strings.TrimSpace(certificate) + "\n", "private_key": key, "bundle_method": bundle}
	if id == "" {
		body["type"] = "sni_custom"
	} else {
		method, path = http.MethodPatch, path+"/"+url.PathEscape(id)
	}
	var saved custom_certificates.CustomCertificate
	if err := c.session.JSON(ctx, method, path, nil, body, &saved); err != nil {
		return CustomCertificate{}, err
	}
	return customCertificateOf(&saved), nil
}

// KeyFits reports whether privateKey is that of the first certificate in certificate, both as PEM text. One with a password is not known to be.
func KeyFits(certificate, privateKey string) bool {
	_, err := tls.X509KeyPair([]byte(certificate), []byte(privateKey))
	return err == nil
}

// onlySite is the first certificate in text, which is the site's own.
func onlySite(text string) string {
	for rest := []byte(text); ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			return text
		}
		if block.Type == "CERTIFICATE" {
			return string(pem.EncodeToMemory(block))
		}
	}
}

// onlyKey is the private key in text, without the curve's parameters that OpenSSL writes before one, which Cloudflare refuses.
func onlyKey(text string) string {
	for rest := []byte(text); ; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil {
			return text
		}
		if strings.HasSuffix(block.Type, "PRIVATE KEY") {
			return string(pem.EncodeToMemory(block))
		}
	}
}

// DeleteCustomCertificate removes an uploaded certificate: its hosts get another one that covers them, or HTTPS fails for them.
func (c *Client) DeleteCustomCertificate(ctx context.Context, zoneID, id string) error {
	_, err := c.custom.Delete(ctx, id, custom_certificates.CustomCertificateDeleteParams{ZoneID: cloudflare.F(zoneID)})
	return session.Gone(err)
}
