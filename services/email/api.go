// Package email shows and changes the email of a zone. Of Email Routing: whether it is on, the DNS records it needs, its rules, the account's destination addresses and the mail that came. Of Email Sending: the domains it sends from, the suppressed addresses and a test message. And the SPF and DMARC records by which receivers tell its mail from mail that only claims to be. Client is for a program's own use, View for an app's screen.
package email

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	cfdns "github.com/cloudflare/cloudflare-go/v7/dns"
	cfauth "github.com/cloudflare/cloudflare-go/v7/email_auth"
	cfemail "github.com/cloudflare/cloudflare-go/v7/email_routing"
	cfsending "github.com/cloudflare/cloudflare-go/v7/email_sending"
	"github.com/cloudflare/cloudflare-go/v7/option"
	cfworkers "github.com/cloudflare/cloudflare-go/v7/workers"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// What Settings.Status says of a zone's DNS records.
const (
	StatusReady               = "ready"
	StatusUnconfigured        = "unconfigured"
	StatusMisconfigured       = "misconfigured"
	StatusMisconfiguredLocked = "misconfigured/locked"
	StatusUnlocked            = "unlocked"
)

// Settings are the state of a zone's Email Routing.
type Settings struct {
	Enabled bool
	// Status is one of the constants, or a word newer than this package.
	Status string
	// Name is the zone's domain.
	Name     string
	Modified time.Time
}

// Misconfigured reports whether the DNS records keep mail from arriving as it should.
func (s Settings) Misconfigured() bool {
	return s.Enabled && (s.Status == StatusMisconfigured || s.Status == StatusMisconfiguredLocked || s.Status == StatusUnconfigured)
}

// Locked reports whether Cloudflare keeps the routing's DNS records from being edited and deleted.
func (s Settings) Locked() bool {
	return s.Enabled && (s.Status == StatusReady || s.Status == StatusMisconfiguredLocked)
}

// The types of matchers and actions Create and Update make. A rule may hold others.
const (
	MatchAll     = "all"
	MatchLiteral = "literal"

	Forward = "forward"
	Worker  = "worker"
	Drop    = "drop"
)

// SourceWrangler is the Source of a rule that a Worker's Wrangler configuration makes, and makes again at each deployment.
const SourceWrangler = "wrangler"

// MaxAddress is the longest address Cloudflare takes, in a rule or as a destination.
const MaxAddress = 90

// Matcher says which mail a rule is for.
type Matcher struct {
	Type string `json:"type"`
	// Field is "to" for a literal, the only part of a message that is compared.
	Field string `json:"field,omitempty"`
	Value string `json:"value,omitempty"`
	// JSON is the matcher as Cloudflare wrote it, with whatever the fields do not hold.
	JSON string `json:"-"`
}

// Action says what becomes of a rule's mail.
type Action struct {
	Type string `json:"type"`
	// Value is the destination address or the Worker's name. Cloudflare takes one, and none to drop.
	Value []string `json:"value,omitempty"`
	// JSON is the action as Cloudflare wrote it, with whatever the fields do not hold.
	JSON string `json:"-"`
}

// Rule is a routing rule. Of two enabled ones for the same address, the one listed first gets the mail.
type Rule struct {
	ID       string
	Name     string
	Enabled  bool
	Priority int
	Matchers []Matcher
	Actions  []Action
	// Source is who manages the rule, "api" or SourceWrangler.
	Source string
}

// To returns a rule's matchers for mail to address.
func To(address string) []Matcher {
	return []Matcher{{Type: MatchLiteral, Field: "to", Value: address}}
}

// Do returns a rule's actions for one of type kind; target is the destination address or the Worker's name, and is ignored for Drop.
func Do(kind, target string) []Action {
	if kind == Drop {
		return []Action{{Type: Drop}}
	}
	return []Action{{Type: kind, Value: []string{target}}}
}

