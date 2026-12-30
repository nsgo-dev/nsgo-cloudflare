package devices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"unicode"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/keep"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/order"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Setting is a setting of a profile that Profile has no field for, with its value as JSON unless it is a string.
type Setting = keep.Setting

// The modes of the client.
const (
	TrafficAndDNS = "warp"
	DNSOnly       = "1dot1"
	TrafficOnly   = "warp_tunnel_only"
	PostureOnly   = "posture_only"
	Proxy         = "proxy"
)

// The protocols of the client's tunnel.
const (
	MASQUE    = "masque"
	WireGuard = "wireguard"
)

// Profile sets the client up for some devices, or for those no other profile matches.
type Profile struct {
	// ID is empty for the default profile.
	ID string
	// Default is the profile of the devices no other one matches. It has no name, no match and no place.
	Default           bool
	Name, Description string
	// Match is the expression that chooses devices.
	Match   string
	Enabled bool
	// Precedence is the profile's place: a device takes the first enabled one that matches it, the lowest number first.
	Precedence int64
	Mode       string
	Protocol   string
	// Locked keeps the user from disconnecting, SwitchMode lets them choose between DNS only and all traffic, and Leave lets them leave the organization.
	Locked, SwitchMode, Leave bool
	// Updates tells the user of new versions.
	Updates bool
	// MicrosoftIPs keeps Microsoft 365 out of the tunnel.
	MicrosoftIPs bool
	SupportURL   string

	fields keep.Object
}

// ErrChanged is the failure of a change to something that was changed elsewhere since it was read.
var ErrChanged = errors.New("devices: it was changed elsewhere in the meantime")

// shownProfile are the fields Profile holds, and those that are Cloudflare's own, deprecated, or read from places of their own.
var shownProfile = []string{"policy_id", "default", "name", "description", "match", "enabled", "precedence", "service_mode_v2", "tunnel_protocol", "switch_locked", "allow_mode_switch", "allowed_to_leave", "allow_updates", "exclude_office_ips", "support_url",
	"gateway_unique_id", "include", "exclude", "fallback_domains", "target_tests", "always_include", "always_exclude"}

// Settings are the settings Profile has no field for. A change leaves them as they are.
func (p Profile) Settings() []Setting {
	list := p.fields.Settings("", shownProfile...)
	if port := (p.fields.Object("service_mode_v2").Settings("service_mode_v2.", "mode")); p.Mode == Proxy {
		list = append(list, port...)
	}
	return list
}

func profileOf(f keep.Object) Profile {
	p := Profile{fields: f, ID: f.Text("policy_id"), Default: f.Flag("default"), Name: f.Text("name"), Description: f.Text("description"), Match: f.Text("match"), Enabled: f.Flag("enabled"), Mode: f.Object("service_mode_v2").Text("mode"), Protocol: f.Text("tunnel_protocol"),
		Locked: f.Flag("switch_locked"), SwitchMode: f.Flag("allow_mode_switch"), Leave: f.Flag("allowed_to_leave"), Updates: f.Flag("allow_updates"), MicrosoftIPs: f.Flag("exclude_office_ips"), SupportURL: f.Text("support_url")}
	f.Get("precedence", &p.Precedence)
	if p.Default {
		p.ID = ""
	}
	return p
}

// values are the profile's fields by Cloudflare's names. The mode stands for service_mode_v2, whose port no field here holds.
func (p Profile) values() map[string]any {
	v := map[string]any{"description": p.Description, "mode": p.Mode, "tunnel_protocol": p.Protocol, "switch_locked": p.Locked, "allow_mode_switch": p.SwitchMode, "allowed_to_leave": p.Leave, "allow_updates": p.Updates, "exclude_office_ips": p.MicrosoftIPs, "support_url": p.SupportURL}
	if !p.Default {
		v["name"], v["match"], v["enabled"], v["precedence"] = p.Name, p.Match, p.Enabled, p.Precedence
	}
	return v
}

