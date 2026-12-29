// Package webanalytics shows and changes an account's Web Analytics sites, whose pages count their visitors in the browser: Client for a program's own use, View for an app's screen.
package webanalytics

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/rum"
	cfzones "github.com/cloudflare/cloudflare-go/v7/zones"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Setup is how a site's pages get the snippet that counts.
type Setup uint8

const (
	// Manual leaves adding the snippet to the site's own pages.
	Manual Setup = iota
	// Automatic has Cloudflare add it to the pages it passes on, which takes a website proxied by Cloudflare.
	Automatic
	// Off is Automatic, turned off.
	Off
)

// Site is a website that Web Analytics counts the visits of.
type Site struct {
	// ID is the site's tag, by which the API and the numbers know it.
	ID string
	// Name is the site's hostname, or its ID when Cloudflare's answer names none.
	Name string
	// ZoneID is the website of the account it stands for, empty for one outside Cloudflare.
	ZoneID string
	Setup  Setup
	// Token is what the snippet reports with. It is in every page, so it is no secret.
	Token   string
	Created time.Time
	// RulesetID holds the site's rules.
	RulesetID string
	snippet   string
}

// Snippet is the HTML that counts a page's visitors, to stand before the end of its body.
func (s Site) Snippet() string {
	if s.snippet != "" {
		return s.snippet
	}
	config, _ := json.Marshal(map[string]string{"token": s.Token})
	return `<!-- Cloudflare Web Analytics --><script type="module" src="https://static.cloudflareinsights.com/beacon.min.js" data-cf-beacon='` + string(config) + `'></script><!-- End Cloudflare Web Analytics -->`
}

// Rule says whether the pages of a host are counted. Only a site of the account's websites has rules, and how many depends on the plan.
type Rule struct {
	ID string
	// Host is a hostname of the website, and Paths are those of its pages; "*" stands for any.
	Host  string
	Paths []string
	// Exclude leaves the pages out, rather than counting them.
	Exclude, Paused bool
	Created         time.Time
}

// Same reports whether r and o say the same, whatever the order of their paths.
func (r Rule) Same(o Rule) bool {
	set := func(paths []string) []string { return slices.Compact(slices.Sorted(slices.Values(paths))) }
	return r.Host == o.Host && r.Exclude == o.Exclude && r.Paused == o.Paused && slices.Equal(set(r.Paths), set(o.Paths))
}

// Zone is a website of the account.
type Zone struct{ ID, Name string }

// NewSite is what Create makes: a site for the account's website ZoneID, or for Host when it is outside Cloudflare.
type NewSite struct {
	ZoneID, Host string
	// Automatic has Cloudflare add the snippet, for a website of the account.
	Automatic bool
}

// Client reads and changes the sites of accounts, and reads their numbers.
type Client struct {
	session *session.Session
	sites   *rum.SiteInfoService
	rules   *rum.RuleService
	zones   *cfzones.ZoneService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, sites: rum.NewSiteInfoService(s.Options()...), rules: rum.NewRuleService(s.Options()...), zones: cfzones.NewZoneService(s.Options()...)}
}

func siteOf(s *rum.Site) Site {
	// The reference has no hostname in a site, only in the request that makes one.
	var more struct {
		Host string `json:"host"`
	}
	_ = json.Unmarshal([]byte(s.JSON.RawJSON()), &more)
	name := cmp.Or(more.Host, s.Ruleset.ZoneName)
	for _, r := range s.Rules {
		name = cmp.Or(name, r.Host)
	}
	site := Site{ID: s.SiteTag, Name: cmp.Or(name, s.SiteTag), ZoneID: s.Ruleset.ZoneTag, Token: s.SiteToken, Created: s.Created, RulesetID: s.Ruleset.ID, snippet: s.Snippet}
	switch {
	case s.AutoInstall && s.Ruleset.ID != "" && !s.Ruleset.Enabled:
		site.Setup = Off
	case s.AutoInstall:
		site.Setup = Automatic
	}
	return site
}

// List returns the account's sites by name.
func (c *Client) List(ctx context.Context, accountID string) ([]Site, error) {
	found, err := session.All(ctx, c.sites.ListAutoPaging(ctx, rum.SiteInfoListParams{AccountID: sdk.String(accountID), PerPage: sdk.Float(100.0)}))
	if err != nil {
		return nil, err
	}
	list := make([]Site, 0, len(found))
	for _, s := range found {
		list = append(list, siteOf(&s))
	}
	slices.SortStableFunc(list, func(a, b Site) int { return input.CompareFold(a.Name, b.Name) })
	return list, nil
}

