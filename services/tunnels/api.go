// Package tunnels shows and changes an account's Cloudflare Tunnels, which connect servers to Cloudflare through cloudflared: Client for a program's own use, View for an app's screen.
package tunnels

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/shared"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"
	"github.com/cloudflare/cloudflare-go/v7/zones"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/socket"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Status is whether a tunnel carries traffic.
type Status string

const (
	// Inactive is a tunnel no connector ever ran.
	Inactive Status = "inactive"
	// Healthy is a tunnel with all of its connections, Degraded one with some of them down, Down one with none left.
	Healthy  Status = "healthy"
	Degraded Status = "degraded"
	Down     Status = "down"
)

// Connected reports whether a tunnel of this status has connectors now.
func (s Status) Connected() bool { return s == Healthy || s == Degraded }

// Tunnel is a Cloudflare Tunnel.
type Tunnel struct {
	ID     string
	Name   string
	Status Status
	// Remote is whether Cloudflare keeps the tunnel's configuration. A tunnel without it reads a file beside its connector, and has no public hostnames here.
	Remote  bool
	Created time.Time
	// Connectors is how many connectors List's answer names. Cloudflare is ending that part of the answer, so a connected tunnel may say 0: Client.Connectors has them.
	Connectors int
}

// Connector is a running cloudflared.
type Connector struct {
	ID      string
	Version string
	// Arch is its system, such as "linux_amd64".
	Arch        string
	Started     time.Time
	Connections []Connection
}

// Connection is one of the connections, usually four, a connector keeps to Cloudflare.
type Connection struct {
	ID string
	// DataCenter is Cloudflare's end, such as "fra08".
	DataCenter string
	// OriginIP is the public address the connector connects from.
	OriginIP string
	Opened   time.Time
}

// Zone is a domain of the account, where a hostname can get its DNS record.
type Zone struct {
	ID, Name string
}

// NotFound is the service that answers visitors with a plain 404, the usual catch-all.
const NotFound = "http_status:404"

// Host sends a public hostname to a service the connector reaches.
type Host struct {
	// Hostname may start with "*." for a level of subdomains; empty takes every hostname.
	Hostname string
	// Path is a regular expression the request's path must match, empty for all.
	Path string
	// Service is where requests go, such as "http://localhost:8080", "ssh://localhost:22" or "http_status:404".
	Service string
	// Origin is how the connector speaks to Service. What a new Host leaves empty is up to the whole configuration.
	Origin Origin
	// fields are the rule as Cloudflare keeps it, with what Host does not show.
	fields map[string]json.RawMessage
}

// Origin is how a connector speaks to a service over HTTP and TLS: what holds for a host, by its own settings or those of the whole configuration.
type Origin struct {
	// NoTLSVerify takes any certificate of an HTTPS service, such as one it signed itself.
	NoTLSVerify bool `json:"noTLSVerify"`
	// HostHeader is the Host header of the requests to the service, the public hostname when empty.
	HostHeader string `json:"httpHostHeader"`
	// ServerName is the name the certificate of an HTTPS service must have, the one in Service's address when empty.
	ServerName string `json:"originServerName"`
}

// merged is o as it is now with what was changed from was to next, so that what was changed elsewhere meanwhile stays.
func (o Origin) merged(was, next Origin) Origin {
	if next.NoTLSVerify != was.NoTLSVerify {
		o.NoTLSVerify = next.NoTLSVerify
	}
	if next.HostHeader != was.HostHeader {
		o.HostHeader = next.HostHeader
	}
	if next.ServerName != was.ServerName {
		o.ServerName = next.ServerName
	}
	return o
}

// originOf reads an originRequest over defaults, which hold for what it does not have.
func originOf(settings json.RawMessage, defaults Origin) Origin {
	_ = segjson.Unmarshal(settings, &defaults)
	return defaults
}

// Setting is one of a Host's origin settings, as Cloudflare names it, with its value in JSON.
type Setting struct {
	Name, Value string
}

// Settings returns all of the host's own origin settings as they were read, such as connectTimeout, by name. Changing a Host's fields keeps those that Origin does not have.
func (h Host) Settings() []Setting {
	var origin map[string]json.RawMessage
	if segjson.Unmarshal(h.fields["originRequest"], &origin) != nil {
		return nil
	}
	var list []Setting
	for _, name := range slices.Sorted(maps.Keys(origin)) {
		list = append(list, Setting{Name: name, Value: string(origin[name])})
	}
	return list
}