// changes are the values of next that differ from old, as a request has them.
func changes(old, next map[string]any) map[string]any {
	body := map[string]any{}
	for name, v := range next {
		if v == old[name] {
			continue
		}
		if name == "mode" {
			body["service_mode_v2"] = map[string]any{"mode": v}
			continue
		}
		body[name] = v
	}
	return body
}

// Profiles returns the account's profiles in the order a device tries them, the default one last.
func (c *Client) Profiles(ctx context.Context, accountID string) ([]Profile, error) {
	var page struct {
		sdk.Status
		Result []keep.Object `json:"result"`
	}
	var resp *http.Response
	if _, err := c.profiles.List(ctx, zero_trust.DevicePolicyCustomListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	usual, err := c.Profile(ctx, accountID, "")
	if err != nil {
		return nil, err
	}
	list := make([]Profile, 0, len(page.Result)+1)
	for _, f := range page.Result {
		if p := profileOf(f); !p.Default {
			list = append(list, p)
		}
	}
	return append(inOrder(list), usual), nil
}

// inOrder sorts profiles by their places, the default one last.
func inOrder(list []Profile) []Profile {
	slices.SortStableFunc(list, func(a, b Profile) int {
		switch {
		case a.Default != b.Default && a.Default:
			return 1
		case a.Default != b.Default:
			return -1
		}
		return int(a.Precedence - b.Precedence)
	})
	return list
}

// Profile returns the profile id, or the default one when that is empty.
func (c *Client) Profile(ctx context.Context, accountID, id string) (Profile, error) {
	var f keep.Object
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, policy(id)...), nil, nil, &f); err != nil {
		return Profile{}, err
	}
	return read(f, id), nil
}

// read is the profile of an answer about id, which Cloudflare need not call the default one in so many words.
func read(f keep.Object, id string) Profile {
	if f == nil {
		f = keep.Object{}
	}
	p := profileOf(f)
	if id == "" {
		p.Default = true
	}
	if p.Default {
		p.ID = ""
	}
	return p
}

func policy(id string, more ...string) []string {
	parts := []string{"policy"}
	if id != "" {
		parts = append(parts, id)
	}
	return append(parts, more...)
}

// room is what AddProfile leaves free after the last profile, for those that are moved.
const room = 100

// AddProfile makes a profile that devices try after all the others but the default one.
func (c *Client) AddProfile(ctx context.Context, accountID string, p Profile) (Profile, error) {
	list, err := c.Profiles(ctx, accountID)
	if err != nil {
		return Profile{}, err
	}
	p.Default, p.Precedence = false, room
	for _, o := range list {
		if !o.Default {
			p.Precedence = max(p.Precedence, o.Precedence+room)
		}
	}
	body := changes(map[string]any{"description": "", "support_url": "", "mode": "", "tunnel_protocol": ""}, p.values())
	var f keep.Object
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "policy"), nil, body, &f); err != nil {
		return Profile{}, err
	}
	return profileOf(f), nil
}

// UpdateProfile saves what differs between old, as it was read, and next. It returns ErrChanged when one of those settings is neither any more.
func (c *Client) UpdateProfile(ctx context.Context, accountID string, old, next Profile) (Profile, error) {
	id := old.ID
	now, err := c.Profile(ctx, accountID, id)
	if err != nil {
		return Profile{}, err
	}
	was, is, to := old.values(), now.values(), next.values()
	for name := range to {
		if to[name] != was[name] && is[name] != was[name] && is[name] != to[name] {
			return Profile{}, ErrChanged
		}
		if to[name] == was[name] {
			to[name] = is[name]
		}
	}
	body := changes(is, to)
	if len(body) == 0 {
		return now, nil
	}
	var f keep.Object
	if err := c.session.JSON(ctx, http.MethodPatch, path(accountID, policy(id)...), nil, body, &f); err != nil {
		return Profile{}, err
	}
	return read(f, id), nil
}

