package dns

import (
	"context"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"
)

// The kinds of name servers a zone can have.
const (
	ServersStandard = "cloudflare.standard"
	// ServersAdvanced are those of Foundation DNS.
	ServersAdvanced = "cloudflare.advanced"
	ServersAccount  = "custom.account"
	ServersTenant   = "custom.tenant"
	ServersZone     = "custom.zone"
	// ServersSet are a set of the account's, by its ID.
	ServersSet = "custom"
)

// What Cloudflare does for a zone.
const (
	ModeStandard = "standard"
	// ModeCDNOnly leaves the zone's DNS to others, and ModeDNSOnly proxies none of its records.
	ModeCDNOnly = "cdn_only"
	ModeDNSOnly = "dns_only"
)

// Settings are how Cloudflare answers for a zone as a whole.
type Settings struct {
	// FlattenAll answers with the addresses that CNAME records lead to, in place of their content. It takes a paid plan.
	FlattenAll bool
	// MultiProvider has the zone keep name servers of other DNS providers beside Cloudflare's.
	MultiProvider bool
	// Servers is the kind of the zone's name servers, one of those above, and ServerSet the number of the set for those that have several.
	Servers   string
	ServerSet int
	// ServersTTL is how long resolvers keep the names of the name servers, in seconds.
	ServersTTL int
	Mode       string
	SOA        SOA
}

// SOA is what the zone's SOA record says. Its times are in seconds.
type SOA struct {
	// Primary is the first name server, empty when Cloudflare picks it, and Admin the address to write to with a dot for the "@".
	Primary, Admin string
	// Missing is how long resolvers remember that a name does not exist.
	Refresh, Retry, Expire, Missing, TTL int
}

// Settings returns the DNS settings of a zone.
func (c *Client) Settings(ctx context.Context, zoneID string) (Settings, error) {
	r, err := c.settings.Get(ctx, cfdns.SettingZoneGetParams{ZoneID: cloudflare.F(zoneID)})
	if err != nil {
		return Settings{}, err
	}
	return Settings{FlattenAll: r.FlattenAllCNAMEs, MultiProvider: r.MultiProvider, Servers: string(r.Nameservers.Type), ServerSet: int(r.Nameservers.NSSet), ServersTTL: int(r.NSTTL), Mode: string(r.ZoneMode),
		SOA: SOA{Primary: r.SOA.MNAME, Admin: r.SOA.RNAME, Refresh: int(r.SOA.Refresh), Retry: int(r.SOA.Retry), Expire: int(r.SOA.Expire), Missing: int(r.SOA.MinTTL), TTL: int(r.SOA.TTL)}}, nil
}

// SetFlattenAll turns the flattening of every CNAME record on or off, and leaves the other settings as they are.
func (c *Client) SetFlattenAll(ctx context.Context, zoneID string, on bool) error {
	_, err := c.settings.Edit(ctx, cfdns.SettingZoneEditParams{ZoneID: cloudflare.F(zoneID), FlattenAllCNAMEs: cloudflare.F(on)})
	return err
}

// SetMultiProvider has the zone keep other providers' name servers or not, and leaves the other settings as they are. With DNSSEC, every provider has to sign with keys that the others know.
func (c *Client) SetMultiProvider(ctx context.Context, zoneID string, on bool) error {
	_, err := c.settings.Edit(ctx, cfdns.SettingZoneEditParams{ZoneID: cloudflare.F(zoneID), MultiProvider: cloudflare.F(on)})
	return err
}