func hostOf(fields map[string]json.RawMessage, defaults Origin) Host {
	h := Host{Origin: originOf(fields["originRequest"], defaults), fields: fields}
	_ = segjson.Unmarshal(fields["hostname"], &h.Hostname)
	_ = segjson.Unmarshal(fields["path"], &h.Path)
	_ = segjson.Unmarshal(fields["service"], &h.Service)
	return h
}

// catchesAll reports whether h takes every request, which only the last rule may.
func (h Host) catchesAll() bool { return (h.Hostname == "" || h.Hostname == "*") && h.Path == "" }

// rule is h as Cloudflare takes it, in a configuration with these defaults.
func (h Host) rule(defaults Origin) map[string]json.RawMessage {
	fields := maps.Clone(h.fields)
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	set := func(name, value string) {
		if value == "" {
			delete(fields, name)
			return
		}
		fields[name], _ = segjson.Marshal(value)
	}
	set("hostname", h.Hostname)
	set("path", h.Path)
	set("service", h.Service)
	if h.fields == nil {
		defaults = Origin{}
	}
	if was := originOf(h.fields["originRequest"], defaults); was != h.Origin {
		var origin map[string]json.RawMessage
		if _ = segjson.Unmarshal(fields["originRequest"], &origin); origin == nil {
			origin = map[string]json.RawMessage{}
		}
		// What is off or empty now is said too: left out, the configuration's own would hold.
		if h.Origin.NoTLSVerify != was.NoTLSVerify {
			origin["noTLSVerify"], _ = segjson.Marshal(h.Origin.NoTLSVerify)
		}
		if h.Origin.HostHeader != was.HostHeader {
			origin["httpHostHeader"], _ = segjson.Marshal(h.Origin.HostHeader)
		}
		if h.Origin.ServerName != was.ServerName {
			origin["originServerName"], _ = segjson.Marshal(h.Origin.ServerName)
		}
		fields["originRequest"], _ = segjson.Marshal(origin)
	}
	return fields
}

// Config is the configuration Cloudflare keeps for a tunnel. A request goes to the first of Hosts it matches, and to CatchAll's service when it matches none.
type Config struct {
	Version  int
	Hosts    []Host
	CatchAll string
	// fields are the configuration but its rules, last the catch-all rule, as Cloudflare keeps them.
	fields map[string]json.RawMessage
	last   map[string]json.RawMessage
}

// Index returns where h stands in c.Hosts, comparing what Host shows, or -1.
func (c Config) Index(h Host) int {
	return slices.IndexFunc(c.Hosts, func(o Host) bool {
		return o.Hostname == h.Hostname && o.Path == h.Path && o.Service == h.Service
	})
}

// blank is a host yet to be filled in that knows the settings of the whole configuration, so what differs from them is saved even when it is off or empty.
func (c Config) blank() Host {
	return hostOf(map[string]json.RawMessage{}, originOf(c.fields["originRequest"], Origin{}))
}

// named is how many of c's hosts have hostname, each for a path of its own.
func (c Config) named(hostname string) (n int) {
	for _, h := range c.Hosts {
		if strings.EqualFold(h.Hostname, hostname) {
			n++
		}
	}
	return n
}

func configOf(version int, fields map[string]json.RawMessage) Config {
	c := Config{Version: version, CatchAll: NotFound, fields: fields}
	defaults := originOf(fields["originRequest"], Origin{})
	var rules []map[string]json.RawMessage
	_ = segjson.Unmarshal(fields["ingress"], &rules)
	for i, r := range rules {
		h := hostOf(r, defaults)
		if i == len(rules)-1 && h.catchesAll() {
			c.CatchAll, c.last = h.Service, r
			break
		}
		c.Hosts = append(c.Hosts, h)
	}
	return c
}

func (c Config) body() map[string]any {
	fields := maps.Clone(c.fields)
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	defaults := originOf(fields["originRequest"], Origin{})
	rules := make([]map[string]json.RawMessage, 0, len(c.Hosts)+1)
	for _, h := range c.Hosts {
		rules = append(rules, h.rule(defaults))
	}
	last := hostOf(c.last, Origin{})
	last.Service = cmp.Or(c.CatchAll, NotFound)
	rules = append(rules, last.rule(Origin{}))
	fields["ingress"], _ = segjson.Marshal(rules)
	return map[string]any{"config": fields}
}

