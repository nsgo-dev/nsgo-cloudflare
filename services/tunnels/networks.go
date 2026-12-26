package tunnels

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"strings"
	"time"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// PrivateRoute leads devices connected to Cloudflare through a tunnel, to a private network or to a private hostname.
type PrivateRoute struct {
	ID string
	// Network is the range of addresses the route leads to, such as "10.20.0.0/16", empty when it leads to Hostname.
	Network string
	// VirtualNetworkID is the virtual network Network is in, the default one when a new route leaves it empty. VirtualNetwork is its name, which only PrivateRoutes answers. A hostname is in none.
	VirtualNetworkID, VirtualNetwork string
	// Hostname is the name the route leads to, with those under it unless Exact.
	Hostname string
	Exact    bool
	Comment  string
	Created  time.Time
}

// VirtualNetwork keeps apart private networks whose addresses overlap: each has routes of its own, and a device uses one at a time.
type VirtualNetwork struct {
	ID, Name, Comment string
	// Default is whether routes and devices that name no virtual network are in this one. One always is, until another is made the default.
	Default bool
	Created time.Time
}

// networks are the services of private networks.
type networks struct {
	routes    *zero_trust.NetworkRouteService
	hostnames *zero_trust.NetworkHostnameRouteService
	virtual   *zero_trust.NetworkVirtualNetworkService
}

func newNetworks(s *session.Session) networks {
	return networks{routes: zero_trust.NewNetworkRouteService(s.Options()...), hostnames: zero_trust.NewNetworkHostnameRouteService(s.Options()...), virtual: zero_trust.NewNetworkVirtualNetworkService(s.Options()...)}
}

func hostnameRoute(r *zero_trust.HostnameRoute) PrivateRoute {
	// The SDK does not know yet how a route matches names.
	return PrivateRoute{ID: r.ID, Hostname: r.Hostname, Exact: r.JSON.ExtraFields["match_type"].Raw() == `"exact"`, Comment: r.Comment, Created: r.CreatedAt}
}

// matching says how a hostname's route matches names.
func matching(exact bool) option.RequestOption {
	kind := "suffix"
	if exact {
		kind = "exact"
	}
	return option.WithJSONSet("match_type", kind)
}

// PrivateRoutes returns the private routes of the tunnel tunnelID: those to networks by address, then those to hostnames by name.
func (c *Client) PrivateRoutes(ctx context.Context, accountID, tunnelID string) ([]PrivateRoute, error) {
	found, err := session.All(ctx, c.networks.routes.ListAutoPaging(ctx, zero_trust.NetworkRouteListParams{AccountID: cloudflare.F(accountID), TunnelID: cloudflare.F(tunnelID), IsDeleted: cloudflare.F(false), PerPage: cloudflare.F(1000.0)}))
	if err != nil {
		return nil, err
	}
	named, err := session.All(ctx, c.networks.hostnames.ListAutoPaging(ctx, zero_trust.NetworkHostnameRouteListParams{AccountID: cloudflare.F(accountID), TunnelID: cloudflare.F(tunnelID), IsDeleted: cloudflare.F(false), PerPage: cloudflare.F(1000.0)}))
	if err != nil {
		return nil, err
	}
	list := make([]PrivateRoute, 0, len(found)+len(named))
	for _, r := range found {
		list = append(list, PrivateRoute{ID: r.ID, Network: r.Network, VirtualNetworkID: r.VirtualNetworkID, VirtualNetwork: r.VirtualNetworkName, Comment: r.Comment, Created: r.CreatedAt})
	}
	for _, r := range named {
		list = append(list, hostnameRoute(&r))
	}
	address := func(r PrivateRoute) netip.Prefix { p, _ := netip.ParsePrefix(r.Network); return p }
	slices.SortStableFunc(list, func(a, b PrivateRoute) int {
		if a.Hostname != "" || b.Hostname != "" {
			return strings.Compare(a.Hostname, b.Hostname)
		}
		x, y := address(a), address(b)
		return cmp.Or(x.Addr().Compare(y.Addr()), cmp.Compare(x.Bits(), y.Bits()), strings.Compare(a.VirtualNetwork, b.VirtualNetwork))
	})
	return list, nil
}

// AddPrivateRoute has r lead through the tunnel tunnelID: to r.Hostname, or to r.Network without one.
func (c *Client) AddPrivateRoute(ctx context.Context, accountID, tunnelID string, r PrivateRoute) (PrivateRoute, error) {
	if r.Hostname != "" {
		options := []option.RequestOption{session.Once()}
		if r.Exact {
			options = append(options, matching(true))
		}
		made, err := c.networks.hostnames.New(ctx, zero_trust.NetworkHostnameRouteNewParams{AccountID: cloudflare.F(accountID), TunnelID: cloudflare.F(tunnelID), Hostname: cloudflare.F(r.Hostname), Comment: cloudflare.F(r.Comment)}, options...)
		if err != nil {
			return PrivateRoute{}, err
		}
		return hostnameRoute(made), nil
	}
	params := zero_trust.NetworkRouteNewParams{AccountID: cloudflare.F(accountID), TunnelID: cloudflare.F(tunnelID), Network: cloudflare.F(r.Network), Comment: cloudflare.F(r.Comment)}
	if r.VirtualNetworkID != "" {
		params.VirtualNetworkID = cloudflare.F(r.VirtualNetworkID)
	}
	made, err := c.networks.routes.New(ctx, params, session.Once())
	if err != nil {
		return PrivateRoute{}, err
	}
	return PrivateRoute{ID: made.ID, Network: made.Network, VirtualNetworkID: made.VirtualNetworkID, Comment: made.Comment, Created: made.CreatedAt}, nil
}

