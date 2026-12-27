// Package vpc shows and changes an account's Workers VPC services, the private hosts that Workers and Hyperdrive reach through a Cloudflare Tunnel: Client for a program's own use, View for an app's screen.
package vpc

import (
	"cmp"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/connectivity"
	cfmtls "github.com/cloudflare/cloudflare-go/v7/mtls_certificates"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Kind is what a service speaks.
type Kind string

const (
	HTTP Kind = "http"
	TCP  Kind = "tcp"
)

// The protocols of a TCP service that Hyperdrive looks for.
const (
	Postgres = "postgresql"
	MySQL    = "mysql"
)

// MaxPort is the last port there is.
const MaxPort = 65535

// Host is where a service is, in the network of a tunnel: at a name, or at an IPv4 address, an IPv6 address or both.
type Host struct {
	Name       string
	IPv4, IPv6 string
	// TunnelID is the tunnel that leads there.
	TunnelID string
	// Resolvers are the DNS servers asked for Name, those of the tunnel's own machine when there are none.
	Resolvers []string
}

// String is the host's name or addresses.
func (h Host) String() string {
	if h.Name != "" {
		return h.Name
	}
	return strings.Join(slices.DeleteFunc([]string{h.IPv4, h.IPv6}, func(s string) bool { return s == "" }), ", ")
}

// Equal reports whether h and o are the same place reached the same way.
func (h Host) Equal(o Host) bool {
	return h.Name == o.Name && h.IPv4 == o.IPv4 && h.IPv6 == o.IPv6 && h.TunnelID == o.TunnelID && slices.Equal(h.Resolvers, o.Resolvers)
}

// ParseHost reads the name of a host, or its IPv4 address, its IPv6 address or both with a comma or space between them. It reports false for anything else.
func ParseHost(text string) (Host, bool) {
	var h Host
	words := strings.FieldsFunc(input.Narrow(text), func(r rune) bool { return r == ',' || r == '、' || r == ' ' || r == '\t' || r == '\n' })
	for _, word := range words {
		ip, err := netip.ParseAddr(strings.Trim(word, "[]"))
		switch {
		case err == nil && ip.Is4() && h.IPv4 == "":
			h.IPv4 = ip.String()
		case err == nil && ip.Is6() && ip.Zone() == "" && h.IPv6 == "":
			h.IPv6 = ip.String()
		case err != nil && len(words) == 1 && isHostname(input.Host(word)):
			h.Name = input.Host(word)
		default:
			return Host{}, false
		}
	}
	return h, len(words) > 0
}

// isHostname takes a name of one label too, since a private network has such names. A number is an address someone mistyped.
func isHostname(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	labels := strings.Split(s, ".")
	for _, label := range labels {
		if label == "" || len(label) > 63 || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-_") != "" || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
	}
	return strings.Trim(labels[len(labels)-1], "0123456789") != ""
}

// Mode is how much of a service's certificate is checked.
type Mode string

const (
	// VerifyFull checks who signed it and its hostname, VerifyCA only who signed it, and VerifyNone nothing.
	VerifyFull Mode = "verify_full"
	VerifyCA   Mode = "verify_ca"
	VerifyNone Mode = "disabled"
)

// TLS is how a connection to a service over TLS is secured. The certificates are IDs of ones uploaded to the account.
type TLS struct {
	// Mode is VerifyFull when empty.
	Mode Mode
	// CA signed the service's certificate, where it is no public authority, and Client is what the service is shown; both may be empty. VerifyNone has no use for a CA, and Cloudflare refuses one.
	CA, Client string
}

// Service is a private host that Workers and Hyperdrive reach.
type Service struct {
	ID   string
	Name string
	Kind Kind
	Host Host
	// HTTPPort and HTTPSPort are an HTTP service's. With neither it takes both schemes at their usual ports, and with one only that scheme.
	HTTPPort, HTTPSPort int
	// TCPPort is a TCP service's, and Protocol what it speaks, empty when nothing says.
	TCPPort          int
	Protocol         string
	TLS              TLS
	Created, Updated time.Time
	// fields are the service as Cloudflare has it, with what Service does not show.
	fields map[string]json.RawMessage
}

// Address is the service on one line: the host, and the ports that are set.
func (s Service) Address() string {
	var ports []string
	for _, port := range []int{s.HTTPPort, s.HTTPSPort, s.TCPPort} {
		if port > 0 {
			ports = append(ports, strconv.Itoa(port))
		}
	}
	host := s.Host.String()
	switch {
	case len(ports) == 0:
		return host
	case strings.Contains(host, ", "):
		return host + " :" + strings.Join(ports, ", ")
	}
	return net.JoinHostPort(host, strings.Join(ports, ", "))
}

// serviceOf reads an answer's JSON: the SDK has types for each request that answers with a service, all of them alike.
func serviceOf(raw []byte) (Service, error) {
	var r struct {
		ID   string `json:"service_id"`
		Name string
		Kind Kind `json:"type"`
		Host struct {
			Name     string `json:"hostname"`
			IPv4     string `json:"ipv4"`
			IPv6     string `json:"ipv6"`
			Network  via    `json:"network"`
			Resolver via    `json:"resolver_network"`
		}
		HTTPPort  int    `json:"http_port"`
		HTTPSPort int    `json:"https_port"`
		TCPPort   int    `json:"tcp_port"`
		Protocol  string `json:"app_protocol"`
		TLS       struct {
			Mode   Mode   `json:"cert_verification_mode"`
			CA     string `json:"certificate_authority"`
			Client string `json:"client_certificate"`
		} `json:"tls_settings"`
		Created time.Time `json:"created_at"`
		Updated time.Time `json:"updated_at"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Service{}, err
	}
	s := Service{ID: r.ID, Name: r.Name, Kind: r.Kind, HTTPPort: r.HTTPPort, HTTPSPort: r.HTTPSPort, TCPPort: r.TCPPort, Protocol: r.Protocol, TLS: TLS(r.TLS), Created: r.Created, Updated: r.Updated,
		Host: Host{Name: r.Host.Name, IPv4: r.Host.IPv4, IPv6: r.Host.IPv6, TunnelID: cmp.Or(r.Host.Network.TunnelID, r.Host.Resolver.TunnelID), Resolvers: r.Host.Resolver.Resolvers}}
	return s, json.Unmarshal(raw, &s.fields)
}

// via is the way to a host.
type via struct {
	TunnelID  string   `json:"tunnel_id"`
	Resolvers []string `json:"resolver_ips"`
}

// body is s as Cloudflare takes it, with what it had that Service does not show.
func (s Service) body() map[string]any {
	host := s.fields["host"]
	var had map[string]json.RawMessage
	_ = json.Unmarshal(host, &had)
	// The tunnel leads to an address by one name, and to a hostname by another.
	network, resolver := any(nil), any(nil)
	if s.Host.Name == "" {
		network = over(had["network"], map[string]any{"tunnel_id": s.Host.TunnelID})
	} else {
		set := map[string]any{"tunnel_id": s.Host.TunnelID, "resolver_ips": nil}
		if len(s.Host.Resolvers) > 0 {
			set["resolver_ips"] = s.Host.Resolvers
		}
		resolver = over(had["resolver_network"], set)
	}
	var tls any
	if s.TLS != (TLS{}) {
		tls = over(s.fields["tls_settings"], map[string]any{"cert_verification_mode": cmp.Or(s.TLS.Mode, VerifyFull), "certificate_authority": some(s.TLS.CA), "client_certificate": some(s.TLS.Client)})
	}
	fields := map[string]any{"service_id": nil, "created_at": nil, "updated_at": nil, "name": s.Name, "type": s.Kind, "http_port": some(s.HTTPPort), "https_port": some(s.HTTPSPort), "tcp_port": some(s.TCPPort), "app_protocol": some(s.Protocol), "tls_settings": tls,
		"host": over(host, map[string]any{"hostname": some(s.Host.Name), "ipv4": some(s.Host.IPv4), "ipv6": some(s.Host.IPv6), "network": network, "resolver_network": resolver})}
	data, _ := json.Marshal(s.fields)
	return over(data, fields)
}

// over is the object raw with set written over it. What is nil in either is left out, which is how a replacement clears it.
func over(raw json.RawMessage, set map[string]any) map[string]any {
	var had map[string]json.RawMessage
	_ = json.Unmarshal(raw, &had)
	all := map[string]any{}
	for name, v := range had {
		if string(v) != "null" {
			all[name] = v
		}
	}
	for name, v := range set {
		if v == nil {
			delete(all, name)
			continue
		}
		all[name] = v
	}
	return all
}

// some is v, or nil when it is its type's zero.
func some[T comparable](v T) any {
	var zero T
	if v == zero {
		return nil
	}
	return v
}

// Certificate is one uploaded to the account, for TLS.
type Certificate struct {
	ID, Name string
	// CA is whether it is an authority's, and otherwise a client's.
	CA bool
}

// Client reads and changes the services of accounts.
type Client struct {
	session      *session.Session
	services     *connectivity.DirectoryServiceService
	certificates *cfmtls.MTLSCertificateService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, services: connectivity.NewDirectoryServiceService(s.Options()...), certificates: cfmtls.NewMTLSCertificateService(s.Options()...)}
}

func path(accountID string, id ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/connectivity/directory/services"
	for _, one := range id {
		p += "/" + url.PathEscape(one)
	}
	return p
}

// List returns every service of the account, by name.
func (c *Client) List(ctx context.Context, accountID string) ([]Service, error) {
	const perPage = 100
	var list []Service
	seen := map[string]bool{}
	// The SDK's list knows each kind by its shape, and fails on one that it does not know.
	for page := 1; ; page++ {
		var found []json.RawMessage
		if err := c.session.JSON(ctx, http.MethodGet, path(accountID), url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}}, nil, &found); err != nil {
			return nil, err
		}
		before := len(list)
		for _, raw := range found {
			s, err := serviceOf(raw)
			if err != nil {
				return nil, err
			}
			// One deleted elsewhere meanwhile moves the others onto another page.
			if !seen[s.ID] {
				seen[s.ID] = true
				list = append(list, s)
			}
		}
		// Cloudflare documents no largest page, so a short one may not be the last.
		if len(list) == before {
			break
		}
	}
	slices.SortStableFunc(list, func(a, b Service) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return list, nil
}

// ask sends in and returns the service of the answer.
func (c *Client) ask(ctx context.Context, method, path string, in any) (Service, error) {
	var raw json.RawMessage
	if err := c.session.JSON(ctx, method, path, nil, in, &raw); err != nil {
		return Service{}, err
	}
	return serviceOf(raw)
}

// Get returns the service id.
func (c *Client) Get(ctx context.Context, accountID, id string) (Service, error) {
	return c.ask(ctx, http.MethodGet, path(accountID, id), nil)
}

// Create adds the service, whose ID and times are ignored.
func (c *Client) Create(ctx context.Context, accountID string, s Service) (Service, error) {
	s.fields = nil
	return c.ask(ctx, http.MethodPost, path(accountID), s.body())
}

// Update reads the service again, has change edit it and sends it whole, since Cloudflare replaces all of it, so what was changed elsewhere in the meantime stays. An error of change saves nothing.
func (c *Client) Update(ctx context.Context, accountID, id string, change func(*Service) error) (Service, error) {
	now, err := c.Get(ctx, accountID, id)
	if err != nil {
		return Service{}, err
	}
	if err := change(&now); err != nil {
		return Service{}, err
	}
	return c.ask(ctx, http.MethodPut, path(accountID, id), now.body())
}

// Delete removes the service. Workers and Hyperdrive configurations that use it no longer reach the host.
func (c *Client) Delete(ctx context.Context, accountID, id string) error {
	return session.Gone(c.services.Delete(ctx, id, connectivity.DirectoryServiceDeleteParams{AccountID: sdk.String(accountID)}))
}

// Certificates returns the certificates uploaded to the account, by name. It needs the permission to read them, which is not Workers VPC's.
func (c *Client) Certificates(ctx context.Context, accountID string) ([]Certificate, error) {
	params := cfmtls.MTLSCertificateListParams{AccountID: sdk.String(accountID), PerPage: sdk.Int(100)}
	params.Type.Value, params.Type.Present = []cfmtls.MTLSCertificateListParamsType{cfmtls.MTLSCertificateListParamsTypeCustom}, true
	found, err := session.All(ctx, c.certificates.ListAutoPaging(ctx, params))
	if err != nil {
		return nil, err
	}
	list := make([]Certificate, len(found))
	for i, one := range found {
		list[i] = Certificate{ID: one.ID, Name: one.Name, CA: one.CA}
	}
	slices.SortStableFunc(list, func(a, b Certificate) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	return list, nil
}