// Client reads and changes the tunnels of accounts.
type Client struct {
	// Dial opens the socket Logs reads. NewClient's connects with the session's HTTP client; a test puts a fake here.
	Dial Dialer

	upkeep  socket.Upkeep
	session *session.Session
	tunnels *zero_trust.TunnelCloudflaredService
	zones   *zones.ZoneService
	records *cfdns.RecordService
	// networks has the private routes and the virtual networks they are in.
	networks networks
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{Dial: socket.Dialer(s.HTTPClient()), upkeep: socket.Usual, session: s, tunnels: zero_trust.NewTunnelCloudflaredService(s.Options()...), zones: zones.NewZoneService(s.Options()...), records: cfdns.NewRecordService(s.Options()...), networks: newNetworks(s)}
}

type tunnelJSON struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Status      Status    `json:"status"`
	ConfigSrc   string    `json:"config_src"`
	CreatedAt   time.Time `json:"created_at"`
	Connections []struct {
		ClientID string `json:"client_id"`
	} `json:"connections"`
}

func (t *tunnelJSON) tunnel() Tunnel {
	var connectors int
	n := len(t.Connections)
	if n <= 16 {
		for i := range n {
			id := t.Connections[i].ClientID
			dup := false
			for j := range i {
				if t.Connections[j].ClientID == id {
					dup = true
					break
				}
			}
			if !dup {
				connectors++
			}
		}
	} else {
		seen := make(map[string]struct{}, n)
		for i := range t.Connections {
			seen[t.Connections[i].ClientID] = struct{}{}
		}
		connectors = len(seen)
	}
	return Tunnel{ID: t.ID, Name: t.Name, Status: t.Status, Remote: t.ConfigSrc == string(shared.CloudflareTunnelConfigSrcCloudflare), Created: t.CreatedAt, Connectors: connectors}
}

func tunnelOf(t *shared.CloudflareTunnel) Tunnel {
	connectors := map[string]bool{}
	for _, c := range t.Connections {
		connectors[c.ClientID] = true
	}
	return Tunnel{ID: t.ID, Name: t.Name, Status: Status(t.Status), Remote: t.ConfigSrc == shared.CloudflareTunnelConfigSrcCloudflare, Created: t.CreatedAt, Connectors: len(connectors)}
}

