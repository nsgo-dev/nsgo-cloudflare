// Package zones shows and changes an account's websites, which Cloudflare calls zones: Client for a program's own use, View for an app's screen, ZoneView for one website, and its pages Caching, SSL, Security and Speed for an app that wants only those.
package zones

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/cache"
	"github.com/cloudflare/cloudflare-go/v7/client_certificates"
	"github.com/cloudflare/cloudflare-go/v7/custom_certificates"
	"github.com/cloudflare/cloudflare-go/v7/healthchecks"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/origin_ca_certificates"
	"github.com/cloudflare/cloudflare-go/v7/speed"
	"github.com/cloudflare/cloudflare-go/v7/ssl"
	cfzones "github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// What Zone.Status holds.
const (
	StatusInitializing = "initializing"
	// StatusPending waits for the domain's registrar to name Cloudflare's name servers.
	StatusPending = "pending"
	StatusActive  = "active"
	// StatusMoved no longer has Cloudflare's name servers, and is deleted some time after.
	StatusMoved = "moved"
)

// Zone is a website on Cloudflare.
type Zone struct {
	ID, Name, AccountID string
	// Status is one of the constants of this package. A zone can be active and paused at once.
	Status string
	// Paused zones answer DNS only: requests go straight to the origin.
	Paused bool
	// Plan is the plan's name as Cloudflare writes it, such as "Free Website".
	Plan string
	// Type is "full" for a zone whose DNS Cloudflare answers, "partial" for one set up by CNAME, "secondary" or "internal".
	Type string
	// NameServers are the ones Cloudflare assigned, OriginalNameServers what the domain had before.
	NameServers, OriginalNameServers []string
	// VerificationKey is what a "partial" zone's owner proves the domain with, as the text of a TXT record called VerificationName.
	VerificationKey    string
	Created, Activated time.Time
}

// VerificationName is where the DNS provider of a "partial" zone has to serve VerificationKey.
func (z Zone) VerificationName() string { return "cloudflare-verify." + z.Name }

// partial reports whether the zone's DNS stays with another provider, whose name servers the registrar goes on naming.
func (z Zone) partial() bool { return z.Type == "partial" }

// secondary reports whether Cloudflare answers for the zone beside another provider, whose name servers may stay with the registrar.
func (z Zone) secondary() bool { return z.Type == "secondary" }

// Client reads and changes zones.
type Client struct {
	session *session.Session
	zones   *cfzones.ZoneService
	checks  *cfzones.ActivationCheckService
	cache   *cache.CacheService
	packs   *ssl.CertificatePackService
	// validations asks for a certificate's validation again, and universal is whether Cloudflare gives the zone a certificate of its own accord.
	validations *ssl.VerificationService
	universal   *ssl.UniversalSettingService
	origin      *origin_ca_certificates.OriginCACertificateService
	health      *healthchecks.HealthcheckService
	clients     *client_certificates.ClientCertificateService
	custom      *custom_certificates.CustomCertificateService
	speed       *speed.SpeedService
	// plans and subscriptions are what the zone could have and what it pays.
	plans         *cfzones.PlanService
	subscriptions *cfzones.SubscriptionService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, zones: cfzones.NewZoneService(s.Options()...), checks: cfzones.NewActivationCheckService(s.Options()...),
		cache: cache.NewCacheService(s.Options()...), packs: ssl.NewCertificatePackService(s.Options()...),
		validations: ssl.NewVerificationService(s.Options()...), universal: ssl.NewUniversalSettingService(s.Options()...),
		origin: origin_ca_certificates.NewOriginCACertificateService(s.Options()...), health: healthchecks.NewHealthcheckService(s.Options()...),
		clients: client_certificates.NewClientCertificateService(s.Options()...), custom: custom_certificates.NewCustomCertificateService(s.Options()...), speed: speed.NewSpeedService(s.Options()...),
		plans: cfzones.NewPlanService(s.Options()...), subscriptions: cfzones.NewSubscriptionService(s.Options()...)}
}

