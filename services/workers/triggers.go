package workers

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/cloudflare/cloudflare-go/v7/option"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"
	cfzones "github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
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
	state, err := c.scripts.Subdomain.Get(ctx, script, cfworkers.ScriptSubdomainGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return WorkersDev{}, err
	}
	w := WorkersDev{Enabled: state.Enabled, Previews: state.PreviewsEnabled}
	account, err := c.subdomain.Get(ctx, cfworkers.SubdomainGetParams{AccountID: sdk.String(accountID)})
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
	_, err = c.scripts.Subdomain.New(ctx, script, cfworkers.ScriptSubdomainNewParams{AccountID: sdk.String(accountID), Enabled: sdk.Bool(w.Enabled), PreviewsEnabled: sdk.Bool(w.Previews)})
	if err != nil {
		return WorkersDev{}, err
	}
	return w, nil
}

// RegisterSubdomain gives an account that has none its name before ".workers.dev", which all its scripts share.
func (c *Client) RegisterSubdomain(ctx context.Context, accountID, name string) error {
	_, err := c.subdomain.Update(ctx, cfworkers.SubdomainUpdateParams{AccountID: sdk.String(accountID), Subdomain: sdk.String(name)})
	return err
}

var (
	// ErrSubdomainChanged is ChangeSubdomain's failure when the account's name is no longer the one to change.
	ErrSubdomainChanged = errors.New("the workers.dev subdomain was changed elsewhere")
	// ErrSubdomainTaken is ChangeSubdomain's failure when another account has the name.
	ErrSubdomainTaken = errors.New("this workers.dev subdomain is taken")
	// ErrSubdomainLost is ChangeSubdomain's failure when the account may be left without a name.
	ErrSubdomainLost = errors.New("the account has no workers.dev subdomain now")
)

var subdomainName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ValidSubdomain reports whether name can stand before ".workers.dev": up to 63 small letters, digits and dashes, with no dash at either end.
func ValidSubdomain(name string) bool { return subdomainName.MatchString(name) }

// ChangeSubdomain gives the account the name name in place of was. The workers.dev addresses of all its scripts change with it.
//
// Cloudflare's reference does not say whether a name can be replaced, and accounts have been refused with "already has an associated subdomain". So this asks for the replacement first. After that refusal it makes sure that name is free, deletes was and registers name, and registers was again when that fails after all. The error is ErrSubdomainLost when the account has no name after that, or none that can be read.
func (c *Client) ChangeSubdomain(ctx context.Context, accountID, was, name string) error {
	now, err := c.subdomain.Get(ctx, cfworkers.SubdomainGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return err
	}
	if now.Subdomain != was {
		return ErrSubdomainChanged
	}
	err = c.RegisterSubdomain(ctx, accountID, name)
	refused, ok := session.AsAPIError(err)
	if !ok || !strings.Contains(refused.Error(), "associated subdomain") {
		return err
	}
	if err := c.subdomainFree(ctx, accountID, name); err != nil {
		return err
	}
	// Leaving the page must not stop this between the two names.
	ctx = context.WithoutCancel(ctx)
	if err := session.Gone(c.subdomain.Delete(ctx, cfworkers.SubdomainDeleteParams{AccountID: sdk.String(accountID)})); err != nil {
		// Any other failure may have come after the deletion, which the rest settles.
		if refused, ok := session.AsAPIError(err); ok && refused.Status < http.StatusInternalServerError {
			return err
		}
	}
	if err = c.RegisterSubdomain(ctx, accountID, name); err == nil {
		return nil
	}
	_ = c.RegisterSubdomain(ctx, accountID, was)
	now, readErr := c.subdomain.Get(ctx, cfworkers.SubdomainGetParams{AccountID: sdk.String(accountID)})
	switch {
	case readErr != nil || now.Subdomain == "":
		return errors.Join(ErrSubdomainLost, err)
	case now.Subdomain == name:
		return nil
	}
	return err
}

// subdomainFree fails unless name is there to be registered. The reference leaves this request out; Wrangler makes it before it registers a name, and Cloudflare answers a name that is free with the refusal 10032.
func (c *Client) subdomainFree(ctx context.Context, accountID, name string) error {
	err := c.session.JSON(ctx, http.MethodGet, "accounts/"+url.PathEscape(accountID)+"/workers/subdomains/"+url.PathEscape(name), nil, nil, nil)
	if err == nil {
		return ErrSubdomainTaken
	}
	if refused, ok := session.AsAPIError(err); ok && slices.ContainsFunc(refused.Problems, func(p session.Problem) bool { return p.Code == 10032 }) {
		return nil
	}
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
		sdk.Status
		Result []struct {
			ID              string `json:"id"`
			Hostname        string `json:"hostname"`
			ZoneName        string `json:"zone_name"`
			Enabled         bool   `json:"enabled"`
			PreviewsEnabled bool   `json:"previews_enabled"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.domains.List(ctx, cfworkers.DomainListParams{AccountID: sdk.String(accountID), Service: sdk.String(script)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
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
	d, err := c.domains.Update(ctx, cfworkers.DomainUpdateParams{AccountID: sdk.String(accountID), Hostname: sdk.String(hostname), Service: sdk.String(script),
		Enabled: sdk.Bool(true), PreviewsEnabled: sdk.Bool(previews), ZoneID: sdk.String(z.ID), ZoneName: sdk.String(z.Name)})
	if err != nil {
		return Domain{}, err
	}
	return Domain{ID: d.ID, Hostname: d.Hostname, Zone: d.ZoneName, Enabled: d.Enabled, Previews: d.PreviewsEnabled}, nil
}

// DetachDomain removes the custom domain id from its script, with its DNS record. Its certificate stays in the zone. A domain that is not there counts as removed.
func (c *Client) DetachDomain(ctx context.Context, accountID, id string) error {
	_, err := c.domains.Delete(ctx, id, cfworkers.DomainDeleteParams{AccountID: sdk.String(accountID)})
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
		sdk.Status
		Result []struct {
			ID     string `json:"id"`
			Routes []struct {
				ID      string `json:"id"`
				Pattern string `json:"pattern"`
			} `json:"routes"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.scripts.List(ctx, cfworkers.ScriptListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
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
	_, err = c.routes.New(ctx, cfworkers.RouteNewParams{ZoneID: sdk.String(z.ID), Pattern: sdk.String(pattern), Script: sdk.String(script)}, session.Once())
	return err
}

// DeleteRoute removes the route r. One that is not there counts as removed.
func (c *Client) DeleteRoute(ctx context.Context, accountID string, r Route) error {
	z, err := c.zoneOf(ctx, accountID, patternHost(r.Pattern))
	if err != nil {
		return err
	}
	_, err = c.routes.Delete(ctx, r.ID, cfworkers.RouteDeleteParams{ZoneID: sdk.String(z.ID)})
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
		params := cfzones.ZoneListParams{Name: sdk.String(name)}
		params.Account.Value, params.Account.Present = cfzones.ZoneListParamsAccount{ID: sdk.String(accountID)}, true
		page, err := c.zones.List(ctx, params)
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
	got, err := c.scripts.Schedules.Get(ctx, script, cfworkers.ScriptScheduleGetParams{AccountID: sdk.String(accountID)})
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
		body[i] = cfworkers.ScriptScheduleUpdateParamsBody{Cron: sdk.String(cron)}
	}
	_, err := c.scripts.Schedules.Update(ctx, script, cfworkers.ScriptScheduleUpdateParams{AccountID: sdk.String(accountID), Body: body})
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
