package tunnels

import (
	"cmp"
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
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

type networkRouteJSON struct {
	ID                 string    `json:"id"`
	Network            string    `json:"network"`
	VirtualNetworkID   string    `json:"virtual_network_id"`
	VirtualNetworkName string    `json:"virtual_network_name"`
	Comment            string    `json:"comment"`
	CreatedAt          time.Time `json:"created_at"`
}

type hostnameRouteJSON struct {
	ID        string    `json:"id"`
	Hostname  string    `json:"hostname"`
	MatchType string    `json:"match_type"`
	Comment   string    `json:"comment"`
	CreatedAt time.Time `json:"created_at"`
}

type parsedNetRoute struct {
	route  PrivateRoute
	prefix netip.Prefix
}

// PrivateRoutes returns the private routes of the tunnel tunnelID: those to networks by address, then those to hostnames by name.
func (c *Client) PrivateRoutes(ctx context.Context, accountID, tunnelID string) ([]PrivateRoute, error) {
	var netRoutes []parsedNetRoute
	var seenNet map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []networkRouteJSON `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		params := zero_trust.NetworkRouteListParams{AccountID: sdk.String(accountID), TunnelID: sdk.String(tunnelID), IsDeleted: sdk.Bool(false), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(1000.0)}
		var resp *http.Response
		if _, err := c.networks.routes.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 {
			capHint := len(page.Result)
			if page.Info.TotalCount > capHint {
				capHint = min(page.Info.TotalCount, 100000)
			}
			netRoutes = make([]parsedNetRoute, len(page.Result), capHint)
			for i := range page.Result {
				r := &page.Result[i]
				p, _ := netip.ParsePrefix(r.Network)
				netRoutes[i] = parsedNetRoute{
					route:  PrivateRoute{ID: r.ID, Network: r.Network, VirtualNetworkID: r.VirtualNetworkID, VirtualNetwork: r.VirtualNetworkName, Comment: r.Comment, Created: r.CreatedAt},
					prefix: p,
				}
			}
			if page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages {
				break
			}
			continue
		}
		if seenNet == nil {
			seenNet = make(map[string]struct{}, len(netRoutes)+len(page.Result))
			for i := range netRoutes {
				if netRoutes[i].route.ID != "" {
					seenNet[netRoutes[i].route.ID] = struct{}{}
				}
			}
		}
		added := 0
		for i := range page.Result {
			r := &page.Result[i]
			if r.ID != "" {
				if _, dup := seenNet[r.ID]; dup {
					continue
				}
				seenNet[r.ID] = struct{}{}
			}
			p, _ := netip.ParsePrefix(r.Network)
			netRoutes = append(netRoutes, parsedNetRoute{
				route:  PrivateRoute{ID: r.ID, Network: r.Network, VirtualNetworkID: r.VirtualNetworkID, VirtualNetwork: r.VirtualNetworkName, Comment: r.Comment, Created: r.CreatedAt},
				prefix: p,
			})
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}

	var hostRoutes []PrivateRoute
	var seenHost map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []hostnameRouteJSON `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		params := zero_trust.NetworkHostnameRouteListParams{AccountID: sdk.String(accountID), TunnelID: sdk.String(tunnelID), IsDeleted: sdk.Bool(false), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(1000.0)}
		var resp *http.Response
		if _, err := c.networks.hostnames.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 {
			capHint := len(page.Result)
			if page.Info.TotalCount > capHint {
				capHint = min(page.Info.TotalCount, 100000)
			}
			hostRoutes = make([]PrivateRoute, len(page.Result), capHint)
			for i := range page.Result {
				r := &page.Result[i]
				hostRoutes[i] = PrivateRoute{ID: r.ID, Hostname: r.Hostname, Exact: r.MatchType == "exact", Comment: r.Comment, Created: r.CreatedAt}
			}
			if page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages {
				break
			}
			continue
		}
		if seenHost == nil {
			seenHost = make(map[string]struct{}, len(hostRoutes)+len(page.Result))
			for i := range hostRoutes {
				if hostRoutes[i].ID != "" {
					seenHost[hostRoutes[i].ID] = struct{}{}
				}
			}
		}
		added := 0
		for i := range page.Result {
			r := &page.Result[i]
			if r.ID != "" {
				if _, dup := seenHost[r.ID]; dup {
					continue
				}
				seenHost[r.ID] = struct{}{}
			}
			hostRoutes = append(hostRoutes, PrivateRoute{ID: r.ID, Hostname: r.Hostname, Exact: r.MatchType == "exact", Comment: r.Comment, Created: r.CreatedAt})
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}

	slices.SortStableFunc(netRoutes, func(a, b parsedNetRoute) int {
		return cmp.Or(a.prefix.Addr().Compare(b.prefix.Addr()), cmp.Compare(a.prefix.Bits(), b.prefix.Bits()), strings.Compare(a.route.VirtualNetwork, b.route.VirtualNetwork))
	})
	slices.SortStableFunc(hostRoutes, func(a, b PrivateRoute) int {
		return strings.Compare(a.Hostname, b.Hostname)
	})

	list := make([]PrivateRoute, len(netRoutes)+len(hostRoutes))
	for i := range netRoutes {
		list[i] = netRoutes[i].route
	}
	copy(list[len(netRoutes):], hostRoutes)
	return list, nil
}

// AddPrivateRoute has r lead through the tunnel tunnelID: to r.Hostname, or to r.Network without one.
func (c *Client) AddPrivateRoute(ctx context.Context, accountID, tunnelID string, r PrivateRoute) (PrivateRoute, error) {
	if r.Hostname != "" {
		options := []option.RequestOption{session.Once()}
		if r.Exact {
			options = append(options, matching(true))
		}
		made, err := c.networks.hostnames.New(ctx, zero_trust.NetworkHostnameRouteNewParams{AccountID: sdk.String(accountID), TunnelID: sdk.String(tunnelID), Hostname: sdk.String(r.Hostname), Comment: sdk.String(r.Comment)}, options...)
		if err != nil {
			return PrivateRoute{}, err
		}
		return hostnameRoute(made), nil
	}
	params := zero_trust.NetworkRouteNewParams{AccountID: sdk.String(accountID), TunnelID: sdk.String(tunnelID), Network: sdk.String(r.Network), Comment: sdk.String(r.Comment)}
	if r.VirtualNetworkID != "" {
		params.VirtualNetworkID = sdk.String(r.VirtualNetworkID)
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
		params := zero_trust.NetworkHostnameRouteEditParams{AccountID: sdk.String(accountID)}
		if next.Hostname != old.Hostname {
			params.Hostname = sdk.String(next.Hostname)
		}
		if next.Comment != old.Comment {
			params.Comment = sdk.String(next.Comment)
		}
		options := []option.RequestOption{session.Once()}
		if next.Exact != old.Exact {
			options = append(options, matching(next.Exact))
		}
		_, err := c.networks.hostnames.Edit(ctx, old.ID, params, options...)
		return err
	}
	params := zero_trust.NetworkRouteEditParams{AccountID: sdk.String(accountID)}
	if next.Network != old.Network {
		params.Network = sdk.String(next.Network)
	}
	if next.VirtualNetworkID != old.VirtualNetworkID {
		params.VirtualNetworkID = sdk.String(next.VirtualNetworkID)
	}
	if next.Comment != old.Comment {
		params.Comment = sdk.String(next.Comment)
	}
	_, err := c.networks.routes.Edit(ctx, old.ID, params, session.Once())
	return err
}

// DeletePrivateRoute ends the route r.
func (c *Client) DeletePrivateRoute(ctx context.Context, accountID string, r PrivateRoute) error {
	var err error
	if r.Hostname != "" {
		_, err = c.networks.hostnames.Delete(ctx, r.ID, zero_trust.NetworkHostnameRouteDeleteParams{AccountID: sdk.String(accountID)})
	} else {
		_, err = c.networks.routes.Delete(ctx, r.ID, zero_trust.NetworkRouteDeleteParams{AccountID: sdk.String(accountID)})
	}
	return session.Gone(err)
}

func virtualNetworkOf(n *zero_trust.VirtualNetwork) VirtualNetwork {
	return VirtualNetwork{ID: n.ID, Name: n.Name, Comment: n.Comment, Default: n.IsDefaultNetwork, Created: n.CreatedAt}
}

type virtualNetworkJSON struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Comment          string    `json:"comment"`
	IsDefaultNetwork bool      `json:"is_default_network"`
	CreatedAt        time.Time `json:"created_at"`
}