// Simple returns what r holds when that is all Create can write: the address, empty for the catch-all rule, and one action with its target. Otherwise ok is false.
func (r Rule) Simple() (address, kind, target string, ok bool) {
	if len(r.Matchers) != 1 || len(r.Actions) != 1 {
		return "", "", "", false
	}
	m, a := r.Matchers[0], r.Actions[0]
	switch {
	case m.Type == MatchLiteral && m.Field == "to":
		address = m.Value
	case m.Type != MatchAll:
		return "", "", "", false
	}
	switch {
	case a.Type == Drop && len(a.Value) == 0:
		return address, Drop, "", true
	case (a.Type == Forward || a.Type == Worker) && len(a.Value) == 1:
		return address, a.Type, a.Value[0], true
	}
	return "", "", "", false
}

// Rules are a zone's routing rules, in Cloudflare's order, and the one for the mail no other rule takes.
type Rules struct {
	List     []Rule
	CatchAll Rule
}

// Address is a destination address of an account, which all its zones share.
type Address struct {
	ID, Email string
	Created   time.Time
	// Verified is when its owner confirmed it, zero while that is pending.
	Verified time.Time
}

// Script is a Worker mail can go to.
type Script struct {
	Name string
	// Email is whether it handles mail. It is true as well for a Worker that Cloudflare names no handlers of.
	Email bool
}

// Client reads and changes the Email Routing, Email Sending and email authentication of zones, and what they share across an account.
type Client struct {
	session   *session.Session
	routing   *cfemail.EmailRoutingService
	records   *cfdns.RecordService
	scripts   *cfworkers.ScriptService
	addresses *cfemail.AddressService
	domains   *cfsending.SubdomainService
	sending   *cfsending.EmailSendingService
	spf       *cfauth.SPFInspectService
	reports   *cfauth.DMARCReportService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, routing: cfemail.NewEmailRoutingService(s.Options()...), records: cfdns.NewRecordService(s.Options()...), scripts: cfworkers.NewScriptService(s.Options()...),
		addresses: cfemail.NewAddressService(s.Options()...), domains: cfsending.NewSubdomainService(s.Options()...), sending: cfsending.NewEmailSendingService(s.Options()...),
		spf: cfauth.NewSPFInspectService(s.Options()...), reports: cfauth.NewDMARCReportService(s.Options()...)}
}

func settingsOf(s *cfemail.Settings, err error) (Settings, error) {
	if err != nil {
		return Settings{}, err
	}
	return Settings{Enabled: bool(s.Enabled), Status: string(s.Status), Name: s.Name, Modified: s.Modified}, nil
}

// Settings returns the state of the zone's Email Routing.
func (c *Client) Settings(ctx context.Context, zoneID string) (Settings, error) {
	return settingsOf(c.routing.Get(ctx, cfemail.EmailRoutingGetParams{ZoneID: sdk.String(zoneID)}))
}

// Enable turns Email Routing on: it adds the DNS records that are missing and locks them all. On a zone that has it on already, it does so again. Cloudflare refuses while the zone has the MX records of another provider, and leaves an SPF record that is there as it is.
func (c *Client) Enable(ctx context.Context, zoneID string) (Settings, error) {
	return settingsOf(c.routing.DNS.New(ctx, cfemail.DNSNewParams{ZoneID: sdk.String(zoneID)}, session.Once()))
}

// Disable turns Email Routing off and deletes the DNS records it added, also those edited since to name another provider, after which no mail arrives until others take their place.
func (c *Client) Disable(ctx context.Context, zoneID string) (Settings, error) {
	return settingsOf(c.routing.DNS.Delete(ctx, cfemail.DNSDeleteParams{ZoneID: sdk.String(zoneID)}))
}

// Unlock lets the routing's DNS records be edited and deleted, as for a move to another provider. Enable locks them again.
func (c *Client) Unlock(ctx context.Context, zoneID string) (Settings, error) {
	return settingsOf(c.routing.DNS.Edit(ctx, cfemail.DNSEditParams{ZoneID: sdk.String(zoneID)}))
}

func ruleOf(r *cfemail.EmailRoutingRule) Rule {
	return makeRule(r.ID, r.Name, bool(r.Enabled), r.Priority, string(r.Source), r.Matchers, r.Actions)
}

func makeRule(id, name string, enabled bool, priority float64, source string, matchers []cfemail.Matcher, actions []cfemail.Action) Rule {
	r := Rule{ID: id, Name: name, Enabled: enabled, Priority: int(priority), Source: source}
	for _, m := range matchers {
		r.Matchers = append(r.Matchers, Matcher{Type: string(m.Type), Field: string(m.Field), Value: m.Value, JSON: m.JSON.RawJSON()})
	}
	for _, a := range actions {
		r.Actions = append(r.Actions, Action{Type: string(a.Type), Value: a.Value, JSON: a.JSON.RawJSON()})
	}
	return r
}

