package rules

import (
	"context"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/custom_pages"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// ErrorPage is what visitors see for one kind of error, block or challenge.
type ErrorPage struct {
	// ID is what Cloudflare calls the kind, such as "500_errors".
	ID, Description string
	// Custom is a page of the zone's own, which Cloudflare copied from URL.
	Custom bool
	URL    string
	// Tokens have to be in the HTML of a page of one's own. Cloudflare puts what they stand for in their place, such as the challenge itself.
	Tokens   []string
	Modified time.Time
}

// ErrorPages returns the zone's page for every kind.
func (c *Client) ErrorPages(ctx context.Context, zoneID string) ([]ErrorPage, error) {
	found, err := session.All(ctx, c.errorPages.ListAutoPaging(ctx, custom_pages.CustomPageListParams{ZoneID: sdk.String(zoneID)}))
	if err != nil {
		return nil, err
	}
	list := make([]ErrorPage, len(found))
	for i, p := range found {
		list[i] = ErrorPage{ID: p.ID, Description: p.Description, Custom: p.State == custom_pages.CustomPageListResponseStateCustomized, URL: p.URL, Tokens: p.RequiredTokens, Modified: p.ModifiedOn}
	}
	return list, nil
}

// SetErrorPage has Cloudflare copy the page at url and show it for the kind id, or go back to its own page when url is empty. The copy stays as it is until this is called again, also when the page at url changes.
func (c *Client) SetErrorPage(ctx context.Context, zoneID, id, url string) error {
	params := custom_pages.CustomPageUpdateParams{ZoneID: sdk.String(zoneID)}
	params.State.Value, params.State.Present = custom_pages.CustomPageUpdateParamsStateDefault, true
	params.URL.Null, params.URL.Present = true, true
	if url != "" {
		params.State.Value = custom_pages.CustomPageUpdateParamsStateCustomized
		params.URL = sdk.String(url)
	}
	_, err := c.errorPages.Update(ctx, custom_pages.CustomPageUpdateParamsIdentifier(id), params)
	return err
}
