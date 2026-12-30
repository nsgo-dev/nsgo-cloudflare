package gateway

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Endpoint is one of the ways to ask a location.
type Endpoint string

const (
	OverHTTPS Endpoint = "doh"
	OverTLS   Endpoint = "dot"
	OverIPv4  Endpoint = "ipv4"
	OverIPv6  Endpoint = "ipv6"
)

// Endpoints are the ways to ask a location, in the order they show.
var Endpoints = []Endpoint{OverHTTPS, OverTLS, OverIPv4, OverIPv6}

// SharedIPv4 is the ID of the pair of addresses that locations have without one of their own. Gateway tells who asks there by the network the query comes from.
const SharedIPv4 = "0e4a32c6-6fb8-4858-9296-98f51631e8e6"

// Location is a place that sends its DNS queries to Gateway, such as an office or a roaming device, with the addresses it sends them to.
type Location struct {
	ID, Name string
	// Default is the location of the queries that belong to no other.
	Default bool
	// ClientSubnet sends part of the asker's address on, for answers near it.
	ClientSubnet bool
	// Subdomain names the location in the addresses of OverHTTPS and OverTLS, which HTTPS and TLS write out.
	Subdomain string
	// IPv4, Backup and IPv6 are the resolver's addresses, empty for one the location has not.
	IPv4, Backup, IPv6 string
	// Dedicated is a location whose IPv4 addresses are the account's own.
	Dedicated bool
	// Off are the endpoints that do not answer.
	Off []Endpoint
	// Networks are where the location's queries over IPv4 come from, in CIDR form.
	Networks         []string
	Created, Updated time.Time
	fields           fields
}

// HTTPS is the address for DNS over HTTPS, empty without a subdomain.
func (l Location) HTTPS() string {
	if l.Subdomain == "" {
		return ""
	}
	return "https://" + l.Subdomain + ".cloudflare-gateway.com/dns-query"
}

// TLS is the name of the server for DNS over TLS, empty without a subdomain.
func (l Location) TLS() string {
	if l.Subdomain == "" {
		return ""
	}
	return l.Subdomain + ".cloudflare-gateway.com"
}

// Answers reports whether the location can be asked by way of e.
func (l Location) Answers(e Endpoint) bool { return !slices.Contains(l.Off, e) }

var shownLocation = []string{"id", "name", "client_default", "ecs_support", "doh_subdomain", "ip", "ipv4_destination", "ipv4_destination_backup", "dns_destination_ips_id", "dns_destination_ipv6_block_id", "networks", "created_at", "updated_at"}

// Settings returns what Location has no field for, such as the networks an endpoint is limited to, by name. UpdateLocation keeps them.
func (l Location) Settings() []Setting {
	f := fields{}
	for k, v := range l.fields {
		f[k] = v
	}
	if endpoints := l.fields.Object("endpoints"); endpoints != nil {
		for _, e := range Endpoints {
			if one := endpoints.Object(string(e)); one != nil {
				delete(one, "enabled")
				endpoints.Set(string(e), one)
			}
		}
		f.Set("endpoints", endpoints)
	}
	return f.Settings("", shownLocation...)
}

type network struct {
	Network string `json:"network"`
}

func locationOf(f fields) Location {
	l := Location{fields: f, ID: f.Text("id"), Name: f.Text("name"), Default: f.Flag("client_default"), ClientSubnet: f.Flag("ecs_support"), Subdomain: f.Text("doh_subdomain"),
		IPv4: f.Text("ipv4_destination"), Backup: f.Text("ipv4_destination_backup"), IPv6: f.Text("ip"), Created: f.Time("created_at"), Updated: f.Time("updated_at")}
	pair := f.Text("dns_destination_ips_id")
	l.Dedicated = pair != "" && pair != SharedIPv4
	endpoints := f.Object("endpoints")
	for _, e := range Endpoints {
		// A location from before there was a choice answers everywhere.
		if one := endpoints.Object(string(e)); one != nil && !one.Flag("enabled") {
			l.Off = append(l.Off, e)
		}
	}
	var networks []network
	f.Get("networks", &networks)
	for _, n := range networks {
		l.Networks = append(l.Networks, n.Network)
	}
	return l
}

// body is l as Cloudflare takes it.
func (l Location) body() fields {
	f := l.fields.Writable("id", "created_at", "updated_at", "doh_subdomain", "ip", "ipv4_destination", "ipv4_destination_backup")
	f.Set("name", l.Name)
	f.Set("client_default", l.Default)
	f.Set("ecs_support", l.ClientSubnet)
	endpoints := f.Object("endpoints")
	// Without a choice made there is none to send.
	if endpoints != nil || len(l.Off) > 0 || l.fields == nil {
		if endpoints == nil {
			endpoints = fields{}
		}
		for _, e := range Endpoints {
			one := endpoints.Object(string(e))
			if one == nil {
				one = fields{}
			}
			one.Set("enabled", l.Answers(e))
			endpoints.Set(string(e), one)
		}
		f.Set("endpoints", endpoints)
	}
	networks := make([]network, len(l.Networks))
	for i, n := range l.Networks {
		networks[i] = network{n}
	}
	f.Set("networks", networks)
	return f
}

// Locations returns the account's DNS locations by name, the default one first.
func (c *Client) Locations(ctx context.Context, accountID string) ([]Location, error) {
	var page struct {
		sdk.Status
		Result []fields `json:"result"`
	}
	var resp *http.Response
	if _, err := c.locations.List(ctx, zero_trust.GatewayLocationListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Location, len(page.Result))
	for i, f := range page.Result {
		list[i] = locationOf(f)
	}
	list = byName(list, func(l Location) string { return cmp.Or(l.Name, l.ID) })
	slices.SortStableFunc(list, func(a, b Location) int {
		switch {
		case a.Default == b.Default:
			return 0
		case a.Default:
			return -1
		}
		return 1
	})
	return list, nil
}

// Location returns the DNS location id.
func (c *Client) Location(ctx context.Context, accountID, id string) (Location, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "locations", id), nil, nil, &f); err != nil {
		return Location{}, err
	}
	return locationOf(f), nil
}

// AddLocation makes a DNS location. Cloudflare gives it its addresses.
func (c *Client) AddLocation(ctx context.Context, accountID string, l Location) (Location, error) {
	l.fields = nil
	var f fields
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "locations"), nil, l.body(), &f); err != nil {
		return Location{}, err
	}
	return locationOf(f), nil
}

// UpdateLocation reads the location id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does every setting Location does not hold. An error of change saves nothing.
func (c *Client) UpdateLocation(ctx context.Context, accountID, id string, change func(*Location) error) (Location, error) {
	l, err := c.Location(ctx, accountID, id)
	if err != nil {
		return Location{}, err
	}
	if err := change(&l); err != nil {
		return Location{}, err
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "locations", id), nil, l.body(), &f); err != nil {
		return Location{}, err
	}
	return locationOf(f), nil
}

// DeleteLocation removes the location id. Its addresses stop answering, and a new location gets others.
func (c *Client) DeleteLocation(ctx context.Context, accountID, id string) error {
	_, err := c.locations.Delete(ctx, id, zero_trust.GatewayLocationDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}
