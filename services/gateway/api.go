// Package gateway shows and changes an account's Zero Trust Gateway: the policies that decide what its DNS queries are answered with, the DNS locations devices and networks ask from, and the lists policies draw on. Policies for network and HTTP traffic list, and switch on and off. Client is for a program's own use, View for an app's screen.
package gateway

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/order"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The kinds of traffic a policy is about. Cloudflare has more, such as "egress", which list and nothing else.
const (
	DNS     = "dns"
	Network = "l4"
	HTTP    = "http"
)

// The actions of a DNS policy. Those of the other kinds have names of their own, such as "do_not_inspect".
const (
	Allow = "allow"
	Block = "block"
	// Override answers with Policy.OverrideHost or Policy.OverrideIPs.
	Override = "override"
	// SafeSearch and YouTube answer with the search engines' and YouTube's restricted addresses.
	SafeSearch = "safesearch"
	YouTube    = "ytrestricted"
)

// Policy says what happens to the traffic it matches. The first one that matches decides, and what none matches goes through.
type Policy struct {
	ID, Name, Description string
	// Kind is DNS, Network, HTTP or another of Cloudflare's names.
	Kind    string
	Action  string
	Enabled bool
	// Precedence orders the policies of a kind, the lowest first. AddPolicy leaves it to Cloudflare, which puts a new one last, and MovePolicy changes it.
	Precedence int64
	// Traffic is the expression that says what the policy matches, which ParseMatch reads and Match.Expression writes. Identity and Posture are the ones about who asks and from which device. An empty one matches all.
	Traffic, Identity, Posture string
	// BlockPage has a Block answer with the account's block page, and BlockReason is what it says.
	BlockPage   bool
	BlockReason string
	// OverrideHost or OverrideIPs, never both, are what an Override answers with.
	OverrideHost string
	OverrideIPs  []string
	// ReadOnly is a policy another account shares with this one. Those run first, and nobody changes them here.
	ReadOnly bool
	// Warning is what Cloudflare says is wrong with it, usually nothing.
	Warning string
	// Expires is when Cloudflare switches it off, zero for never. Expired says that it did.
	Expires          time.Time
	Expired          bool
	Created, Updated time.Time
	fields           fields
	raw              json.RawMessage
}

func (p Policy) rawFields() fields {
	if p.fields != nil {
		return p.fields
	}
	if len(p.raw) == 0 {
		return nil
	}
	var f fields
	_ = segjson.Unmarshal(p.raw, &f)
	return f
}

// answered are the fields of a policy that are Cloudflare's own to set.
var answered = []string{"id", "created_at", "updated_at", "deleted_at", "version", "warning_status", "source_account", "read_only", "sharable"}

// shownPolicy are the other fields Policy holds, and shownRule those of its rule_settings.
var (
	shownPolicy = []string{"name", "description", "filters", "action", "enabled", "precedence", "traffic", "identity", "device_posture", "expiration", "rule_settings"}
	shownRule   = []string{"block_page_enabled", "block_reason", "override_host", "override_ips"}
)

// anyAction are the rule_settings that mean the same whatever the action is. The others go when the action changes.
var anyAction = []string{"allow_child_bypass", "bypass_parent_rule", "ignore_cname_category_matches", "ip_categories", "ip_indicator_feeds"}

// Settings returns what Policy has no field for, such as its schedule, by name. UpdatePolicy keeps them.
func (p Policy) Settings() []Setting {
	f := p.rawFields()
	return append(f.Settings("", slices.Concat(answered, shownPolicy)...), f.Object("rule_settings").Settings("", shownRule...)...)
}