// MoveProfile puts the profile id before the one called before, or last of all but the default one when that is empty, and returns the profiles as they then are. Where no number is free between two neighbours, those after the place move up first, one by one.
func (c *Client) MoveProfile(ctx context.Context, accountID, id, before string) ([]Profile, error) {
	list, err := c.Profiles(ctx, accountID)
	if err != nil {
		return nil, err
	}
	var places []order.Item
	for _, p := range list {
		if !p.Default {
			places = append(places, order.Item{ID: p.ID, At: p.Precedence})
		}
	}
	steps, err := order.Moves(places, nil, id, before, room)
	if err != nil {
		return nil, fmt.Errorf("devices: %w", err)
	}
	for _, s := range steps {
		i := slices.IndexFunc(list, func(p Profile) bool { return p.ID == s.ID && !p.Default })
		next := list[i]
		next.Precedence = s.At
		if list[i], err = c.UpdateProfile(ctx, accountID, list[i], next); err != nil {
			return nil, err
		}
	}
	return inOrder(list), nil
}

// DeleteProfile removes the profile id with its split tunnels and local domains. Its devices take the next profile that matches them.
func (c *Client) DeleteProfile(ctx context.Context, accountID, id string) error {
	if id == "" {
		return errors.New("devices: the default profile cannot be deleted")
	}
	_, err := c.profiles.Delete(ctx, id, zero_trust.DevicePolicyCustomDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Route is a destination of a profile's split tunnels: an address or a network, or else a host.
type Route struct {
	Address, Host string
	Description   string

	fields keep.Object
}

// Destination is the route's address, network or host.
func (r Route) Destination() string {
	if r.Address != "" {
		return r.Address
	}
	return r.Host
}

// Split is what of a device's traffic takes the tunnel.
type Split struct {
	// Only has just the Routes take the tunnel. Otherwise everything but them does.
	Only   bool
	Routes []Route
}

func direction(only bool) string {
	if only {
		return "include"
	}
	return "exclude"
}

// Split returns the split tunnels of the profile id, the default one's when it is empty.
func (c *Client) Split(ctx context.Context, accountID, id string) (Split, error) {
	for _, only := range []bool{true, false} {
		var list []keep.Object
		if err := c.session.JSON(ctx, http.MethodGet, path(accountID, policy(id, direction(only))...), nil, nil, &list); err != nil {
			return Split{}, err
		}
		// A profile has one of the two lists.
		if len(list) > 0 || !only {
			return Split{Only: only, Routes: routesOf(list)}, nil
		}
	}
	return Split{}, nil
}

func routesOf(list []keep.Object) []Route {
	routes := make([]Route, len(list))
	for i, f := range list {
		routes[i] = Route{fields: f, Address: f.Text("address"), Host: f.Text("host"), Description: f.Text("description")}
	}
	return routes
}

func (r Route) body() keep.Object {
	f := r.fields.Writable()
	f.SetOrDrop("address", r.Address)
	f.SetOrDrop("host", r.Host)
	f.SetOrDrop("description", r.Description)
	return f
}

// SetSplit puts next in the place of old, the split tunnels of the profile id as they were read. It returns ErrChanged when they are others by now.
func (c *Client) SetSplit(ctx context.Context, accountID, id string, old, next Split) (Split, error) {
	now, err := c.Split(ctx, accountID, id)
	if err != nil {
		return Split{}, err
	}
	if now.same(next) {
		// Saved before, by a request whose answer was lost.
		return now, nil
	}
	if !now.same(old) {
		return Split{}, ErrChanged
	}
	return c.putSplit(ctx, accountID, id, next)
}

// same reports whether s and o have the same traffic take the tunnel, for the same reasons. The order of routes means nothing.
func (s Split) same(o Split) bool {
	words := func(s Split) []string {
		list := make([]string, len(s.Routes))
		for i, r := range s.Routes {
			list[i] = r.Destination() + "\n" + r.Description
		}
		slices.Sort(list)
		return list
	}
	// An empty list says nothing of its direction.
	return slices.Equal(words(s), words(o)) && (s.Only == o.Only || len(s.Routes) == 0)
}

func (c *Client) putSplit(ctx context.Context, accountID, id string, s Split) (Split, error) {
	body := make([]keep.Object, len(s.Routes))
	for i, r := range s.Routes {
		body[i] = r.body()
	}
	var list []keep.Object
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, policy(id, direction(s.Only))...), nil, body, &list); err != nil {
		return Split{}, err
	}
	if list == nil {
		list = body
	}
	return Split{Only: s.Only, Routes: routesOf(list)}, nil
}