// ChangePrivateRoute makes the route old what next says, sending only what differs. A route to a network stays one, as does one to a hostname.
func (c *Client) ChangePrivateRoute(ctx context.Context, accountID string, old, next PrivateRoute) error {
	if old.Hostname != "" {
		params := zero_trust.NetworkHostnameRouteEditParams{AccountID: cloudflare.F(accountID)}
		if next.Hostname != old.Hostname {
			params.Hostname = cloudflare.F(next.Hostname)
		}
		if next.Comment != old.Comment {
			params.Comment = cloudflare.F(next.Comment)
		}
		options := []option.RequestOption{session.Once()}
		if next.Exact != old.Exact {
			options = append(options, matching(next.Exact))
		}
		_, err := c.networks.hostnames.Edit(ctx, old.ID, params, options...)
		return err
	}
	params := zero_trust.NetworkRouteEditParams{AccountID: cloudflare.F(accountID)}
	if next.Network != old.Network {
		params.Network = cloudflare.F(next.Network)
	}
	if next.VirtualNetworkID != old.VirtualNetworkID {
		params.VirtualNetworkID = cloudflare.F(next.VirtualNetworkID)
	}
	if next.Comment != old.Comment {
		params.Comment = cloudflare.F(next.Comment)
	}
	_, err := c.networks.routes.Edit(ctx, old.ID, params, session.Once())
	return err
}

// DeletePrivateRoute ends the route r.
func (c *Client) DeletePrivateRoute(ctx context.Context, accountID string, r PrivateRoute) error {
	var err error
	if r.Hostname != "" {
		_, err = c.networks.hostnames.Delete(ctx, r.ID, zero_trust.NetworkHostnameRouteDeleteParams{AccountID: cloudflare.F(accountID)})
	} else {
		_, err = c.networks.routes.Delete(ctx, r.ID, zero_trust.NetworkRouteDeleteParams{AccountID: cloudflare.F(accountID)})
	}
	return session.Gone(err)
}

func virtualNetworkOf(n *zero_trust.VirtualNetwork) VirtualNetwork {
	return VirtualNetwork{ID: n.ID, Name: n.Name, Comment: n.Comment, Default: n.IsDefaultNetwork, Created: n.CreatedAt}
}

// VirtualNetworks returns the account's virtual networks, the default one first and the others by name.
func (c *Client) VirtualNetworks(ctx context.Context, accountID string) ([]VirtualNetwork, error) {
	found, err := session.All(ctx, c.networks.virtual.ListAutoPaging(ctx, zero_trust.NetworkVirtualNetworkListParams{AccountID: cloudflare.F(accountID), IsDeleted: cloudflare.F(false), PerPage: cloudflare.F(int64(1000))}))
	if err != nil {
		return nil, err
	}
	list := make([]VirtualNetwork, 0, len(found))
	for _, n := range found {
		list = append(list, virtualNetworkOf(&n))
	}
	slices.SortStableFunc(list, func(a, b VirtualNetwork) int {
		switch {
		case a.Default == b.Default:
			return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		case a.Default:
			return -1
		}
		return 1
	})
	return list, nil
}

// AddVirtualNetwork makes the virtual network n, which takes the place of the default one when n is Default.
func (c *Client) AddVirtualNetwork(ctx context.Context, accountID string, n VirtualNetwork) (VirtualNetwork, error) {
	made, err := c.networks.virtual.New(ctx, zero_trust.NetworkVirtualNetworkNewParams{AccountID: cloudflare.F(accountID), Name: cloudflare.F(n.Name), Comment: cloudflare.F(n.Comment), IsDefaultNetwork: cloudflare.F(n.Default)}, session.Once())
	if err != nil {
		return VirtualNetwork{}, err
	}
	return virtualNetworkOf(made), nil
}

// ChangeVirtualNetwork makes the virtual network old what next says, sending only what differs. The default one stays so until another is made the default.
func (c *Client) ChangeVirtualNetwork(ctx context.Context, accountID string, old, next VirtualNetwork) error {
	params := zero_trust.NetworkVirtualNetworkEditParams{AccountID: cloudflare.F(accountID)}
	if next.Name != old.Name {
		params.Name = cloudflare.F(next.Name)
	}
	if next.Comment != old.Comment {
		params.Comment = cloudflare.F(next.Comment)
	}
	if next.Default != old.Default {
		params.IsDefaultNetwork = cloudflare.F(next.Default)
	}
	_, err := c.networks.virtual.Edit(ctx, old.ID, params, session.Once())
	return err
}

// DeleteVirtualNetwork removes the virtual network id. Cloudflare refuses while routes are in it.
func (c *Client) DeleteVirtualNetwork(ctx context.Context, accountID, id string) error {
	_, err := c.networks.virtual.Delete(ctx, id, zero_trust.NetworkVirtualNetworkDeleteParams{AccountID: cloudflare.F(accountID)})
	return session.Gone(err)
}

// networkOf reads a range of addresses as typed, without the bits that name a host in it. A single address is a range of its own.
func networkOf(text string) (string, bool) {
	text = strings.TrimSpace(input.Narrow(text))
	if a, err := netip.ParseAddr(text); err == nil && a.Zone() == "" {
		return netip.PrefixFrom(a, a.BitLen()).String(), true
	}
	p, err := netip.ParsePrefix(text)
	if err != nil {
		return text, false
	}
	return p.Masked().String(), true
}