// Get returns the site id.
func (c *Client) Get(ctx context.Context, accountID, id string) (Site, error) {
	s, err := c.sites.Get(ctx, id, rum.SiteInfoGetParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return Site{}, err
	}
	return siteOf(s), nil
}

// Create adds a site, and returns it with its snippet.
func (c *Client) Create(ctx context.Context, accountID string, n NewSite) (Site, error) {
	params := rum.SiteInfoNewParams{AccountID: sdk.String(accountID), AutoInstall: sdk.Bool(n.Automatic && n.ZoneID != "")}
	if n.ZoneID != "" {
		params.ZoneTag = sdk.String(n.ZoneID)
	} else {
		params.Host = sdk.String(n.Host)
	}
	s, err := c.sites.New(ctx, params, session.Once())
	if err != nil {
		return Site{}, err
	}
	return siteOf(s), nil
}

// Delete removes the site with its rules. Snippets that still stand in pages report to nobody.
func (c *Client) Delete(ctx context.Context, accountID, id string) error {
	_, err := c.sites.Delete(ctx, id, rum.SiteInfoDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

func ruleOf(r rum.RUMRule) Rule {
	return Rule{ID: r.ID, Host: r.Host, Paths: r.Paths, Exclude: !r.Inclusive, Paused: r.IsPaused, Created: r.Created}
}

// Rules returns the rules of a site's RulesetID.
func (c *Client) Rules(ctx context.Context, accountID, rulesetID string) ([]Rule, error) {
	found, err := c.rules.List(ctx, rulesetID, rum.RuleListParams{AccountID: sdk.String(accountID)})
	if err != nil {
		return nil, err
	}
	list := make([]Rule, 0, len(found.Rules))
	for _, r := range found.Rules {
		list = append(list, ruleOf(r))
	}
	return list, nil
}

// CreateRule adds r. Cloudflare refuses it beyond what the website's plan has, which is none on the free one.
func (c *Client) CreateRule(ctx context.Context, accountID, rulesetID string, r Rule) (Rule, error) {
	params := rum.RuleNewParams{AccountID: sdk.String(accountID), Host: sdk.String(r.Host), Inclusive: sdk.Bool(!r.Exclude), IsPaused: sdk.Bool(r.Paused)}
	params.Paths.Value, params.Paths.Present = r.Paths, true
	made, err := c.rules.New(ctx, rulesetID, params, session.Once())
	if err != nil {
		return Rule{}, err
	}
	return ruleOf(*made), nil
}

// ErrGone is a change of a rule that the site no longer has.
var ErrGone = errors.New("the rule no longer exists")

// UpdateRule reads the rule again, has change edit it and saves the result, so that what was changed elsewhere in the meantime can be told. An error of change saves nothing.
func (c *Client) UpdateRule(ctx context.Context, accountID, rulesetID, id string, change func(*Rule) error) (Rule, error) {
	list, err := c.Rules(ctx, accountID, rulesetID)
	if err != nil {
		return Rule{}, err
	}
	i := slices.IndexFunc(list, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		return Rule{}, ErrGone
	}
	r := list[i]
	if err := change(&r); err != nil {
		return Rule{}, err
	}
	params := rum.RuleUpdateParams{AccountID: sdk.String(accountID), Host: sdk.String(r.Host), Inclusive: sdk.Bool(!r.Exclude), IsPaused: sdk.Bool(r.Paused)}
	params.Paths.Value, params.Paths.Present = r.Paths, true
	changed, err := c.rules.Update(ctx, rulesetID, id, params)
	if err != nil {
		return Rule{}, err
	}
	return ruleOf(*changed), nil
}

// DeleteRule removes the rule.
func (c *Client) DeleteRule(ctx context.Context, accountID, rulesetID, id string) error {
	_, err := c.rules.Delete(ctx, rulesetID, id, rum.RuleDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Zones returns the account's websites, by name.
func (c *Client) Zones(ctx context.Context, accountID string) ([]Zone, error) {
	params := cfzones.ZoneListParams{PerPage: sdk.Float(50.0)}
	params.Account.Value, params.Account.Present = cfzones.ZoneListParamsAccount{ID: sdk.String(accountID)}, true
	found, err := session.All(ctx, c.zones.ListAutoPaging(ctx, params))
	if err != nil {
		return nil, err
	}
	list := make([]Zone, 0, len(found))
	for _, z := range found {
		list = append(list, Zone{ID: z.ID, Name: z.Name})
	}
	slices.SortStableFunc(list, func(a, b Zone) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}
