package dns

import (
	"context"

	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"
	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Cloudflare deletes and changes this many records at once, of a zone on the free plan and of the others.
const (
	MaxBatchFree = 200
	MaxBatch     = 3500
)

// Change is what Batch changes of the record ID. What is nil stays.
type Change struct {
	ID      string
	Proxied *bool
	TTL     *int
	Content *string
}

// Batch removes the records whose IDs are deletes and then changes others, all of it or, when Cloudflare refuses one of them, nothing. Its answers for the records reach the world one by one, however.
func (c *Client) Batch(ctx context.Context, zoneID string, deletes []string, changes []Change) error {
	_, err := c.batch(ctx, zoneID, deletes, changes)
	return err
}

// batch is Batch, and returns the records it changed.
func (c *Client) batch(ctx context.Context, zoneID string, deletes []string, changes []Change) ([]Record, error) {
	params := cfdns.RecordBatchParams{ZoneID: sdk.String(zoneID)}
	if len(deletes) > 0 {
		gone := make([]cfdns.RecordBatchParamsDelete, len(deletes))
		for i, id := range deletes {
			gone[i].ID = sdk.String(id)
		}
		params.Deletes.Value, params.Deletes.Present = gone, true
	}
	if len(changes) > 0 {
		patches := make([]cfdns.BatchPatchUnionParam, len(changes))
		for i, one := range changes {
			// The SDK has a type for each type of record, which differ in nothing of this.
			patch := cfdns.BatchPatchARecordParam{ID: sdk.String(one.ID)}
			if one.Proxied != nil {
				patch.Proxied = sdk.Bool(*one.Proxied)
			}
			if one.TTL != nil {
				patch.TTL.Value, patch.TTL.Present = cfdns.TTL(*one.TTL), true
			}
			if one.Content != nil {
				patch.Content = sdk.String(*one.Content)
			}
			patches[i] = patch
		}
		params.Patches.Value, params.Patches.Present = patches, true
	}
	// Sent again after a lost answer, it would be refused for the records the first one deleted.
	var done struct {
		Result struct {
			Patches []recordJSON `json:"patches"`
		} `json:"result"`
	}
	if _, err := c.records.Batch(ctx, params, option.WithResponseBodyInto(&done), session.Once()); err != nil {
		return nil, err
	}
	changed := make([]Record, len(done.Result.Patches))
	for i := range changed {
		changed[i] = done.Result.Patches[i].record()
	}
	return changed, nil
}