func (n *virtualNetworkJSON) virtualNetwork() VirtualNetwork {
	return VirtualNetwork{ID: n.ID, Name: n.Name, Comment: n.Comment, Default: n.IsDefaultNetwork, Created: n.CreatedAt}
}

// VirtualNetworks returns the account's virtual networks, the default one first and the others by name.
func (c *Client) VirtualNetworks(ctx context.Context, accountID string) ([]VirtualNetwork, error) {
	var list []VirtualNetwork
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []virtualNetworkJSON `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		params := zero_trust.NetworkVirtualNetworkListParams{AccountID: sdk.String(accountID), IsDeleted: sdk.Bool(false), Page: sdk.Int(int64(pageNum)), PerPage: sdk.Int(int64(1000))}
		var resp *http.Response
		if _, err := c.networks.virtual.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 {
			capHint := len(page.Result)
			if page.Info.TotalCount > capHint {
				capHint = min(page.Info.TotalCount, 100000)
			}
			list = make([]VirtualNetwork, len(page.Result), capHint)
			for i := range page.Result {
				list[i] = page.Result[i].virtualNetwork()
			}
			if page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages {
				break
			}
			continue
		}
		if seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for i := range list {
				if list[i].ID != "" {
					seen[list[i].ID] = struct{}{}
				}
			}
		}
		added := 0
		for i := range page.Result {
			n := page.Result[i].virtualNetwork()
			if n.ID != "" {
				if _, dup := seen[n.ID]; dup {
					continue
				}
				seen[n.ID] = struct{}{}
			}
			list = append(list, n)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []VirtualNetwork{}
	}
	slices.SortStableFunc(list, func(a, b VirtualNetwork) int {
		switch {
		case a.Default == b.Default:
			return input.CompareFold(a.Name, b.Name)
		case a.Default:
			return -1
		}
		return 1
	})
	return list, nil
}

// AddVirtualNetwork makes the virtual network n, which takes the place of the default one when n is Default.
func (c *Client) AddVirtualNetwork(ctx context.Context, accountID string, n VirtualNetwork) (VirtualNetwork, error) {
	made, err := c.networks.virtual.New(ctx, zero_trust.NetworkVirtualNetworkNewParams{AccountID: sdk.String(accountID), Name: sdk.String(n.Name), Comment: sdk.String(n.Comment), IsDefaultNetwork: sdk.Bool(n.Default)}, session.Once())
	if err != nil {
		return VirtualNetwork{}, err
	}
	return virtualNetworkOf(made), nil
}

// ChangeVirtualNetwork makes the virtual network old what next says, sending only what differs. The default one stays so until another is made the default.
func (c *Client) ChangeVirtualNetwork(ctx context.Context, accountID string, old, next VirtualNetwork) error {
	params := zero_trust.NetworkVirtualNetworkEditParams{AccountID: sdk.String(accountID)}
	if next.Name != old.Name {
		params.Name = sdk.String(next.Name)
	}
	if next.Comment != old.Comment {
		params.Comment = sdk.String(next.Comment)
	}
	if next.Default != old.Default {
		params.IsDefaultNetwork = sdk.Bool(next.Default)
	}
	_, err := c.networks.virtual.Edit(ctx, old.ID, params, session.Once())
	return err
}

// DeleteVirtualNetwork removes the virtual network id. Cloudflare refuses while routes are in it.
func (c *Client) DeleteVirtualNetwork(ctx context.Context, accountID, id string) error {
	_, err := c.networks.virtual.Delete(ctx, id, zero_trust.NetworkVirtualNetworkDeleteParams{AccountID: sdk.String(accountID)})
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