// List returns the account's tunnels by name, without the deleted ones.
func (c *Client) List(ctx context.Context, accountID string) ([]Tunnel, error) {
	var list []Tunnel
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []tunnelJSON `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		params := zero_trust.TunnelCloudflaredListParams{AccountID: sdk.String(accountID), IsDeleted: sdk.Bool(false), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(100.0)}
		var resp *http.Response
		if _, err := c.tunnels.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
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
			list = make([]Tunnel, len(page.Result), capHint)
			for i := range page.Result {
				list[i] = page.Result[i].tunnel()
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
			t := page.Result[i].tunnel()
			if t.ID != "" {
				if _, dup := seen[t.ID]; dup {
					continue
				}
				seen[t.ID] = struct{}{}
			}
			list = append(list, t)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Tunnel{}
	}
	slices.SortStableFunc(list, func(a, b Tunnel) int { return input.CompareFold(a.Name, b.Name) })
	return list, nil
}

// Get returns the tunnel id.
func (c *Client) Get(ctx context.Context, accountID, id string) (Tunnel, error) {
	t, err := c.tunnels.Get(ctx, id, zero_trust.TunnelCloudflaredGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Tunnel{}, err
	}
	return tunnelOf(t), nil
}

// Create adds a tunnel whose configuration Cloudflare keeps. It carries nothing until a connector runs with its Token.
func (c *Client) Create(ctx context.Context, accountID, name string) (Tunnel, error) {
	params := zero_trust.TunnelCloudflaredNewParams{AccountID: sdk.String(accountID), Name: sdk.String(name)}
	params.ConfigSrc.Value, params.ConfigSrc.Present = zero_trust.TunnelCloudflaredNewParamsConfigSrcCloudflare, true
	t, err := c.tunnels.New(ctx, params, session.Once())
	if err != nil {
		return Tunnel{}, err
	}
	return tunnelOf(t), nil
}

// Rename changes the tunnel's name, which only people read.
func (c *Client) Rename(ctx context.Context, accountID, id, name string) error {
	_, err := c.tunnels.Edit(ctx, id, zero_trust.TunnelCloudflaredEditParams{AccountID: sdk.String(accountID), Name: sdk.String(name)}, session.Once())
	return err
}

// Token returns the secret a connector of the tunnel runs with. Whoever has it can run the tunnel.
func (c *Client) Token(ctx context.Context, accountID, id string) (string, error) {
	token, err := c.tunnels.Token.Get(ctx, id, zero_trust.TunnelCloudflaredTokenGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return "", err
	}
	if token == nil || *token == "" {
		return "", errors.New("Cloudflare returned no token")
	}
	return *token, nil
}

// RotateToken replaces the tunnel's token, which Token then returns. Connectors running with the old token stay connected until they stop or Disconnect ends them, and cannot connect again.
func (c *Client) RotateToken(ctx context.Context, accountID, id string) error {
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	_, err := c.tunnels.Edit(ctx, id, zero_trust.TunnelCloudflaredEditParams{AccountID: sdk.String(accountID), TunnelSecret: sdk.String(base64.StdEncoding.EncodeToString(secret))})
	return err
}

// Disconnect ends every connection of the tunnel. A connector whose token still holds connects again by itself.
func (c *Client) Disconnect(ctx context.Context, accountID, id string) error {
	_, err := c.tunnels.Connections.Delete(ctx, id, zero_trust.TunnelCloudflaredConnectionDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Delete removes the tunnel. Cloudflare refuses while it has connections, which Disconnect ends.
func (c *Client) Delete(ctx context.Context, accountID, id string) error {
	_, err := c.tunnels.Delete(ctx, id, zero_trust.TunnelCloudflaredDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Connectors returns the connectors running the tunnel now, the oldest first.
func (c *Client) Connectors(ctx context.Context, accountID, id string) ([]Connector, error) {
	var page struct {
		sdk.Status
		Result []struct {
			ID      string    `json:"id"`
			Version string    `json:"version"`
			Arch    string    `json:"arch"`
			RunAt   time.Time `json:"run_at"`
			Conns   []struct {
				ID       string    `json:"id"`
				UUID     string    `json:"uuid"`
				ColoName string    `json:"colo_name"`
				OriginIP string    `json:"origin_ip"`
				OpenedAt time.Time `json:"opened_at"`
			} `json:"conns"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.tunnels.Connections.Get(ctx, id, zero_trust.TunnelCloudflaredConnectionGetParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Connector, len(page.Result))
	for i := range page.Result {
		r := &page.Result[i]
		one := Connector{ID: r.ID, Version: r.Version, Arch: r.Arch, Started: r.RunAt}
		if len(r.Conns) > 0 {
			one.Connections = make([]Connection, len(r.Conns))
			for j := range r.Conns {
				n := &r.Conns[j]
				one.Connections[j] = Connection{ID: cmp.Or(n.ID, n.UUID), DataCenter: n.ColoName, OriginIP: n.OriginIP, Opened: n.OpenedAt}
			}
			slices.SortStableFunc(one.Connections, func(a, b Connection) int { return a.Opened.Compare(b.Opened) })
		}
		list[i] = one
	}
	slices.SortStableFunc(list, func(a, b Connector) int { return a.Started.Compare(b.Started) })
	return list, nil
}

func configPath(accountID, id string) string {
	return "accounts/" + url.PathEscape(accountID) + "/cfd_tunnel/" + url.PathEscape(id) + "/configurations"
}

// remote is the answer to reading and to writing a configuration. The SDK's type of it knows only some settings, and would drop the others from what is written back.
type remote struct {
	Version int                        `json:"version"`
	Config  map[string]json.RawMessage `json:"config"`
}

// Config returns the configuration of a tunnel that is Remote. A new tunnel has no hosts.
func (c *Client) Config(ctx context.Context, accountID, id string) (Config, error) {
	var r remote
	if err := c.session.JSON(ctx, http.MethodGet, configPath(accountID, id), nil, nil, &r); err != nil {
		return Config{}, err
	}
	return configOf(r.Version, r.Config), nil
}

// Configure reads the tunnel's configuration, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does every setting Config does not show. An error of change saves nothing.
func (c *Client) Configure(ctx context.Context, accountID, id string, change func(*Config) error) (Config, error) {
	config, err := c.Config(ctx, accountID, id)
	if err != nil {
		return Config{}, err
	}
	if err := change(&config); err != nil {
		return Config{}, err
	}
	var r remote
	if err := c.session.JSON(ctx, http.MethodPut, configPath(accountID, id), nil, config.body(), &r); err != nil {
		return Config{}, err
	}
	return configOf(r.Version, r.Config), nil
}

