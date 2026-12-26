package workers

import (
	"context"
	"errors"
	"slices"
	"strings"

	cloudflare "github.com/cloudflare/cloudflare-go/v7"
	"github.com/cloudflare/cloudflare-go/v7/option"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"
	cfzones "github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// WorkersDev is whether a script answers on the account's workers.dev subdomain.
type WorkersDev struct {
	// Subdomain is the account's name before ".workers.dev", empty while it has none.
	Subdomain string
	// Enabled serves the script at SCRIPT.SUBDOMAIN.workers.dev, Previews each version at an address of its own.
	Enabled, Previews bool
}

// Host is the address of script, empty while the account has no subdomain.
func (w WorkersDev) Host(script string) string {
	if w.Subdomain == "" {
		return ""
	}
	return script + "." + w.Subdomain + ".workers.dev"
}

// VersionHost is the address of the version id of script, whatever traffic it takes. It answers while Previews is on, for a version whose Preview is; it is empty while the account has no subdomain.
func (w WorkersDev) VersionHost(script, id string) string {
	host := w.Host(script)
	if host == "" {
		return ""
	}
	prefix, _, _ := strings.Cut(id, "-")
	return prefix + "-" + host
}

// WorkersDev returns the script's state on workers.dev.
func (c *Client) WorkersDev(ctx context.Context, accountID, script string) (WorkersDev, error) {
	state, err := c.scripts.Subdomain.Get(ctx, script, cfworkers.ScriptSubdomainGetParams{AccountID: cloudflare.F(accountID)})
	if err != nil {
		return WorkersDev{}, err
	}
	w := WorkersDev{Enabled: state.Enabled, Previews: state.PreviewsEnabled}
	account, err := c.subdomain.Get(ctx, cfworkers.SubdomainGetParams{AccountID: cloudflare.F(accountID)})
	switch {
	case err == nil:
		w.Subdomain = account.Subdomain
	case session.KindOf(err) != session.KindNotFound:
		return WorkersDev{}, err
	}
	return w, nil
}

// SetWorkersDev turns the script's workers.dev address and its previews' on or off, and returns the state after it. One that is nil stays as it is: the API wants the first with every change, so both start from what they are now.
func (c *Client) SetWorkersDev(ctx context.Context, accountID, script string, enabled, previews *bool) (WorkersDev, error) {
	w, err := c.WorkersDev(ctx, accountID, script)
	if err != nil {
		return WorkersDev{}, err
	}
	if enabled != nil {
		w.Enabled = *enabled
	}
	if previews != nil {
		w.Previews = *previews
	}
	_, err = c.scripts.Subdomain.New(ctx, script, cfworkers.ScriptSubdomainNewParams{AccountID: cloudflare.F(accountID), Enabled: cloudflare.F(w.Enabled), PreviewsEnabled: cloudflare.F(w.Previews)})
	if err != nil {
		return WorkersDev{}, err
	}
	return w, nil
}

// RegisterSubdomain gives an account that has none its name before ".workers.dev", which all its scripts share.
func (c *Client) RegisterSubdomain(ctx context.Context, accountID, name string) error {
	_, err := c.subdomain.Update(ctx, cfworkers.SubdomainUpdateParams{AccountID: cloudflare.F(accountID), Subdomain: cloudflare.F(name)})
	return err
}

// Domain is a hostname whose every request goes to a script, with a DNS record and a certificate Cloudflare keeps for it.
type Domain struct {
	ID, Hostname, Zone string
	// Enabled leads the hostname itself to the script, and Previews its subdomains to the script's previews. One of them is on.
	Enabled, Previews bool
}

// Domains returns the script's custom domains, by name.
func (c *Client) Domains(ctx context.Context, accountID, script string) ([]Domain, error) {
	var page struct {
		Result []struct {
			ID              string `json:"id"`
			Hostname        string `json:"hostname"`
			ZoneName        string `json:"zone_name"`
			Enabled         bool   `json:"enabled"`
			PreviewsEnabled bool   `json:"previews_enabled"`
		} `json:"result"`
	}
	if _, err := c.domains.List(ctx, cfworkers.DomainListParams{AccountID: cloudflare.F(accountID), Service: cloudflare.F(script)}, option.WithResponseBodyInto(&page)); err != nil {
		return nil, err
	}
	list := make([]Domain, len(page.Result))
	for i, d := range page.Result {
		list[i] = Domain{ID: d.ID, Hostname: d.Hostname, Zone: d.ZoneName, Enabled: d.Enabled, Previews: d.PreviewsEnabled}
	}
	slices.SortFunc(list, func(a, b Domain) int { return strings.Compare(a.Hostname, b.Hostname) })
	return list, nil
}

// AttachDomain leads hostname to the script. It fails with ErrNoZone when no zone of the account holds hostname.
func (c *Client) AttachDomain(ctx context.Context, accountID, script, hostname string) (Domain, error) {
	hostname = input.Host(hostname)
	z, err := c.zoneOf(ctx, accountID, hostname)
	if err != nil {
		return Domain{}, err
	}
	// One that serves the script's previews already goes on serving them.
	now, err := c.Domains(ctx, accountID, script)
	if err != nil {
		return Domain{}, err
	}
	previews := slices.ContainsFunc(now, func(d Domain) bool { return d.Hostname == hostname && d.Previews })
	d, err := c.domains.Update(ctx, cfworkers.DomainUpdateParams{AccountID: cloudflare.F(accountID), Hostname: cloudflare.F(hostname), Service: cloudflare.F(script),
		Enabled: cloudflare.F(true), PreviewsEnabled: cloudflare.F(previews), ZoneID: cloudflare.F(z.ID), ZoneName: cloudflare.F(z.Name)})
	if err != nil {
		return Domain{}, err
	}
	return Domain{ID: d.ID, Hostname: d.Hostname, Zone: d.ZoneName, Enabled: d.Enabled, Previews: d.PreviewsEnabled}, nil
}

// DetachDomain removes the custom domain id from its script, with its DNS record. Its certificate stays in the zone. A domain that is not there counts as removed.
func (c *Client) DetachDomain(ctx context.Context, accountID, id string) error {
	_, err := c.domains.Delete(ctx, id, cfworkers.DomainDeleteParams{AccountID: cloudflare.F(accountID)})
	return session.Gone(err)
}

// Route is a pattern of a zone's URLs, such as "example.com/api/*", that goes to a script.
type Route struct {
	ID, Pattern string
}

// Routes returns the script's routes in every zone of the account, by pattern.
func (c *Client) Routes(ctx context.Context, accountID, script string) ([]Route, error) {
	// Routes belong to zones; the list of scripts is the one answer that gathers them, without a request to every zone.
	var page struct {
		Result []struct {
			ID     string `json:"id"`
			Routes []struct {
				ID      string `json:"id"`
				Pattern string `json:"pattern"`
			} `json:"routes"`
		} `json:"result"`
	}
	if _, err := c.scripts.List(ctx, cfworkers.ScriptListParams{AccountID: cloudflare.F(accountID)}, option.WithResponseBodyInto(&page)); err != nil {
		return nil, err
	}
	var list []Route
	for _, s := range page.Result {
		if s.ID == script {
			for _, r := range s.Routes {
				list = append(list, Route{ID: r.ID, Pattern: r.Pattern})
			}
		}
	}
	if list == nil {
		list = []Route{}
	}
	slices.SortFunc(list, func(a, b Route) int { return strings.Compare(a.Pattern, b.Pattern) })
	return list, nil
}

// AddRoute sends what matches pattern to the script. It fails with ErrNoZone when no zone of the account holds the pattern's host.
func (c *Client) AddRoute(ctx context.Context, accountID, script, pattern string) error {
	pattern = strings.TrimSpace(pattern)
	z, err := c.zoneOf(ctx, accountID, patternHost(pattern))
	if err != nil {
		return err
	}
	_, err = c.routes.New(ctx, cfworkers.RouteNewParams{ZoneID: cloudflare.F(z.ID), Pattern: cloudflare.F(pattern), Script: cloudflare.F(script)}, session.Once())
	return err
}

// DeleteRoute removes the route r. One that is not there counts as removed.
func (c *Client) DeleteRoute(ctx context.Context, accountID string, r Route) error {
	z, err := c.zoneOf(ctx, accountID, patternHost(r.Pattern))
	if err != nil {
		return err
	}
	_, err = c.routes.Delete(ctx, r.ID, cfworkers.RouteDeleteParams{ZoneID: cloudflare.F(z.ID)})
	return session.Gone(err)
}

// patternHost is the host of a route's pattern without its wildcard: "example.com" of "*.example.com/api/*".
func patternHost(pattern string) string {
	if _, rest, ok := strings.Cut(pattern, "://"); ok {
		pattern = rest
	}
	if i := strings.IndexAny(pattern, "/:?"); i >= 0 {
		pattern = pattern[:i]
	}
	return strings.ToLower(strings.TrimLeft(pattern, "*."))
}

// ErrNoZone is what AttachDomain, AddRoute and DeleteRoute answer for a hostname that no zone of the account holds.
var ErrNoZone = errors.New("no zone of this account holds this hostname")

type zone struct{ ID, Name string }

// zoneOf finds the account's zone that holds host, asking for it, for its parent and so on, so that an account of thousands of zones costs a few requests.
func (c *Client) zoneOf(ctx context.Context, accountID, host string) (zone, error) {
	for name := host; strings.Contains(name, "."); _, name, _ = strings.Cut(name, ".") {
		page, err := c.zones.List(ctx, cfzones.ZoneListParams{Account: cloudflare.F(cfzones.ZoneListParamsAccount{ID: cloudflare.F(accountID)}), Name: cloudflare.F(name)})
		if err != nil {
			return zone{}, err
		}
		for _, z := range page.Result {
			if input.Host(z.Name) == name {
				return zone{ID: z.ID, Name: z.Name}, nil
			}
		}
	}
	return zone{}, ErrNoZone
}

// Crons returns the script's cron triggers, such as "*/30 * * * *", in UTC.
func (c *Client) Crons(ctx context.Context, accountID, script string) ([]string, error) {
	got, err := c.scripts.Schedules.Get(ctx, script, cfworkers.ScriptScheduleGetParams{AccountID: cloudflare.F(accountID)})
	if err != nil {
		return nil, err
	}
	crons := []string{}
	for _, s := range got.Schedules {
		crons = append(crons, s.Cron)
	}
	return crons, nil
}

// SetCrons makes crons all of the script's cron triggers.
func (c *Client) SetCrons(ctx context.Context, accountID, script string, crons []string) error {
	body := make([]cfworkers.ScriptScheduleUpdateParamsBody, len(crons))
	for i, cron := range crons {
		body[i] = cfworkers.ScriptScheduleUpdateParamsBody{Cron: cloudflare.F(cron)}
	}
	_, err := c.scripts.Schedules.Update(ctx, script, cfworkers.ScriptScheduleUpdateParams{AccountID: cloudflare.F(accountID), Body: body})
	return err
}

// ReplaceCron changes the trigger old to cron, adding cron when old is empty and removing old when cron is. The API takes all triggers at once, so it starts from those there are now, and changes made elsewhere stay.
func (c *Client) ReplaceCron(ctx context.Context, accountID, script, old, cron string) error {
	now, err := c.Crons(ctx, accountID, script)
	if err != nil {
		return err
	}
	at := slices.Index(now, old)
	next := slices.DeleteFunc(now, func(s string) bool { return s == old })
	if at < 0 {
		at = len(next)
	}
	if cron = strings.Join(strings.Fields(cron), " "); cron != "" && !slices.Contains(next, cron) {
		next = slices.Insert(next, at, cron)
	}
	return c.SetCrons(ctx, accountID, script, next)
}
