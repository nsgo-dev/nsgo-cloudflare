package access

import (
	"context"
	"net/http"
)

// Organization is what an account's Access has once.
type Organization struct {
	Name string
	// Domain is where people sign in, such as "acme.cloudflareaccess.com".
	Domain string
}

// Callback is the address a login method's provider sends people back to, which has to be registered there. It is empty without a Domain.
func (o Organization) Callback() string {
	if o.Domain == "" {
		return ""
	}
	return "https://" + o.Domain + "/cdn-cgi/access/callback"
}

// Organization returns the account's Zero Trust organization.
func (c *Client) Organization(ctx context.Context, accountID string) (Organization, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "organizations"), nil, nil, &f); err != nil {
		return Organization{}, err
	}
	var o Organization
	f.get("name", &o.Name)
	f.get("auth_domain", &o.Domain)
	return o, nil
}