// zoneJSON decodes a zone directly without the SDK's reflection-heavy metadata structs.
type zoneJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Account struct {
		ID string `json:"id"`
	} `json:"account"`
	Status string `json:"status"`
	Paused bool   `json:"paused"`
	Plan   struct {
		Name string `json:"name"`
	} `json:"plan"`
	Type                string    `json:"type"`
	NameServers         []string  `json:"name_servers"`
	OriginalNameServers []string  `json:"original_name_servers"`
	VerificationKey     string    `json:"verification_key"`
	CreatedOn           time.Time `json:"created_on"`
	ActivatedOn         time.Time `json:"activated_on"`
}

func (z *zoneJSON) zone() Zone {
	return Zone{ID: z.ID, Name: z.Name, AccountID: z.Account.ID, Status: z.Status, Paused: z.Paused, Plan: z.Plan.Name, Type: z.Type,
		NameServers: z.NameServers, OriginalNameServers: z.OriginalNameServers, VerificationKey: z.VerificationKey, Created: z.CreatedOn, Activated: z.ActivatedOn}
}

func zoneOf(z *cfzones.Zone) Zone {
	return Zone{ID: z.ID, Name: z.Name, AccountID: z.Account.ID, Status: string(z.Status), Paused: z.Paused, Plan: z.Plan.Name, Type: string(z.Type),
		NameServers: z.NameServers, OriginalNameServers: z.OriginalNameServers, VerificationKey: z.VerificationKey, Created: z.CreatedOn, Activated: z.ActivatedOn}
}

