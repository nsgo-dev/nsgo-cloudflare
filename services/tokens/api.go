// Package tokens shows and changes API tokens, the user's own and an account's: Client for a program's own use, View for an app's screen.
package tokens

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/accounts"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/user"
	"github.com/cloudflare/cloudflare-go/v7/zones"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Owner is whose tokens a request is about: the signed-in user's when AccountID is empty, else the account's, which outlive the people who made them.
type Owner struct{ AccountID string }

// User owns the tokens that act as the signed-in user.
var User = Owner{}

// path is where the owner's tokens are.
func (o Owner) path(rest ...string) string {
	base := "user/tokens"
	if o.AccountID != "" {
		base = "accounts/" + url.PathEscape(o.AccountID) + "/tokens"
	}
	for _, r := range rest {
		base += "/" + url.PathEscape(r)
	}
	return base
}

// Status is whether Cloudflare takes a token.
type Status string

const (
	Active   Status = "active"
	Disabled Status = "disabled"
	Expired  Status = "expired"
)

// Token is an API token without its value, which Cloudflare gives once, as Create and Roll return.
type Token struct {
	ID     string
	Name   string
	Status Status
	// Policies are what the token may do. A denial wins over what allows the same.
	Policies []Policy
	// Allow and Deny are the ranges of IP addresses requests may and may not come from, in CIDR notation; with neither they may come from anywhere.
	Allow, Deny []string
	// NotBefore and Expires bound when the token works, each zero for no bound.
	NotBefore, Expires time.Time
	// LastUsed is zero for a token never used.
	Created, Modified, LastUsed time.Time
	// Creator is the email address of who made an account's token, where Cloudflare knows it.
	Creator string
	// Provisioner is the kind of service that made an account's token, such as an OAuth client, and empty for one a person made.
	Provisioner string
	// Prefix and Suffix are the ends of the value, to tell tokens apart by. Those made before Cloudflare kept them have neither.
	Prefix, Suffix string

	// condition is what restricts the token as Cloudflare wrote it, so that an update sends back what Allow and Deny do not hold.
	condition map[string]json.RawMessage
}

// State is t's status at now: Cloudflare may still call a token active whose time has passed.
func (t Token) State(now time.Time) Status {
	if t.Status != Disabled && !t.Expires.IsZero() && !now.Before(t.Expires) {
		return Expired
	}
	return t.Status
}

// Policy allows, or with Deny denies, what its groups name on its resources.
type Policy struct {
	ID        string
	Deny      bool
	Groups    []Group
	Resources []Resource

	// raw is the original policy JSON, parsed lazily in MarshalJSON to preserve unknown fields.
	raw json.RawMessage
}

// Resource is something a policy is about, by Cloudflare's name for it: "com.cloudflare.api.account.zone.ID", or with a "*" for all of a kind.
type Resource struct {
	Name string
	// In is the resource Name is within, as an account that all zones are meant of; empty for most.
	In string
	// Access is "*", all Cloudflare documents, or else what it wrote.
	Access string
}

// Group is a permission group, such as "DNS Read", which works on resources of its scopes only.
type Group struct {
	ID, Name string
	// Scopes are the kinds of resource it is for. The groups of a token's policies come without.
	Scopes []string
}

// Client reads and changes API tokens.
type Client struct {
	s        *session.Session
	users    *user.TokenService
	accounts *accounts.TokenService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{s: s, users: user.NewTokenService(s.Options()...), accounts: accounts.NewTokenService(s.Options()...)}
}

// wire is a token as Cloudflare writes it. The SDK's own type reads a policy's resources as either plain or nested, and loses one of the two when a policy has both.
type wire struct {
	ID        string                     `json:"id"`
	Name      string                     `json:"name"`
	Status    Status                     `json:"status"`
	Policies  []json.RawMessage          `json:"policies"`
	Condition map[string]json.RawMessage `json:"condition"`
	NotBefore time.Time                  `json:"not_before"`
	Expires   time.Time                  `json:"expires_on"`
	Created   time.Time                  `json:"issued_on"`
	Modified  time.Time                  `json:"modified_on"`
	LastUsed  time.Time                  `json:"last_used_on"`
	Creator   string                     `json:"creator_email_at_creation"`
	Provider  string                     `json:"provisioner_type"`
	Prefix    string                     `json:"token_prefix"`
	Suffix    string                     `json:"token_suffix"`
	Value     string                     `json:"value"`
}

// ipKeys are the names of the IP restriction in a token's condition. Cloudflare's API reference has the first, its guide and its older clients the second.
var ipKeys = []string{"request_ip", "request.ip"}

type ranges struct {
	In    []string `json:"in,omitempty"`
	NotIn []string `json:"not_in,omitempty"`
}