// AddRoutes adds to the split tunnels of the profile id, which were seen with only: an account that has turned them round since gets ErrChanged. A route that is there already takes the description of the new one.
func (c *Client) AddRoutes(ctx context.Context, accountID, id string, only bool, routes ...Route) (Split, error) {
	return c.changeSplit(ctx, accountID, id, only, func(list []Route) []Route {
		for _, r := range routes {
			i := slices.IndexFunc(list, func(o Route) bool { return o.Destination() == r.Destination() })
			switch {
			case i < 0:
				list = append(list, r)
			case r.Description != "":
				list[i].Description = r.Description
			}
		}
		return list
	})
}

// RemoveRoutes takes destinations out of the split tunnels of the profile id, which were seen with only.
func (c *Client) RemoveRoutes(ctx context.Context, accountID, id string, only bool, destinations ...string) (Split, error) {
	return c.changeSplit(ctx, accountID, id, only, func(list []Route) []Route {
		return slices.DeleteFunc(list, func(r Route) bool { return slices.Contains(destinations, r.Destination()) })
	})
}

// changeSplit reads the routes again before it writes them, since Cloudflare only takes them all at once.
func (c *Client) changeSplit(ctx context.Context, accountID, id string, only bool, change func([]Route) []Route) (Split, error) {
	s, err := c.Split(ctx, accountID, id)
	if err != nil {
		return Split{}, err
	}
	// An empty list says nothing of its direction.
	if s.Only != only && len(s.Routes) > 0 {
		return Split{}, ErrChanged
	}
	return c.putSplit(ctx, accountID, id, Split{Only: only, Routes: change(s.Routes)})
}

// Local is a domain whose names a device asks other DNS servers for than Gateway, along with every name under it.
type Local struct {
	Suffix      string
	Description string
	// Servers are the DNS servers to ask. Without any the device asks its own.
	Servers []string

	fields keep.Object
}

func localsOf(list []keep.Object) []Local {
	locals := make([]Local, len(list))
	for i, f := range list {
		locals[i] = Local{fields: f, Suffix: f.Text("suffix"), Description: f.Text("description")}
		f.Get("dns_server", &locals[i].Servers)
	}
	return locals
}

func (l Local) body() keep.Object {
	f := l.fields.Writable()
	f.Set("suffix", l.Suffix)
	f.SetOrDrop("description", l.Description)
	delete(f, "dns_server")
	if len(l.Servers) > 0 {
		f["dns_server"], _ = json.Marshal(l.Servers)
	}
	return f
}

// Locals returns the local domains of the profile id, the default one's when it is empty. Cloudflare calls them fallback domains.
func (c *Client) Locals(ctx context.Context, accountID, id string) ([]Local, error) {
	var list []keep.Object
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, policy(id, "fallback_domains")...), nil, nil, &list); err != nil {
		return nil, err
	}
	return localsOf(list), nil
}

