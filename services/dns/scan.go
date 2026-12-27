package dns

import (
	"cmp"
	"context"
	"encoding/json"

	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Scan has Cloudflare look for the records the domain has at the DNS provider that answers for it now, as before its name servers change. It goes on after Scan returns, tries the names that are common only, and adds nothing to the zone: Found has what it found, and Review adds it.
func (c *Client) Scan(ctx context.Context, zoneID string) error {
	_, err := c.records.ScanTrigger(ctx, cfdns.RecordScanTriggerParams{ZoneID: sdk.String(zoneID)})
	return err
}

// Found returns the records a scan has found so far that wait for Review, by name and then type. Cloudflare does not say when a scan is over.
func (c *Client) Found(ctx context.Context, zoneID string) ([]Record, error) {
	found, err := session.All(ctx, c.records.ScanListAutoPaging(ctx, cfdns.RecordScanListParams{ZoneID: sdk.String(zoneID)}))
	if err != nil {
		return nil, err
	}
	return recordsOf(found), nil
}

// Review adds the records of accept, which Found returned and the caller may have changed, to the zone, and forgets those with the IDs of reject. It returns the added ones as Cloudflare keeps them.
func (c *Client) Review(ctx context.Context, zoneID string, accept []Record, reject []string) ([]Record, error) {
	params := cfdns.RecordScanReviewParams{ZoneID: sdk.String(zoneID)}
	if len(accept) > 0 {
		list := make([]cfdns.RecordScanReviewParamsAcceptUnion, len(accept))
		for i, r := range accept {
			body := cfdns.RecordScanReviewParamsAccept{Name: sdk.String(r.Name), Comment: sdk.String(r.Comment)}
			body.Type.Value, body.Type.Present = cfdns.RecordScanReviewParamsAcceptsType(r.Type), true
			body.TTL.Value, body.TTL.Present = cfdns.TTL(cmp.Or(r.TTL, Automatic)), true
			if structured(r.Type) {
				body.Data.Value, body.Data.Present = r.Data, true
			} else {
				body.Content = sdk.String(r.Content)
			}
			if CanProxy(r.Type) {
				body.Proxied = sdk.Bool(r.Proxied)
			}
			if prioritized(r.Type) {
				body.Priority = sdk.Float(float64(r.Priority))
			}
			list[i] = body
		}
		params.Accepts.Value, params.Accepts.Present = list, true
	}
	if len(reject) > 0 {
		list := make([]cfdns.RecordScanReviewParamsReject, len(reject))
		for i, id := range reject {
			list[i] = cfdns.RecordScanReviewParamsReject{ID: sdk.String(id)}
		}
		params.Rejects.Value, params.Rejects.Present = list, true
	}
	done, err := c.records.ScanReview(ctx, params, session.Once())
	if err != nil {
		return nil, err
	}
	return recordsOf(done.Accepts), nil
}

// recordsOf reads what the SDK, which takes every record for an A record, leaves in the answer's own text.
func recordsOf(found []cfdns.RecordResponse) []Record {
	list := make([]Record, len(found))
	for i := range found {
		var r recordJSON
		_ = json.Unmarshal([]byte(found[i].JSON.RawJSON()), &r)
		list[i] = r.record()
	}
	return sorted(list)
}