// List returns every zone of the account by name, or of every account the session reaches when accountID is empty.
func (c *Client) List(ctx context.Context, accountID string) ([]Zone, error) {
	params := cfzones.ZoneListParams{PerPage: sdk.Float(50.0)}
	params.Order.Value, params.Order.Present = cfzones.ZoneListParamsOrderName, true
	if accountID != "" {
		params.Account.Value, params.Account.Present = cfzones.ZoneListParamsAccount{ID: sdk.String(accountID)}, true
	}
	var list []Zone
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		params.Page = sdk.Float(float64(pageNum))
		var page struct {
			sdk.Status
			Result []zoneJSON `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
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
		if pageNum == 1 {
			capHint := len(page.Result)
			if page.Info.TotalCount > capHint {
				capHint = min(page.Info.TotalCount, 100000)
			}
			list = make([]Zone, len(page.Result), capHint)
			for i := range page.Result {
				list[i] = page.Result[i].zone()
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
			z := page.Result[i].zone()
			if z.ID != "" {
				if _, dup := seen[z.ID]; dup {
					continue
				}
				seen[z.ID] = struct{}{}
			}
			list = append(list, z)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Zone{}
	}
	slices.SortStableFunc(list, func(a, b Zone) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// Get returns the zone id.
func (c *Client) Get(ctx context.Context, id string) (Zone, error) {
	z, err := c.zones.Get(ctx, cfzones.ZoneGetParams{ZoneID: sdk.String(id)})
	if err != nil {
		return Zone{}, err
	}
	return zoneOf(z), nil
}

// Create adds the domain name to the account. The zone is pending until the domain's registrar names its NameServers.
func (c *Client) Create(ctx context.Context, accountID, name string) (Zone, error) {
	params := cfzones.ZoneNewParams{
		Name: sdk.String(name)}
	params.Account.Value, params.Account.Present = cfzones.ZoneNewParamsAccount{ID: sdk.String(accountID)}, true
	params.Type.Value, params.Type.Present = cfzones.TypeFull, true
	z, err := c.zones.New(ctx, params, session.Once())
	if err != nil {
		return Zone{}, err
	}
	return zoneOf(z), nil
}

// Delete removes the zone with its DNS records and settings.
func (c *Client) Delete(ctx context.Context, id string) error {
	_, err := c.zones.Delete(ctx, cfzones.ZoneDeleteParams{ZoneID: sdk.String(id)})
	return session.Gone(err)
}

// SetPaused sends the zone's requests straight to its origin while paused, answering its DNS only.
func (c *Client) SetPaused(ctx context.Context, id string, paused bool) (Zone, error) {
	z, err := c.zones.Edit(ctx, cfzones.ZoneEditParams{ZoneID: sdk.String(id), Paused: sdk.Bool(paused)})
	if err != nil {
		return Zone{}, err
	}
	return zoneOf(z), nil
}

// CheckActivation asks Cloudflare to look at a pending zone's name servers again. Cloudflare takes one such request every 5 minutes, or every hour on the free plan, and changes the zone's status some time later.
func (c *Client) CheckActivation(ctx context.Context, id string) error {
	_, err := c.checks.Trigger(ctx, cfzones.ActivationCheckTriggerParams{ZoneID: sdk.String(id)}, session.Once())
	return err
}

// PurgeEverything drops everything cached for the zone.
func (c *Client) PurgeEverything(ctx context.Context, zoneID string) error {
	return c.purge(ctx, zoneID, cache.CachePurgeParamsBodyCachePurgeEverything{PurgeEverything: sdk.Bool(true)})
}

// Purge says what to drop from a zone's cache.
type Purge struct {
	// URLs are whole, with their scheme: "https://example.com/app.css".
	URLs []string
	// Prefixes are a host and the start of a path, without a scheme: "example.com/blog".
	Prefixes []string
	// Hosts are host names: "www.example.com".
	Hosts []string
	// Tags are values of the origin's Cache-Tag header.
	Tags []string
}

// purgeBatch is how many things of a kind one request may name.
const purgeBatch = 100

// Purge drops what p names, in requests of up to 100 things of a kind. When one is refused, those before it are done; purging twice does no harm.
func (c *Client) Purge(ctx context.Context, zoneID string, p Purge) error {
	kinds := []struct {
		names []string
		body  func(names []string) cache.CachePurgeParamsBodyUnion
	}{
		{p.URLs, func(n []string) cache.CachePurgeParamsBodyUnion {
			file := cache.CachePurgeParamsBodyCachePurgeSingleFile{}
			file.Files.Value, file.Files.Present = n, true
			return file
		}},
		{p.Prefixes, func(n []string) cache.CachePurgeParamsBodyUnion {
			prefixes := cache.CachePurgeParamsBodyCachePurgeFlexPurgeByPrefixes{}
			prefixes.Prefixes.Value, prefixes.Prefixes.Present = n, true
			return prefixes
		}},
		{p.Hosts, func(n []string) cache.CachePurgeParamsBodyUnion {
			hostnames := cache.CachePurgeParamsBodyCachePurgeFlexPurgeByHostnames{}
			hostnames.Hosts.Value, hostnames.Hosts.Present = n, true
			return hostnames
		}},
		{p.Tags, func(n []string) cache.CachePurgeParamsBodyUnion {
			tags := cache.CachePurgeParamsBodyCachePurgeFlexPurgeByTags{}
			tags.Tags.Value, tags.Tags.Present = n, true
			return tags
		}},
	}
	for _, k := range kinds {
		for names := range slices.Chunk(k.names, purgeBatch) {
			if err := c.purge(ctx, zoneID, k.body(names)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Client) purge(ctx context.Context, zoneID string, body cache.CachePurgeParamsBodyUnion) error {
	_, err := c.cache.Purge(ctx, cache.CachePurgeParams{ZoneID: sdk.String(zoneID), Body: body})
	return err
}

// Certificate is a certificate pack at Cloudflare's edge: one or more certificates for the same hosts.
type Certificate struct {
	ID string
	// Type is "universal", "advanced", "total_tls", "sni_custom", "legacy_custom", "managed_hostname", "mh_custom" or "keyless".
	Type string
	// Status is "active" once it answers, or where it is on its way there, such as "pending_validation".
	Status string
	Hosts  []string
	// Authority is who issued it, as Cloudflare names them: "google", "lets_encrypt", "ssl_com", or a custom certificate's issuer.
	Authority string
	// Validation is how the authority checks the domain: "txt", "http" or "email".
	Validation string
	// Expires is when the first certificate of the pack ends, zero before one is issued.
	Expires time.Time
	// Problems are what the authority answered to a failed validation.
	Problems []string
}

// Certificates returns the zone's edge certificates of every status, the active ones first.
func (c *Client) Certificates(ctx context.Context, zoneID string) ([]Certificate, error) {
	params := ssl.CertificatePackListParams{ZoneID: sdk.String(zoneID)}
	params.Status.Value, params.Status.Present = ssl.CertificatePackListParamsStatusAll, true
	list := []Certificate{}
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		if pageNum > 1 {
			params.Page = sdk.Float(float64(pageNum))
		}
		var page struct {
			sdk.Status
			Result []struct {
				ID                   string   `json:"id"`
				Type                 string   `json:"type"`
				Status               string   `json:"status"`
				Hosts                []string `json:"hosts"`
				CertificateAuthority string   `json:"certificate_authority"`
				ValidationMethod     string   `json:"validation_method"`
				Certificates         []struct {
					Issuer    string    `json:"issuer"`
					ExpiresOn time.Time `json:"expires_on"`
				} `json:"certificates"`
				ValidationErrors []struct {
					Message string `json:"message"`
				} `json:"validation_errors"`
			} `json:"result"`
			Info struct {
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.packs.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		repeated := false
		for i := range page.Result {
			p := &page.Result[i]
			if seen != nil {
				if _, dup := seen[p.ID]; dup {
					// The pager stops at an empty page only, and this list came without pages before.
					repeated = true
					break
				}
				seen[p.ID] = struct{}{}
			}
			one := Certificate{ID: p.ID, Type: p.Type, Status: p.Status, Hosts: p.Hosts, Authority: p.CertificateAuthority, Validation: p.ValidationMethod}
			for _, cert := range p.Certificates {
				one.Authority = cmp.Or(one.Authority, cert.Issuer)
				if !cert.ExpiresOn.IsZero() && (one.Expires.IsZero() || cert.ExpiresOn.Before(one.Expires)) {
					one.Expires = cert.ExpiresOn
				}
			}
			for _, e := range p.ValidationErrors {
				if e.Message != "" {
					one.Problems = append(one.Problems, e.Message)
				}
			}
			list = append(list, one)
		}
		if repeated || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	rank := func(c Certificate) int {
		if c.Status == "active" {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(list, func(a, b Certificate) int { return rank(a) - rank(b) })
	return list, nil
}

// timedOut is how the status of a certificate ends that Cloudflare stopped trying to issue, and validationTimedOut the one where the domain was not proven in time.
const (
	timedOut           = "_timed_out"
	validationTimedOut = "validation" + timedOut
)

// Retriable reports whether RetryCertificate can help: the certificate waits for its domain to be validated, or that took too long.
func (c Certificate) Retriable() bool {
	return c.Status == "pending_validation" || c.Status == validationTimedOut || c.Type == "universal" && strings.HasSuffix(c.Status, timedOut) && c.Status != "deletion"+timedOut
}

// RetryCertificate asks for the validation of a Retriable certificate's domain again, by the method it has. Cloudflare may do so some time later, and takes four such requests a minute for a zone.
func (c *Client) RetryCertificate(ctx context.Context, zoneID string, of Certificate) error {
	if of.Status == validationTimedOut && of.Type != "universal" {
		_, err := c.packs.Edit(ctx, of.ID, ssl.CertificatePackEditParams{ZoneID: sdk.String(zoneID)}, session.Once())
		return err
	}
	params := ssl.VerificationEditParams{ZoneID: sdk.String(zoneID)}
	if of.Validation != "" {
		params.ValidationMethod.Value, params.ValidationMethod.Present = ssl.VerificationEditParamsValidationMethod(of.Validation), true
	}
	_, err := c.validations.Edit(ctx, of.ID, params, session.Once())
	return err
}

// UniversalSSL reports whether Cloudflare gives the zone a certificate for its domain and the hosts one level under it, and renews it.
func (c *Client) UniversalSSL(ctx context.Context, zoneID string) (bool, error) {
	s, err := c.universal.Get(ctx, ssl.UniversalSettingGetParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return false, err
	}
	return s.Enabled, nil
}

// SetUniversalSSL turns UniversalSSL on, which orders a new certificate, or off, which removes the one there is: HTTPS then fails for every host that no other certificate covers.
func (c *Client) SetUniversalSSL(ctx context.Context, zoneID string, on bool) error {
	_, err := c.universal.Edit(ctx, ssl.UniversalSettingEditParams{ZoneID: sdk.String(zoneID), UniversalSSLSettings: ssl.UniversalSSLSettingsParam{Enabled: sdk.Bool(on)}})
	return err
}