// Zones returns the account's domains.
func (c *Client) Zones(ctx context.Context, accountID string) ([]Zone, error) {
	var list []Zone
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"result"`
			Info struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		params := zones.ZoneListParams{Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(50.0)}
		params.Account.Value, params.Account.Present = zones.ZoneListParamsAccount{ID: sdk.String(accountID)}, true
		var resp *http.Response
		if _, err := c.zones.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]Zone, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum > 1 && seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for _, z := range list {
				seen[z.ID] = struct{}{}
			}
		}
		added := 0
		for _, z := range page.Result {
			if seen != nil {
				if _, dup := seen[z.ID]; dup {
					continue
				}
				seen[z.ID] = struct{}{}
			}
			list = append(list, Zone{ID: z.ID, Name: z.Name})
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Zone{}
	}
	return list, nil
}

// ZoneOf returns the zone of list that holds hostname, the most specific one, and false when none does.
func ZoneOf(list []Zone, hostname string) (Zone, bool) {
	hostname = input.Host(strings.TrimPrefix(hostname, "*."))
	var best Zone
	for _, z := range list {
		if len(z.Name) <= len(best.Name) {
			continue
		}
		name := input.Host(z.Name)
		if hostname == name || len(hostname) > len(name) && hostname[len(hostname)-len(name)-1] == '.' && strings.HasSuffix(hostname, name) {
			best = z
		}
	}
	return best, best.ID != ""
}

// Address is the name a hostname's CNAME record points to for its visitors to reach the tunnel id.
func Address(id string) string { return id + ".cfargotunnel.com" }

// cname is a CNAME record that sends a hostname to a tunnel.
type cname struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Content string `json:"content"`
	Proxied bool   `json:"proxied"`
}

// routes returns the zone's CNAME records that send hostname to the tunnel id.
func (c *Client) routes(ctx context.Context, zoneID, hostname, id string) ([]cname, error) {
	var list []cname
	seen := map[string]struct{}{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []cname `json:"result"`
			Info   struct {
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		params := cfdns.RecordListParams{ZoneID: sdk.String(zoneID), Page: sdk.Float(float64(pageNum))}
		params.Name.Value, params.Name.Present = cfdns.RecordListParamsName{Exact: sdk.String(hostname)}, true
		params.Type.Value, params.Type.Present = cfdns.RecordListParamsTypeCNAME, true
		var resp *http.Response
		if _, err := c.records.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		added := 0
		for _, r := range page.Result {
			key := cmp.Or(r.ID, r.Name+"\x00"+r.Content)
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			added++
			if strings.EqualFold(r.Name, hostname) && strings.EqualFold(r.Content, Address(id)) {
				list = append(list, r)
			}
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			return list, nil
		}
	}
}

// Route gives hostname a proxied CNAME record to the tunnel id in the zone. A record that already points there is kept, and proxied if it was not; Cloudflare refuses when the hostname has another address.
func (c *Client) Route(ctx context.Context, zoneID, hostname, id string) error {
	found, err := c.routes(ctx, zoneID, hostname, id)
	if err != nil {
		return err
	}
	for _, r := range found {
		if r.Proxied {
			return nil
		}
		param := cfdns.CNAMERecordParam{Name: sdk.String(hostname),
			Content: sdk.String(Address(id)), Proxied: sdk.Bool(true)}
		param.Type.Value, param.Type.Present = cfdns.CNAMERecordTypeCNAME, true
		param.TTL.Value, param.TTL.Present = cfdns.TTL1, true
		_, err := c.records.Edit(ctx, r.ID, cfdns.RecordEditParams{ZoneID: sdk.String(zoneID), Body: param})
		return err
	}
	params := cfdns.CNAMERecordParam{Name: sdk.String(hostname),
		Content: sdk.String(Address(id)), Proxied: sdk.Bool(true)}
	params.Type.Value, params.Type.Present = cfdns.CNAMERecordTypeCNAME, true
	params.TTL.Value, params.TTL.Present = cfdns.TTL1, true
	_, err = c.records.New(ctx, cfdns.RecordNewParams{ZoneID: sdk.String(zoneID), Body: params}, session.Once())
	return err
}

// Routed reports whether hostname has a CNAME record to the tunnel id in the zone, which Unroute deletes.
func (c *Client) Routed(ctx context.Context, zoneID, hostname, id string) (bool, error) {
	found, err := c.routes(ctx, zoneID, hostname, id)
	return len(found) > 0, err
}

// Unroute deletes hostname's CNAME record to the tunnel id in the zone. A record of that name that points elsewhere stays, and having none is no failure.
func (c *Client) Unroute(ctx context.Context, zoneID, hostname, id string) error {
	found, err := c.routes(ctx, zoneID, hostname, id)
	if err != nil {
		return err
	}
	for _, r := range found {
		_, err := c.records.Delete(ctx, r.ID, cfdns.RecordDeleteParams{ZoneID: sdk.String(zoneID)})
		if err := session.Gone(err); err != nil {
			return err
		}
	}
	return nil
}