// perPage is the most rules or addresses a page has.
const perPage = 50

// Rules returns every routing rule of the zone, and the catch-all rule.
func (c *Client) Rules(ctx context.Context, zoneID string) (Rules, error) {
	last, _, err := c.catchAll(ctx, zoneID)
	if err != nil {
		return Rules{}, err
	}
	all := Rules{CatchAll: last}
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		params := cfemail.RuleListParams{ZoneID: sdk.String(zoneID), PerPage: sdk.Float(perPage)}
		if pageNum > 1 {
			params.Page = sdk.Float(float64(pageNum))
		}
		var page struct {
			sdk.Status
			Result []struct {
				ID       string            `json:"id"`
				Name     string            `json:"name"`
				Enabled  bool              `json:"enabled"`
				Priority float64           `json:"priority"`
				Source   string            `json:"source"`
				Matchers []json.RawMessage `json:"matchers"`
				Actions  []json.RawMessage `json:"actions"`
			} `json:"result"`
			Info struct {
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.routing.Rules.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return Rules{}, err
		}
		if err := session.Read(resp, &page); err != nil {
			return Rules{}, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for i := range page.Result {
			w := &page.Result[i]
			if seen != nil {
				if _, dup := seen[w.ID]; dup {
					continue
				}
				seen[w.ID] = struct{}{}
			}
			added++
			// The list has the catch-all rule among the others.
			if w.ID == last.ID {
				continue
			}
			r := Rule{ID: w.ID, Name: w.Name, Enabled: w.Enabled, Priority: int(w.Priority), Source: w.Source}
			if len(w.Matchers) > 0 {
				r.Matchers = make([]Matcher, len(w.Matchers))
				for j, raw := range w.Matchers {
					var m Matcher
					_, _ = segjson.Parse(raw, &m, segjson.DontCopyRawMessage)
					m.JSON = string(raw)
					r.Matchers[j] = m
				}
			}
			if len(w.Actions) > 0 {
				r.Actions = make([]Action, len(w.Actions))
				for j, raw := range w.Actions {
					var a Action
					_, _ = segjson.Parse(raw, &a, segjson.DontCopyRawMessage)
					a.JSON = string(raw)
					r.Actions[j] = a
				}
			}
			all.List = append(all.List, r)
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	return all, nil
}

// CreateRule adds r, whose ID and Source are ignored, and returns it as Cloudflare keeps it. An address r forwards to must be verified.
func (c *Client) CreateRule(ctx context.Context, zoneID string, r Rule) (Rule, error) {
	p := cfemail.RuleNewParams{ZoneID: sdk.String(zoneID), Priority: sdk.Float(float64(r.Priority))}
	p.Enabled.Value, p.Enabled.Present = cfemail.RuleNewParamsEnabled(r.Enabled), true
	if r.Name != "" {
		p.Name = sdk.String(r.Name)
	}
	var matchers []cfemail.MatcherParam
	for _, m := range r.Matchers {
		one := cfemail.MatcherParam{}
		one.Type.Value, one.Type.Present = cfemail.MatcherType(m.Type), true
		if m.Type == MatchLiteral {
			one.Field.Value, one.Field.Present = cfemail.MatcherField(m.Field), true
			one.Value = sdk.String(m.Value)
		}
		matchers = append(matchers, one)
	}
	var actions []cfemail.ActionParam
	for _, a := range r.Actions {
		one := cfemail.ActionParam{}
		one.Type.Value, one.Type.Present = cfemail.ActionType(a.Type), true
		if len(a.Value) > 0 {
			one.Value.Value, one.Value.Present = a.Value, true
		}
		actions = append(actions, one)
	}
	p.Matchers.Value, p.Matchers.Present = matchers, true
	p.Actions.Value, p.Actions.Present = actions, true
	made, err := c.routing.Rules.New(ctx, p, session.Once())
	if err != nil {
		return Rule{}, err
	}
	return ruleOf(made), nil
}

func rulesPath(zoneID, id string) string {
	return "zones/" + url.PathEscape(zoneID) + "/email/routing/rules/" + url.PathEscape(id)
}

// UpdateRule reads the rule id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does what Rule does not hold. An error of change saves nothing.
func (c *Client) UpdateRule(ctx context.Context, zoneID, id string, change func(*Rule) error) (Rule, error) {
	now, err := c.routing.Rules.Get(ctx, id, cfemail.RuleGetParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return Rule{}, err
	}
	return c.save(ctx, rulesPath(zoneID, id), ruleOf(now), now.JSON.RawJSON(), change)
}

// catchAll returns the catch-all rule, and it as Cloudflare wrote it.
func (c *Client) catchAll(ctx context.Context, zoneID string) (Rule, string, error) {
	var envelope struct {
		sdk.Status
		Result json.RawMessage `json:"result"`
	}
	var resp *http.Response
	if _, err := c.routing.Rules.CatchAlls.Get(ctx, cfemail.RuleCatchAllGetParams{ZoneID: sdk.String(zoneID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return Rule{}, "", err
	}
	if err := session.Read(resp, &envelope); err != nil {
		return Rule{}, "", err
	}
	var w struct {
		ID       string            `json:"id"`
		Name     string            `json:"name"`
		Enabled  bool              `json:"enabled"`
		Priority float64           `json:"priority"`
		Source   string            `json:"source"`
		Matchers []json.RawMessage `json:"matchers"`
		Actions  []json.RawMessage `json:"actions"`
	}
	if _, err := segjson.Parse(envelope.Result, &w, segjson.DontCopyRawMessage); err != nil {
		return Rule{}, "", err
	}
	r := Rule{ID: w.ID, Name: w.Name, Enabled: w.Enabled, Priority: int(w.Priority), Source: w.Source}
	if len(w.Matchers) > 0 {
		r.Matchers = make([]Matcher, len(w.Matchers))
		for j, raw := range w.Matchers {
			var m Matcher
			_, _ = segjson.Parse(raw, &m, segjson.DontCopyRawMessage)
			m.JSON = string(raw)
			r.Matchers[j] = m
		}
	}
	if len(w.Actions) > 0 {
		r.Actions = make([]Action, len(w.Actions))
		for j, raw := range w.Actions {
			var a Action
			_, _ = segjson.Parse(raw, &a, segjson.DontCopyRawMessage)
			a.JSON = string(raw)
			r.Actions[j] = a
		}
	}
	return r, string(envelope.Result), nil
}

// UpdateCatchAll is UpdateRule for the catch-all rule, whose matcher cannot change.
func (c *Client) UpdateCatchAll(ctx context.Context, zoneID string, change func(*Rule) error) (Rule, error) {
	now, raw, err := c.catchAll(ctx, zoneID)
	if err != nil {
		return Rule{}, err
	}
	return c.save(ctx, rulesPath(zoneID, "catch_all"), now, raw, change)
}

// save writes what change makes of old over the rule at path. An update replaces the whole rule, so it sends what raw has and only change's own fields anew: a matcher or an action this package cannot read goes back as it came.
func (c *Client) save(ctx context.Context, path string, old Rule, raw string, change func(*Rule) error) (Rule, error) {
	next := old
	next.Matchers, next.Actions = slices.Clone(old.Matchers), slices.Clone(old.Actions)
	if err := change(&next); err != nil {
		return Rule{}, err
	}
	var body map[string]any
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		return Rule{}, err
	}
	body = make(map[string]any, len(fields))
	for name, value := range fields {
		if string(value) != "null" {
			body[name] = value
		}
	}
	// Cloudflare's own to write.
	for _, name := range []string{"id", "tag", "zone", "created", "modified"} {
		delete(body, name)
	}
	body["enabled"] = next.Enabled
	if next.Name != old.Name {
		body["name"] = next.Name
	}
	if next.Priority != old.Priority {
		body["priority"] = next.Priority
	}
	if strings.HasSuffix(path, "/catch_all") {
		// It is always the last, and its update has no priority.
		delete(body, "priority")
	}
	if !slices.Equal(next.Matchers, old.Matchers) {
		body["matchers"] = next.Matchers
	}
	if !slices.EqualFunc(next.Actions, old.Actions, func(a, b Action) bool { return a.Type == b.Type && a.JSON == b.JSON && slices.Equal(a.Value, b.Value) }) {
		body["actions"] = next.Actions
	}
	var saved cfemail.EmailRoutingRule
	if err := c.session.JSON(ctx, http.MethodPut, path, nil, body, &saved); err != nil {
		return Rule{}, err
	}
	return ruleOf(&saved), nil
}

// DeleteRule removes the rule id, whose mail the catch-all rule then takes.
func (c *Client) DeleteRule(ctx context.Context, zoneID, id string) error {
	_, err := c.routing.Rules.Delete(ctx, id, cfemail.RuleDeleteParams{ZoneID: sdk.String(zoneID)})
	return session.Gone(err)
}

// Addresses returns every destination address of the account, verified or not, by address.
func (c *Client) Addresses(ctx context.Context, accountID string) ([]Address, error) {
	var list []Address
	index := map[string]int{}
	// Left out, the filter means the verified ones, says the documentation. The others come first: one confirmed between the two requests is then in both answers rather than in none.
	for _, verified := range []bool{false, true} {
		var seen map[string]struct{}
		for pageNum := 1; ; pageNum++ {
			params := cfemail.AddressListParams{AccountID: sdk.String(accountID), PerPage: sdk.Float(perPage)}
			params.Verified.Value, params.Verified.Present = cfemail.AddressListParamsVerified(verified), true
			if pageNum > 1 {
				params.Page = sdk.Float(float64(pageNum))
			}
			var page struct {
				sdk.Status
				Result []struct {
					ID       string    `json:"id"`
					Email    string    `json:"email"`
					Created  time.Time `json:"created"`
					Verified time.Time `json:"verified"`
				} `json:"result"`
				Info struct {
					TotalPages int `json:"total_pages"`
				} `json:"result_info"`
			}
			var resp *http.Response
			if _, err := c.addresses.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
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
			added := 0
			for i := range page.Result {
				w := &page.Result[i]
				if seen != nil {
					if _, dup := seen[w.ID]; dup {
						continue
					}
					seen[w.ID] = struct{}{}
				}
				added++
				a := Address{ID: w.ID, Email: w.Email, Created: w.Created, Verified: w.Verified}
				if at, ok := index[a.ID]; ok {
					list[at] = a
				} else {
					index[a.ID] = len(list)
					list = append(list, a)
				}
			}
			if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
				break
			}
		}
	}
	slices.SortFunc(list, func(a, b Address) int {
		return cmp.Or(input.CompareFold(a.Email, b.Email), strings.Compare(a.ID, b.ID))
	})
	return list, nil
}

func addressOf(a *cfemail.Address) Address {
	return Address{ID: a.ID, Email: a.Email, Created: a.Created, Verified: a.Verified}
}

// AddAddress adds a destination address to the account. Cloudflare mails it a link, and rules can forward to it once that is followed.
func (c *Client) AddAddress(ctx context.Context, accountID, email string) (Address, error) {
	made, err := c.addresses.New(ctx, cfemail.AddressNewParams{AccountID: sdk.String(accountID), Email: sdk.String(email)}, session.Once())
	if err != nil {
		return Address{}, err
	}
	return addressOf(made), nil
}

// DeleteAddress removes the destination address id from the account. Cloudflare disables the rules that forward to it, in every zone, and refuses while the address is some minutes old.
func (c *Client) DeleteAddress(ctx context.Context, accountID, id string) error {
	_, err := c.addresses.Delete(ctx, id, cfemail.AddressDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Scripts returns the account's Workers, by name.
func (c *Client) Scripts(ctx context.Context, accountID string) ([]Script, error) {
	var page struct {
		sdk.Status
		Result []struct {
			ID       string   `json:"id"`
			Handlers []string `json:"handlers"`
		} `json:"result"`
	}
	var resp *http.Response
	if _, err := c.scripts.List(ctx, cfworkers.ScriptListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Script, len(page.Result))
	for i, s := range page.Result {
		list[i] = Script{Name: s.ID, Email: len(s.Handlers) == 0 || slices.Contains(s.Handlers, "email")}
	}
	slices.SortFunc(list, func(a, b Script) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}
