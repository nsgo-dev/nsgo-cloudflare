package access

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/zero_trust"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"
	"github.com/tidwall/pretty"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The kinds of rules NewRule makes, by Cloudflare's names. There are more, such as "auth_method", which Rule shows and changes keep.
const (
	// Email is an address, EmailDomain what comes after its @.
	Email       = "email"
	EmailDomain = "email_domain"
	Everyone    = "everyone"
	// IP is an address or a range in CIDR notation, Country a code of two letters.
	IP      = "ip"
	Country = "geo"
	// InGroup, WithToken and LoggedInWith hold the ID of a Group, a ServiceToken and a LoginMethod.
	InGroup      = "group"
	WithToken    = "service_token"
	AnyToken     = "any_valid_service_token"
	LoggedInWith = "login_method"
	// InGitHub is a GitHub organization such as "acme", or a team of it as in "acme/platform", and InWorkspace the address of a Google Workspace group. Both are about those who sign in with Rule.Method.
	InGitHub    = "github-organization"
	InWorkspace = "gsuite"
	// OnEmailList and OnIPList hold the ID of a List, WithPosture that of a Posture.
	OnEmailList = "email_list"
	OnIPList    = "ip_list"
	WithPosture = "device_posture"
)

// valueName is the field that holds a rule's value, by kind; empty for a kind without one.
var valueName = map[string]string{Email: "email", EmailDomain: "domain", Everyone: "", IP: "ip", Country: "country_code", InGroup: "id", WithToken: "token_id", AnyToken: "", LoggedInWith: "id",
	InGitHub: "name", InWorkspace: "email", OnEmailList: "id", OnIPList: "id", WithPosture: "integration_uid"}

// methodOf is the type of login method a kind of rule is about, for those that are about one.
var methodOf = map[string]string{InGitHub: GitHub, InWorkspace: GoogleWorkspace}

// Rule is something true of a visitor.
type Rule struct {
	Kind string
	// Value is what the rule compares with, or for a kind that is not Known what Cloudflare keeps, as JSON.
	Value string
	// Method is the ID of the login method an InGitHub or InWorkspace rule is about.
	Method string
	// raw is the rule as it came, nil for a new one.
	raw json.RawMessage
}

// NewRule returns a rule of one of the kinds above. InGitHub and InWorkspace take a Method too.
func NewRule(kind, value string) Rule { return Rule{Kind: kind, Value: value} }

// Known reports whether NewRule makes rules of r's kind and form.
func (r Rule) Known() bool {
	name, ok := valueName[r.Kind]
	return ok && (name == "" || !strings.HasPrefix(r.Value, "{"))
}

// Valid reports whether Cloudflare can take a rule of r's kind with its value.
func (r Rule) Valid() bool {
	switch r.Kind {
	case Email:
		return isEmail(r.Value)
	case InWorkspace:
		return isEmail(r.Value) && r.Method != ""
	case InGitHub:
		org, team, ok := strings.Cut(r.Value, "/")
		// A team can have spaces in its name, an organization has letters, digits and hyphens.
		return org != "" && ok == (team != "") && !strings.ContainsAny(org, " \t@:.") && team == strings.TrimSpace(team) && !strings.Contains(team, "/") && r.Method != ""
	case EmailDomain:
		return isDomain(r.Value)
	case IP:
		if _, err := netip.ParseAddr(r.Value); err == nil {
			return true
		}
		_, err := netip.ParsePrefix(r.Value)
		return err == nil
	case Country:
		return len(r.Value) == 2 && strings.IndexFunc(r.Value, func(c rune) bool { return (c < 'A' || c > 'Z') && (c < '0' || c > '9') }) < 0
	case Everyone, AnyToken:
		return true
	}
	return r.Value != "" || r.raw != nil
}

// names reports whether r is about what has this ID.
func (r Rule) names(id string) bool { return r.Method == id || strings.Contains(r.Value, id) }

func isEmail(text string) bool {
	name, domain, ok := strings.Cut(text, "@")
	return ok && name != "" && isDomain(domain)
}

func isDomain(name string) bool {
	return strings.Contains(name, ".") && !strings.HasPrefix(name, ".") && !strings.HasSuffix(name, ".") && !strings.Contains(name, "..") && !strings.ContainsAny(name, " \t/@:,*")
}