func (w wire) token() (Token, error) {
	t := Token{ID: w.ID, Name: w.Name, Status: w.Status, NotBefore: w.NotBefore, Expires: w.Expires, Created: w.Created, Modified: w.Modified, LastUsed: w.LastUsed,
		Creator: w.Creator, Provisioner: w.Provider, Prefix: w.Prefix, Suffix: w.Suffix, condition: w.Condition}
	for _, key := range ipKeys {
		var ip ranges
		if raw, ok := w.Condition[key]; ok {
			if err := segjson.Unmarshal(raw, &ip); err != nil {
				return Token{}, err
			}
			t.Allow, t.Deny = append(t.Allow, ip.In...), append(t.Deny, ip.NotIn...)
		}
	}
	if len(w.Policies) > 0 {
		t.Policies = make([]Policy, len(w.Policies))
		for i, raw := range w.Policies {
			p, err := policyOf(raw)
			if err != nil {
				return Token{}, err
			}
			t.Policies[i] = p
		}
	}
	return t, nil
}

func policyOf(raw json.RawMessage) (Policy, error) {
	var known struct {
		ID     string `json:"id"`
		Effect string `json:"effect"`
		Groups []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"permission_groups"`
		Resources map[string]json.RawMessage `json:"resources"`
	}
	p := Policy{raw: raw}
	if _, err := segjson.Parse(raw, &known, segjson.DontCopyRawMessage); err != nil {
		return p, err
	}
	p.ID, p.Deny = known.ID, known.Effect == "deny"
	if len(known.Groups) > 0 {
		p.Groups = make([]Group, len(known.Groups))
		for i, g := range known.Groups {
			p.Groups[i] = Group{ID: g.ID, Name: g.Name}
		}
	}
	if len(known.Resources) > 0 {
		p.Resources = make([]Resource, 0, len(known.Resources))
		for name, raw := range known.Resources {
			var access string
			var within map[string]string
			switch {
			case segjson.Unmarshal(raw, &access) == nil:
				p.Resources = append(p.Resources, Resource{Name: name, Access: access})
			case segjson.Unmarshal(raw, &within) == nil && len(within) > 0:
				for inner, access := range within {
					p.Resources = append(p.Resources, Resource{Name: inner, In: name, Access: access})
				}
			default:
				p.Resources = append(p.Resources, Resource{Name: name, Access: string(raw)})
			}
		}
		if len(p.Resources) > 1 {
			slices.SortFunc(p.Resources, func(a, b Resource) int {
				return cmp.Or(strings.Compare(a.In, b.In), strings.Compare(a.Name, b.Name))
			})
		}
	}
	return p, nil
}

// extraFields decodes unknown fields from raw lazily so MarshalJSON and GrantOf preserve them.
func (p Policy) extraFields() map[string]json.RawMessage {
	if len(p.raw) == 0 {
		return nil
	}
	var all map[string]json.RawMessage
	if _, err := segjson.Parse(p.raw, &all, segjson.DontCopyRawMessage); err != nil {
		return nil
	}
	delete(all, "id")
	delete(all, "effect")
	delete(all, "permission_groups")
	delete(all, "resources")
	if len(all) == 0 {
		return nil
	}
	return all
}

// MarshalJSON writes p as Cloudflare takes it, without the ID, which each update gives anew.
func (p Policy) MarshalJSON() ([]byte, error) {
	out := map[string]any{"effect": "allow"}
	for k, v := range p.extraFields() {
		out[k] = v
	}
	if p.Deny {
		out["effect"] = "deny"
	}
	groups := make([]map[string]string, len(p.Groups))
	for i, g := range p.Groups {
		groups[i] = map[string]string{"id": g.ID}
	}
	resources := map[string]any{}
	for _, r := range p.Resources {
		access := any(r.Access)
		if strings.HasPrefix(r.Access, "{") || strings.HasPrefix(r.Access, "[") {
			access = json.RawMessage(r.Access)
		}
		if r.In == "" {
			resources[r.Name] = access
			continue
		}
		within, ok := resources[r.In].(map[string]any)
		if !ok {
			within = map[string]any{}
			resources[r.In] = within
		}
		within[r.Name] = access
	}
	out["permission_groups"], out["resources"] = groups, resources
	return segjson.Marshal(out)
}

// samePolicies reports whether a and b grant the same. Their order says nothing: Cloudflare gives a token's policies, and the groups of each, in another one from answer to answer.
func samePolicies(a, b []Policy) bool {
	written := func(policies []Policy) ([]string, bool) {
		list := make([]string, len(policies))
		for i, p := range policies {
			p.Groups = slices.SortedFunc(slices.Values(p.Groups), func(a, b Group) int { return strings.Compare(a.ID, b.ID) })
			data, err := segjson.Marshal(p)
			if err != nil {
				return nil, false
			}
			list[i] = string(data)
		}
		slices.Sort(list)
		return list, true
	}
	x, okX := written(a)
	y, okY := written(b)
	return okX && okY && slices.Equal(x, y)
}

// body is t as a request that replaces it. Cloudflare keeps what an update leaves out, so what t does not have is said.
func (t Token) body() map[string]any {
	out := map[string]any{"name": t.Name, "policies": t.Policies}
	if t.Policies == nil {
		out["policies"] = []Policy{}
	}
	for name, at := range map[string]time.Time{"not_before": t.NotBefore, "expires_on": t.Expires} {
		out[name] = nil
		if !at.IsZero() {
			out[name] = at.UTC().Truncate(time.Second)
		}
	}
	condition, key := map[string]any{}, ipKeys[0]
	for k, v := range t.condition {
		if slices.Contains(ipKeys, k) {
			key = k
			continue
		}
		condition[k] = v
	}
	if len(t.Allow)+len(t.Deny) > 0 {
		condition[key] = ranges{In: t.Allow, NotIn: t.Deny}
	}
	out["condition"] = condition
	return out
}

// pageSize is the most tokens Cloudflare gives at once.
const pageSize = 50

// List returns every token of owner, the expired ones Cloudflare still has among them, by name. A user only sees the account's tokens they made, unless they are a super administrator.
func (c *Client) List(ctx context.Context, owner Owner) ([]Token, error) {
	var list []Token
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []wire `json:"result"`
			Info   struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		var err error
		if owner == User {
			_, err = c.users.List(ctx, user.TokenListParams{Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(float64(pageSize)), IncludeExpired: sdk.Bool(true)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)
		} else {
			_, err = c.accounts.List(ctx, accounts.TokenListParams{AccountID: sdk.String(owner.AccountID), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(float64(pageSize)), IncludeExpired: sdk.Bool(true)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)
		}
		if err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]Token, 0, min(page.Info.TotalCount, 100000))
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
			t, err := w.token()
			if err != nil {
				return nil, err
			}
			list = append(list, t)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	slices.SortStableFunc(list, func(a, b Token) int {
		return cmp.Or(input.CompareFold(a.Name, b.Name), a.Created.Compare(b.Created))
	})
	return list, nil
}

// Get returns the token id.
func (c *Client) Get(ctx context.Context, owner Owner, id string) (Token, error) {
	var w wire
	if err := c.s.JSON(ctx, http.MethodGet, owner.path(id), nil, nil, &w); err != nil {
		return Token{}, err
	}
	return w.token()
}

// Create makes a token of t's name, policies, addresses and times, and returns it with its value, which Cloudflare never shows again.
func (c *Client) Create(ctx context.Context, owner Owner, t Token) (Token, string, error) {
	var w wire
	// Session.JSON sends a request once, so a lost answer does not make a second token.
	if err := c.s.JSON(ctx, http.MethodPost, owner.path(), nil, t.body(), &w); err != nil {
		return Token{}, "", err
	}
	made, err := w.token()
	return made, w.Value, err
}

// Update reads the token id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does what Token does not hold. An error of change saves nothing. Setting Status to Active or Disabled turns the token on or off. Cloudflare answers for an expired token as if it did not exist.
func (c *Client) Update(ctx context.Context, owner Owner, id string, change func(*Token) error) (Token, error) {
	t, err := c.Get(ctx, owner, id)
	if err != nil {
		return Token{}, err
	}
	if err := change(&t); err != nil {
		return Token{}, err
	}
	body := t.body()
	// Expired follows from the time, and is no status to ask for.
	body["status"] = Active
	if t.Status == Disabled {
		body["status"] = Disabled
	}
	var w wire
	if err := c.s.JSON(ctx, http.MethodPut, owner.path(id), nil, body, &w); err != nil {
		return Token{}, err
	}
	return w.token()
}

// Roll gives the token id a new value and returns it. The old one stops working at once, and Cloudflare never shows the new one again.
func (c *Client) Roll(ctx context.Context, owner Owner, id string) (string, error) {
	var value *string
	var err error
	if owner == User {
		value, err = c.users.Value.Update(ctx, id, session.Once())
	} else {
		value, err = c.accounts.Value.Update(ctx, id, accounts.TokenValueUpdateParams{AccountID: sdk.String(owner.AccountID)}, session.Once())
	}
	if err != nil {
		return "", err
	}
	if value == nil || *value == "" {
		return "", errors.New("Cloudflare rolled the token without giving its new value")
	}
	return *value, nil
}

// Delete removes the token id, which stops working at once.
func (c *Client) Delete(ctx context.Context, owner Owner, id string) error {
	var err error
	if owner == User {
		_, err = c.users.Delete(ctx, id)
	} else {
		_, err = c.accounts.Delete(ctx, id, accounts.TokenDeleteParams{AccountID: sdk.String(owner.AccountID)})
	}
	return session.Gone(err)
}

// Groups returns the permission groups a token of owner can have, by name, without those the session may not give.
func (c *Client) Groups(ctx context.Context, owner Owner) ([]Group, error) {
	var found []struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		Scopes     []string `json:"scopes"`
		Selectable *bool    `json:"is_selectable"`
	}
	if err := c.s.JSON(ctx, http.MethodGet, owner.path("permission_groups"), nil, nil, &found); err != nil {
		return nil, err
	}
	var list []Group
	for _, g := range found {
		if g.Selectable == nil || *g.Selectable {
			list = append(list, Group{ID: g.ID, Name: g.Name, Scopes: g.Scopes})
		}
	}
	slices.SortStableFunc(list, func(a, b Group) int { return input.CompareFold(a.Name, b.Name) })
	return list, nil
}

// refused reports whether err is Cloudflare's no, rather than a request that got no proper answer.
func refused(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && e.Status < http.StatusInternalServerError && e.Status != http.StatusTooManyRequests
}

// Own returns the ID of the token the session signs in with, the user's or the account's, and nothing for one signed in otherwise. An error leaves it unknown.
func (c *Client) Own(ctx context.Context, accountID string) (string, error) {
	mine, err := c.users.Verify(ctx)
	if err == nil {
		return mine.ID, nil
	}
	if !refused(err) {
		return "", err
	}
	theirs, err := c.accounts.Verify(ctx, accounts.TokenVerifyParams{AccountID: sdk.String(accountID)})
	if err == nil {
		return theirs.ID, nil
	}
	if !refused(err) {
		return "", err
	}
	return "", nil
}

// UserID returns the signed-in user's ID, which a policy on the user names. A token that may not read the user finds it in the user's tokens.
func (c *Client) UserID(ctx context.Context) (string, error) {
	var me struct {
		ID string `json:"id"`
	}
	err := c.s.JSON(ctx, http.MethodGet, "user", nil, nil, &me)
	if err == nil && me.ID != "" {
		return me.ID, nil
	}
	if err != nil && !refused(err) {
		return "", err
	}
	list, listErr := c.List(ctx, User)
	if listErr != nil {
		return "", cmp.Or(err, listErr)
	}
	for _, t := range list {
		for _, p := range t.Policies {
			for _, r := range p.Resources {
				if id, ok := strings.CutPrefix(r.Name, ScopeUser+"."); ok && id != "*" {
					return id, nil
				}
			}
		}
	}
	return "", cmp.Or(err, errors.New("Cloudflare did not say who the user is"))
}

// Place is an account or a zone to give a token.
type Place struct {
	ID, Name string
	// Account is the name of a zone's account.
	Account string
}

// Accounts returns the accounts the session reaches.
func (c *Client) Accounts(ctx context.Context) ([]Place, error) {
	found, err := c.s.Accounts(ctx)
	list := make([]Place, len(found))
	for i, a := range found {
		list[i] = Place{ID: a.ID, Name: a.Name}
	}
	return list, err
}

// Zones returns the zones of the account, or with no ID every zone the session reaches, by name.
func (c *Client) Zones(ctx context.Context, accountID string) ([]Place, error) {
	q := zones.ZoneListParams{PerPage: sdk.Float(50.0)}
	if accountID != "" {
		q.Account.Value, q.Account.Present = zones.ZoneListParamsAccount{ID: sdk.String(accountID)}, true
	}
	svc := zones.NewZoneService(c.s.Options()...)
	var list []Place
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		q.Page = sdk.Float(float64(pageNum))
		var page struct {
			sdk.Status
			Result []struct {
				ID      string `json:"id"`
				Name    string `json:"name"`
				Account struct {
					Name string `json:"name"`
				} `json:"account"`
			} `json:"result"`
			Info struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := svc.List(ctx, q, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]Place, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for _, z := range page.Result {
			if seen != nil {
				if _, dup := seen[z.ID]; dup {
					continue
				}
				seen[z.ID] = struct{}{}
			}
			list = append(list, Place{ID: z.ID, Name: z.Name, Account: z.Account.Name})
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Place{}
	}
	slices.SortStableFunc(list, func(a, b Place) int { return strings.Compare(a.Name, b.Name) })
	return list, nil
}

// Zone returns one zone.
func (c *Client) Zone(ctx context.Context, id string) (Place, error) {
	z, err := zones.NewZoneService(c.s.Options()...).Get(ctx, zones.ZoneGetParams{ZoneID: sdk.String(id)})
	if err != nil {
		return Place{}, err
	}
	return Place{ID: z.ID, Name: z.Name, Account: z.Account.Name}, nil
}
