package access

import (
	"context"
	"net/http"

	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// own is p, which belongs to one application, as that application's list of policies takes it: whole, since no other list has it.
func (p Policy) own(l link) fields {
	f := p.body()
	f.set("id", l.ID)
	f.set("precedence", l.Precedence)
	return f
}

// AppPolicy returns the policy id that belongs to the application appID alone. Applications from before reusable policies have such policies.
func (c *Client) AppPolicy(ctx context.Context, accountID, appID, id string) (Policy, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "apps", appID, "policies", id), nil, nil, &f); err != nil {
		return Policy{}, err
	}
	return policyOf(f), nil
}

// UpdateAppPolicy is UpdatePolicy for a policy that belongs to the application appID, in which it keeps its place.
func (c *Client) UpdateAppPolicy(ctx context.Context, accountID, appID, id string, change func(*Policy) error) (Policy, error) {
	p, err := c.AppPolicy(ctx, accountID, appID, id)
	if err != nil {
		return Policy{}, err
	}
	if err := change(&p); err != nil {
		return Policy{}, err
	}
	body := p.body()
	if place, there := p.rawFields()["precedence"]; there {
		body["precedence"] = place
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "apps", appID, "policies", id), nil, body, &f); err != nil {
		return Policy{}, err
	}
	return policyOf(f), nil
}

// DeleteAppPolicy removes the policy id that belongs to the application appID.
func (c *Client) DeleteAppPolicy(ctx context.Context, accountID, appID, id string) error {
	_, err := c.own.Delete(ctx, appID, id, zero_trust.AccessApplicationPolicyDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// MakeReusable turns the policy id, which belongs to the application appID, into one of the account's reusable policies. Infrastructure applications take none.
func (c *Client) MakeReusable(ctx context.Context, accountID, appID, id string) error {
	return c.session.JSON(ctx, http.MethodPut, path(accountID, "apps", appID, "policies", id, "make_reusable"), nil, nil, nil)
}
