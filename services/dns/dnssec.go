package dns

import (
	"context"

	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
)

// The states of DNSSEC.
const (
	// DNSSECActive is on, with the DS record at the registrar.
	DNSSECActive = "active"
	// DNSSECPending is on, without the DS record at the registrar yet.
	DNSSECPending = "pending"
	// DNSSECLeaving is turned off while the registrar still has the DS record. Cloudflare goes on signing, or the domain would stop resolving.
	DNSSECLeaving = "pending-disabled"
	// DNSSECDisabled is off, and the registrar has no DS record.
	DNSSECDisabled = "disabled"
	DNSSECError    = "error"
)

// DNSSEC is whether Cloudflare signs a zone's records, and what the domain's registrar has to know for others to check it. All but Status is empty while it was never on.
type DNSSEC struct {
	Status string
	// DS is the DS record as a line of a DNS file. The fields below it are its parts, which some registrars ask for one by one.
	DS     string
	KeyTag int
	// Algorithm and DigestType are the numbers of what KeyType and DigestAlgorithm name.
	Algorithm, KeyType          string
	DigestType, DigestAlgorithm string
	Digest                      string
	// Flags and PublicKey are the key's own, which a few registrars take in place of the digest.
	Flags     int
	PublicKey string
}

func dnssecOf(d *cfdns.DNSSEC) DNSSEC {
	return DNSSEC{Status: string(d.Status), DS: d.DS, KeyTag: int(d.KeyTag), Algorithm: d.Algorithm, KeyType: d.KeyType, DigestType: d.DigestType, DigestAlgorithm: d.DigestAlgorithm, Digest: d.Digest,
		Flags: int(d.Flags), PublicKey: d.PublicKey}
}

// DNSSEC returns the state of the zone's.
func (c *Client) DNSSEC(ctx context.Context, zoneID string) (DNSSEC, error) {
	d, err := c.dnssec.Get(ctx, cfdns.DNSSECGetParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return DNSSEC{}, err
	}
	return dnssecOf(d), nil
}

// SetDNSSEC turns the zone's on or off. Turned on, it waits for the DS record at the domain's registrar, which Cloudflare adds by itself for its own Registrar and for .ch and .cz. Before turning it off, remove that record there and let it expire.
func (c *Client) SetDNSSEC(ctx context.Context, zoneID string, on bool) (DNSSEC, error) {
	status := cfdns.DNSSECEditParamsStatusDisabled
	if on {
		status = cfdns.DNSSECEditParamsStatusActive
	}
	params := cfdns.DNSSECEditParams{ZoneID: sdk.String(zoneID)}
	params.Status.Value, params.Status.Present = status, true
	d, err := c.dnssec.Edit(ctx, params)
	if err != nil {
		return DNSSEC{}, err
	}
	return dnssecOf(d), nil
}