// SaveLocal puts next in the place of old among the local domains of the profile id, or adds it when old has no suffix. It returns ErrChanged when old is no longer there as it was, or next would be there twice.
func (c *Client) SaveLocal(ctx context.Context, accountID, id string, old, next Local) ([]Local, error) {
	return c.changeLocals(ctx, accountID, id, func(list []Local) ([]Local, error) {
		if next.Suffix != old.Suffix && slices.ContainsFunc(list, func(o Local) bool { return o.Suffix == next.Suffix }) {
			return nil, ErrChanged
		}
		if old.Suffix == "" {
			return append(list, next), nil
		}
		i := slices.IndexFunc(list, func(o Local) bool { return o.Suffix == old.Suffix })
		if i < 0 || list[i].Description != old.Description || !slices.Equal(list[i].Servers, old.Servers) {
			return nil, ErrChanged
		}
		list[i].Suffix, list[i].Description, list[i].Servers = next.Suffix, next.Description, next.Servers
		return list, nil
	})
}

// RemoveLocals takes domains out of the local domains of the profile id.
func (c *Client) RemoveLocals(ctx context.Context, accountID, id string, suffixes ...string) ([]Local, error) {
	return c.changeLocals(ctx, accountID, id, func(list []Local) ([]Local, error) {
		return slices.DeleteFunc(list, func(o Local) bool { return slices.Contains(suffixes, o.Suffix) }), nil
	})
}

// changeLocals reads the domains again before it writes them, since Cloudflare only takes them all at once.
func (c *Client) changeLocals(ctx context.Context, accountID, id string, change func([]Local) ([]Local, error)) ([]Local, error) {
	list, err := c.Locals(ctx, accountID, id)
	if err != nil {
		return nil, err
	}
	if list, err = change(list); err != nil {
		return nil, err
	}
	body := make([]keep.Object, len(list))
	for i, l := range list {
		body[i] = l.body()
	}
	var now []keep.Object
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, policy(id, "fallback_domains")...), nil, body, &now); err != nil {
		return nil, err
	}
	if now == nil {
		now = body
	}
	return localsOf(now), nil
}

// ParseRoutes reads destinations as people paste them, one on each line, with a description after a comma or a tab where there is one. Those said twice are in the result once, and one that is neither an address, a network nor a host is returned as bad.
func ParseRoutes(text string) (routes []Route, bad string) {
	seen := map[string]bool{}
	for line := range strings.Lines(text) {
		value, description := strings.TrimSpace(line), ""
		if i := strings.IndexAny(value, ",，\t"); i >= 0 {
			value, description = strings.TrimSpace(value[:i]), strings.TrimSpace(strings.TrimLeft(value[i:], ",，\t"))
		}
		if value == "" && description == "" {
			continue
		}
		r := Route{Description: description}
		narrow := input.Narrow(value)
		if network, err := netip.ParsePrefix(narrow); err == nil {
			r.Address = network.Masked().String()
		} else if address, err := netip.ParseAddr(narrow); err == nil && address.Zone() == "" {
			r.Address = address.String()
		} else if r.Host = input.Host(value); !input.IsDomain(strings.TrimPrefix(r.Host, "*.")) {
			return nil, strings.TrimSpace(line)
		}
		if !seen[r.Destination()] {
			seen[r.Destination()] = true
			routes = append(routes, r)
		}
	}
	return routes, ""
}

// ParseSuffix is a domain as Cloudflare keeps a local one, and whether it is one. It may be a single word such as "corp".
func ParseSuffix(text string) (string, bool) {
	s := strings.TrimPrefix(strings.TrimPrefix(input.Host(text), "*"), ".")
	return s, input.IsDomain("x." + s)
}

// ParseServers reads the addresses of DNS servers, with spaces or commas between them, and returns one that is none as bad.
func ParseServers(text string) (servers []string, bad string) {
	for _, s := range strings.FieldsFunc(input.Narrow(text), func(r rune) bool { return r == ',' || r == '，' || r == '、' || r == ';' || unicode.IsSpace(r) }) {
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, s
		}
		if s = a.String(); !slices.Contains(servers, s) {
			servers = append(servers, s)
		}
	}
	return servers, ""
}