func ruleOf(raw json.RawMessage) Rule {
	if parsed := gjson.ParseBytes(raw); parsed.IsObject() {
		var kind string
		var val gjson.Result
		count := 0
		parsed.ForEach(func(k, v gjson.Result) bool {
			count++
			if count == 1 {
				kind, val = k.Str, v
				return true
			}
			return false
		})
		if count == 1 {
			if _, known := valueName[kind]; known && val.IsObject() {
				if value, method, ok := partsOfResult(kind, val); ok {
					return Rule{Kind: kind, Value: value, Method: method, raw: raw}
				}
			}
			return Rule{Kind: kind, Value: compact([]byte(val.Raw)), raw: raw}
		}
	}
	var kinds fields
	_ = segjson.Unmarshal(raw, &kinds)
	names := slices.Sorted(maps.Keys(kinds))
	if len(names) != 1 {
		// No rule Cloudflare documents has two kinds, but losing half of one would open a door.
		return Rule{Kind: strings.Join(names, " "), Value: compact(raw), raw: raw}
	}
	r := Rule{Kind: names[0], Value: compact(kinds[names[0]]), raw: raw}
	if _, known := valueName[r.Kind]; !known {
		return r
	}
	var inner map[string]any
	_ = segjson.Unmarshal(kinds[r.Kind], &inner)
	if value, method, ok := partsOf(r.Kind, inner); ok {
		r.Value, r.Method = value, method
	}
	return r
}

func partsOfResult(kind string, inner gjson.Result) (value, method string, ok bool) {
	name := valueName[kind]
	needMethod := methodOf[kind] != ""
	var gotVal, gotMethod, hasTeam bool
	var team string
	valid := true
	inner.ForEach(func(k, v gjson.Result) bool {
		key := k.Str
		switch {
		case name != "" && key == name:
			if v.Type != gjson.String {
				valid = false
				return false
			}
			value, gotVal = v.Str, true
		case needMethod && key == "identity_provider_id":
			if v.Type != gjson.String || v.Str == "" {
				valid = false
				return false
			}
			method, gotMethod = v.Str, true
		case kind == InGitHub && key == "team":
			if v.Type != gjson.String && v.Type != gjson.Null {
				valid = false
				return false
			}
			team, hasTeam = v.Str, true
		case kind == WithPosture && key == "account_id":
			// The account goes without saying.
		default:
			valid = false
			return false
		}
		return true
	})
	if !valid {
		return "", "", false
	}
	if name == "" {
		return "", "", true
	}
	if !gotVal || (needMethod && !gotMethod) {
		return "", "", false
	}
	if kind == InGitHub && hasTeam {
		if strings.Contains(value, "/") || strings.Contains(team, "/") {
			return "", "", false
		}
		if team != "" {
			value += "/" + team
		}
	}
	return value, method, true
}

// partsOf reads the inside of a rule of a kind NewRule makes, and reports false when it says more than Rule holds.
func partsOf(kind string, inner map[string]any) (value, method string, ok bool) {
	name, left := valueName[kind], len(inner)
	if name == "" {
		return "", "", left == 0
	}
	value, ok = inner[name].(string)
	left--
	if ok && methodOf[kind] != "" {
		method, _ = inner["identity_provider_id"].(string)
		ok = method != ""
		left--
	}
	switch kind {
	case InGitHub:
		if team, has := inner["team"]; has {
			left--
			text, isText := team.(string)
			ok = ok && (isText || team == nil) && !strings.Contains(value+text, "/")
			if text != "" {
				value += "/" + text
			}
		}
	case WithPosture:
		// The account goes without saying.
		if _, has := inner["account_id"]; has {
			left--
		}
	}
	return value, method, ok && left == 0
}

func compact(raw json.RawMessage) string {
	if !gjson.ValidBytes(raw) {
		return string(raw)
	}
	return string(pretty.Ugly(raw))
}

// MarshalJSON writes r as Cloudflare takes it, unchanged when it came from there.
func (r Rule) MarshalJSON() ([]byte, error) {
	if r.raw != nil {
		return r.raw, nil
	}
	inner := map[string]string{}
	if name := valueName[r.Kind]; name != "" {
		inner[name] = r.Value
	}
	if r.Method != "" {
		inner["identity_provider_id"] = r.Method
	}
	if org, team, ok := strings.Cut(r.Value, "/"); r.Kind == InGitHub && ok {
		inner["name"], inner["team"] = org, team
	}
	return segjson.Marshal(map[string]any{r.Kind: inner})
}

func (f fields) rules(name string) []Rule {
	var raws []json.RawMessage
	f.get(name, &raws)
	if len(raws) == 0 {
		return nil
	}
	list := make([]Rule, len(raws))
	for i, raw := range raws {
		list[i] = ruleOf(raw)
	}
	return list
}