type wirePolicy struct {
	ID            string    `json:"id"`
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	Filters       []string  `json:"filters"`
	Action        string    `json:"action"`
	Enabled       bool      `json:"enabled"`
	Precedence    int64     `json:"precedence"`
	Traffic       string    `json:"traffic"`
	Identity      string    `json:"identity"`
	DevicePosture string    `json:"device_posture"`
	ReadOnly      bool      `json:"read_only"`
	WarningStatus string    `json:"warning_status"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	Expiration    struct {
		ExpiresAt time.Time `json:"expires_at"`
		Expired   bool      `json:"expired"`
	} `json:"expiration"`
	RuleSettings struct {
		BlockPageEnabled bool     `json:"block_page_enabled"`
		BlockReason      string   `json:"block_reason"`
		OverrideHost     string   `json:"override_host"`
		OverrideIPs      []string `json:"override_ips"`
	} `json:"rule_settings"`
}

func policyOfRaw(raw json.RawMessage) Policy {
	var w wirePolicy
	_ = segjson.Unmarshal(raw, &w)
	p := Policy{
		ID: w.ID, Name: w.Name, Description: w.Description, Action: w.Action, Enabled: w.Enabled,
		Precedence: w.Precedence, Traffic: w.Traffic, Identity: w.Identity, Posture: w.DevicePosture,
		BlockPage: w.RuleSettings.BlockPageEnabled, BlockReason: w.RuleSettings.BlockReason,
		OverrideHost: w.RuleSettings.OverrideHost, OverrideIPs: w.RuleSettings.OverrideIPs,
		ReadOnly: w.ReadOnly, Warning: w.WarningStatus,
		Expires: w.Expiration.ExpiresAt, Expired: w.Expiration.Expired,
		Created: w.CreatedAt, Updated: w.UpdatedAt, raw: raw,
	}
	if len(w.Filters) > 0 {
		p.Kind = w.Filters[0]
	}
	return p
}

func policyOf(f fields) Policy {
	p := Policy{fields: f, ID: f.Text("id"), Name: f.Text("name"), Description: f.Text("description"), Action: f.Text("action"), Enabled: f.Flag("enabled"), Traffic: f.Text("traffic"), Identity: f.Text("identity"), Posture: f.Text("device_posture"),
		ReadOnly: f.Flag("read_only"), Warning: f.Text("warning_status"), Created: f.Time("created_at"), Updated: f.Time("updated_at")}
	f.Get("precedence", &p.Precedence)
	var kinds []string
	if f.Get("filters", &kinds); len(kinds) > 0 {
		p.Kind = kinds[0]
	}
	expiration := f.Object("expiration")
	p.Expires, p.Expired = expiration.Time("expires_at"), expiration.Flag("expired")
	rule := f.Object("rule_settings")
	p.BlockPage, p.BlockReason, p.OverrideHost = rule.Flag("block_page_enabled"), rule.Text("block_reason"), rule.Text("override_host")
	rule.Get("override_ips", &p.OverrideIPs)
	return p
}

// body is p as Cloudflare takes it.
func (p Policy) body() fields {
	orig := p.rawFields()
	f := orig.Writable(answered...)
	f.Set("name", p.Name)
	f.Set("action", p.Action)
	f.Set("enabled", p.Enabled)
	if f["filters"] == nil {
		f.Set("filters", []string{p.Kind})
	}
	f.SetOrDrop("description", p.Description)
	f.SetOrDrop("traffic", p.Traffic)
	f.SetOrDrop("identity", p.Identity)
	f.SetOrDrop("device_posture", p.Posture)
	if expiration := f.Object("expiration"); expiration != nil {
		delete(expiration, "expired")
		f.Set("expiration", expiration)
	}
	rule := f.Object("rule_settings")
	if rule == nil {
		rule = fields{}
	}
	if p.Action != orig.Text("action") {
		for name := range rule {
			if !slices.Contains(anyAction, name) {
				delete(rule, name)
			}
		}
	}
	switch p.Action {
	case Block:
		if _, had := rule["block_page_enabled"]; had || p.BlockPage {
			rule.Set("block_page_enabled", p.BlockPage)
		}
		rule.SetOrDrop("block_reason", p.BlockReason)
	case Override:
		rule.SetOrDrop("override_host", p.OverrideHost)
		delete(rule, "override_ips")
		if len(p.OverrideIPs) > 0 {
			rule.Set("override_ips", p.OverrideIPs)
		}
	}
	delete(f, "rule_settings")
	if len(rule) > 0 {
		f.Set("rule_settings", rule)
	}
	return f
}

// Client reads and changes the Gateway settings of accounts.
type Client struct {
	session    *session.Session
	rules      *zero_trust.GatewayRuleService
	lists      *zero_trust.GatewayListService
	items      *zero_trust.GatewayListItemService
	locations  *zero_trust.GatewayLocationService
	categories *zero_trust.GatewayCategoryService
	apps       *zero_trust.GatewayAppTypeService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	o := s.Options()
	return &Client{session: s, rules: zero_trust.NewGatewayRuleService(o...), lists: zero_trust.NewGatewayListService(o...), items: zero_trust.NewGatewayListItemService(o...), locations: zero_trust.NewGatewayLocationService(o...),
		categories: zero_trust.NewGatewayCategoryService(o...), apps: zero_trust.NewGatewayAppTypeService(o...)}
}

// inOrder puts policies in the order they run within a kind.
func inOrder(list []Policy) []Policy {
	slices.SortStableFunc(list, func(a, b Policy) int {
		if a.ReadOnly != b.ReadOnly {
			if a.ReadOnly {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Precedence, b.Precedence)
	})
	return list
}

// OfKind is the policies of list that are of kind, in the same order.
func OfKind(list []Policy, kind string) []Policy {
	return slices.DeleteFunc(slices.Clone(list), func(p Policy) bool { return p.Kind != kind })
}

// Policies returns the account's policies of every kind, each kind in the order it runs in.
func (c *Client) Policies(ctx context.Context, accountID string) ([]Policy, error) {
	var page struct {
		sdk.Status
		Result []json.RawMessage `json:"result"`
	}
	var resp *http.Response
	if _, err := c.rules.List(ctx, zero_trust.GatewayRuleListParams{AccountID: sdk.String(accountID)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
		return nil, err
	}
	if err := session.Read(resp, &page); err != nil {
		return nil, err
	}
	list := make([]Policy, len(page.Result))
	for i, raw := range page.Result {
		list[i] = policyOfRaw(raw)
	}
	return inOrder(list), nil
}

// Policy returns the policy id.
func (c *Client) Policy(ctx context.Context, accountID, id string) (Policy, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "rules", id), nil, nil, &f); err != nil {
		return Policy{}, err
	}
	return policyOf(f), nil
}

// AddPolicy adds a DNS policy after the ones there are.
func (c *Client) AddPolicy(ctx context.Context, accountID string, p Policy) (Policy, error) {
	p.Kind, p.fields, p.raw = DNS, nil, nil
	var f fields
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "rules"), nil, p.body(), &f); err != nil {
		return Policy{}, err
	}
	return policyOf(f), nil
}

// ErrReadOnly is a change to a policy another account shares.
var ErrReadOnly = errors.New("gateway: another account shares this policy, which only it can change")

// UpdatePolicy reads the policy id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does every setting Policy does not hold. An error of change saves nothing.
func (c *Client) UpdatePolicy(ctx context.Context, accountID, id string, change func(*Policy) error) (Policy, error) {
	p, err := c.Policy(ctx, accountID, id)
	if err != nil {
		return Policy{}, err
	}
	if p.ReadOnly {
		return Policy{}, ErrReadOnly
	}
	at := p.Precedence
	if err := change(&p); err != nil {
		return Policy{}, err
	}
	body := p.body()
	if p.Precedence != at {
		body.Set("precedence", p.Precedence)
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "rules", id), nil, body, &f); err != nil {
		return Policy{}, err
	}
	return policyOf(f), nil
}

// EnablePolicy switches the policy id, of any kind, on or off.
func (c *Client) EnablePolicy(ctx context.Context, accountID, id string, on bool) (Policy, error) {
	return c.UpdatePolicy(ctx, accountID, id, func(p *Policy) error { p.Enabled = on; return nil })
}

// MovePolicy puts the policy id before the one called before, or last when that is empty, among those of its kind, and returns all of the account's policies as they then are. Usually that is one request. Where Cloudflare has no number free between two neighbours, those after the place move up first, one by one, which keeps the order all along.
func (c *Client) MovePolicy(ctx context.Context, accountID, id, before string) ([]Policy, error) {
	list, err := c.Policies(ctx, accountID)
	if err != nil {
		return nil, err
	}
	at := slices.IndexFunc(list, func(p Policy) bool { return p.ID == id })
	if at < 0 {
		return nil, fmt.Errorf("gateway: there is no policy %s", id)
	}
	if list[at].ReadOnly {
		return nil, ErrReadOnly
	}
	// The kinds share their numbers.
	var movable, others []order.Item
	for _, p := range list {
		if o := (order.Item{ID: p.ID, At: p.Precedence}); p.Kind == list[at].Kind && !p.ReadOnly {
			movable = append(movable, o)
		} else {
			others = append(others, o)
		}
	}
	steps, err := order.Moves(movable, others, id, before, step)
	if err != nil {
		return nil, fmt.Errorf("gateway: %w", err)
	}
	for _, s := range steps {
		now, err := c.UpdatePolicy(ctx, accountID, s.ID, func(p *Policy) error { p.Precedence = s.At; return nil })
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(list, func(p Policy) bool { return p.ID == s.ID })
		list[i] = now
	}
	return inOrder(list), nil
}

// step is the room left after the last policy, as Cloudflare leaves it.
const step = 1000

// DeletePolicy removes the policy id.
func (c *Client) DeletePolicy(ctx context.Context, accountID, id string) error {
	_, err := c.rules.Delete(ctx, id, zero_trust.GatewayRuleDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}