// Rules say who something is about: a visitor for whom at least one of Include is true, all of Require are and none of Exclude is.
type Rules struct {
	Include, Require, Exclude []Rule
}

func rulesOf(f fields) Rules {
	return Rules{Include: f.rules("include"), Require: f.rules("require"), Exclude: f.rules("exclude")}
}

func (r Rules) write(f fields) {
	f.set("include", append([]Rule{}, r.Include...))
	f.set("require", append([]Rule{}, r.Require...))
	f.set("exclude", append([]Rule{}, r.Exclude...))
}

// What a policy does with the visitors its rules are about.
const (
	// Allow lets them in once they signed in, Block turns them away.
	Allow = "allow"
	Block = "deny"
	// Bypass lets them through without Access, and without a trace in its log.
	Bypass = "bypass"
	// ServiceAuth lets programs in that show a service token or a certificate, without signing in.
	ServiceAuth = "non_identity"
)

// Policy lets visitors into applications, or keeps them out.
type Policy struct {
	ID, Name string
	// Action is Allow, Block, Bypass or ServiceAuth.
	Action string
	Rules
	// Session is how long a sign-in through the policy lasts, empty for the application's.
	Session string
	// Apps is how many applications use the policy; an App's own policies do not say.
	Apps int
	// Precedence is the policy's place in the application it came with, the lowest first.
	Precedence       int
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

var shownPolicy = []string{"id", "uid", "account_id", "name", "decision", "include", "require", "exclude", "session_duration", "app_count", "precedence", "reusable", "created_at", "updated_at"}

// Settings returns what Policy has no field for, such as who approves a request, by name. UpdatePolicy keeps them.
func (p Policy) Settings() []Setting { return p.rawFields().settings(shownPolicy...) }

type wirePolicy struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Decision        string            `json:"decision"`
	SessionDuration string            `json:"session_duration"`
	AppCount        int               `json:"app_count"`
	Precedence      int               `json:"precedence"`
	Include         []json.RawMessage `json:"include"`
	Require         []json.RawMessage `json:"require"`
	Exclude         []json.RawMessage `json:"exclude"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

func decodeRuleSlice(raws []json.RawMessage) []Rule {
	if len(raws) == 0 {
		return nil
	}
	list := make([]Rule, len(raws))
	for i, raw := range raws {
		list[i] = ruleOf(raw)
	}
	return list
}

func policyOfRaw(raw json.RawMessage) Policy {
	var w wirePolicy
	_, _ = segjson.Parse(raw, &w, segjson.DontCopyRawMessage)
	return Policy{
		ID:         w.ID,
		Name:       w.Name,
		Action:     w.Decision,
		Rules:      Rules{Include: decodeRuleSlice(w.Include), Require: decodeRuleSlice(w.Require), Exclude: decodeRuleSlice(w.Exclude)},
		Session:    w.SessionDuration,
		Apps:       w.AppCount,
		Precedence: w.Precedence,
		Created:    w.CreatedAt,
		Updated:    w.UpdatedAt,
		raw:        raw,
	}
}

func policyOf(f fields) Policy {
	return Policy{
		ID:         f.text("id"),
		Name:       f.text("name"),
		Action:     f.text("decision"),
		Rules:      rulesOf(f),
		Session:    f.text("session_duration"),
		Apps:       f.integer("app_count"),
		Precedence: f.integer("precedence"),
		Created:    f.time("created_at"),
		Updated:    f.time("updated_at"),
		fields:     f,
	}
}

func (p Policy) body() fields {
	f := p.rawFields().writable("id", "uid", "account_id", "app_count", "precedence", "reusable", "created_at", "updated_at")
	f.set("name", p.Name)
	f.set("decision", p.Action)
	f.setOrDrop("session_duration", p.Session)
	p.write(f)
	return f
}

// Group is a set of rules under a name, for policies to refer to.
type Group struct {
	ID, Name string
	Rules
	Created, Updated time.Time
	fields           fields
}

func groupOf(f fields) Group {
	return Group{
		ID:      f.text("id"),
		Name:    f.text("name"),
		Rules:   rulesOf(f),
		Created: f.time("created_at"),
		Updated: f.time("updated_at"),
		fields:  f,
	}
}

func (g Group) body() fields {
	f := g.fields.writable("id", "uid", "created_at", "updated_at")
	// It is a flag in a request, but documented as rules in an answer.
	var flag bool
	if segjson.Unmarshal(f["is_default"], &flag) != nil {
		delete(f, "is_default")
	}
	f.set("name", g.Name)
	g.write(f)
	return f
}

// Policies returns the account's reusable policies by name.
func (c *Client) Policies(ctx context.Context, accountID string) ([]Policy, error) {
	var list []Policy
	var seen map[string]struct{}
	for pageNum := int64(1); ; pageNum++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var resp *http.Response
		if _, err := c.policies.List(ctx, zero_trust.AccessPolicyListParams{AccountID: sdk.String(accountID), Page: sdk.Int(pageNum), PerPage: sdk.Int(int64(pageSize))}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		var page struct {
			sdk.Status
			Result []json.RawMessage `json:"result"`
			Info   struct {
				TotalCount int   `json:"total_count"`
				TotalPages int64 `json:"total_pages"`
			} `json:"result_info"`
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]Policy, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for _, raw := range page.Result {
			p := policyOfRaw(raw)
			if seen != nil {
				if _, dup := seen[p.ID]; dup {
					continue
				}
				seen[p.ID] = struct{}{}
			}
			list = append(list, p)
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []Policy{}
	}
	return byName(list, func(p Policy) string { return p.Name }), nil
}

// Policy returns the reusable policy id.
func (c *Client) Policy(ctx context.Context, accountID, id string) (Policy, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "policies", id), nil, nil, &f); err != nil {
		return Policy{}, err
	}
	return policyOf(f), nil
}

// CreatePolicy adds a reusable policy.
func (c *Client) CreatePolicy(ctx context.Context, accountID string, p Policy) (Policy, error) {
	p.fields, p.raw = nil, nil
	var f fields
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "policies"), nil, p.body(), &f); err != nil {
		return Policy{}, err
	}
	return policyOf(f), nil
}

// UpdatePolicy reads the reusable policy id again, has change edit it and saves the result for every application that uses it, so what was changed elsewhere in the meantime stays, as does every setting Policy does not hold. An error of change saves nothing.
func (c *Client) UpdatePolicy(ctx context.Context, accountID, id string, change func(*Policy) error) (Policy, error) {
	p, err := c.Policy(ctx, accountID, id)
	if err != nil {
		return Policy{}, err
	}
	if err := change(&p); err != nil {
		return Policy{}, err
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "policies", id), nil, p.body(), &f); err != nil {
		return Policy{}, err
	}
	return policyOf(f), nil
}

// DeletePolicy removes the reusable policy id.
func (c *Client) DeletePolicy(ctx context.Context, accountID, id string) error {
	_, err := c.policies.Delete(ctx, id, zero_trust.AccessPolicyDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}

// Groups returns the account's Access groups by name.
func (c *Client) Groups(ctx context.Context, accountID string) ([]Group, error) {
	found, err := allFields(ctx, func(page int64) (*http.Response, error) {
		var resp *http.Response
		_, err := c.groups.List(ctx, zero_trust.AccessGroupListParams{AccountID: sdk.String(accountID), Page: sdk.Int(page), PerPage: sdk.Int(int64(pageSize))}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal)
		return resp, err
	})
	if err != nil {
		return nil, err
	}
	list := make([]Group, len(found))
	for i, f := range found {
		list[i] = groupOf(f)
	}
	return byName(list, func(g Group) string { return g.Name }), nil
}

// Group returns the Access group id.
func (c *Client) Group(ctx context.Context, accountID, id string) (Group, error) {
	var f fields
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID, "groups", id), nil, nil, &f); err != nil {
		return Group{}, err
	}
	return groupOf(f), nil
}

// CreateGroup adds an Access group.
func (c *Client) CreateGroup(ctx context.Context, accountID string, g Group) (Group, error) {
	g.fields = nil
	var f fields
	if err := c.session.JSON(ctx, http.MethodPost, path(accountID, "groups"), nil, g.body(), &f); err != nil {
		return Group{}, err
	}
	return groupOf(f), nil
}

// UpdateGroup is UpdatePolicy for the Access group id.
func (c *Client) UpdateGroup(ctx context.Context, accountID, id string, change func(*Group) error) (Group, error) {
	g, err := c.Group(ctx, accountID, id)
	if err != nil {
		return Group{}, err
	}
	if err := change(&g); err != nil {
		return Group{}, err
	}
	var f fields
	if err := c.session.JSON(ctx, http.MethodPut, path(accountID, "groups", id), nil, g.body(), &f); err != nil {
		return Group{}, err
	}
	return groupOf(f), nil
}

// DeleteGroup removes the Access group id.
func (c *Client) DeleteGroup(ctx context.Context, accountID, id string) error {
	_, err := c.groups.Delete(ctx, id, zero_trust.AccessGroupDeleteParams{AccountID: sdk.String(accountID)})
	return session.Gone(err)
}
