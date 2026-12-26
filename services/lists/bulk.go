package lists

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The fields a bulk redirect rule can look up in its list.
const (
	// FullURI is the request's URL after the zone's URL normalization.
	FullURI = "http.request.full_uri"
	// RawFullURI is the URL as the visitor sent it.
	RawFullURI = "raw." + FullURI
)

const (
	phase    = "http_request_redirect"
	redirect = "redirect"
)

// Rule is a bulk redirect rule, which turns a list of redirects on for all the account's domains.
type Rule struct {
	ID          string
	Description string
	// Expression is what the rule matches, in Cloudflare's rules language: that the URL is on List, and what else it asks.
	Expression string
	Enabled    bool
	// List is the name of the rule's list, empty for a rule that redirects in another way.
	List string
	// Key is FullURI or RawFullURI, the same as Expression looks for on the list.
	Key      string
	Modified time.Time
	// fields are the rule as Cloudflare keeps it, with what Rule does not show.
	fields map[string]json.RawMessage
}

// RuleFor is a new rule that turns on all the redirects of the list called name.
func RuleFor(name string) Rule {
	return Rule{Description: name, Expression: List{Name: name, Kind: Redirects}.Expression(), Enabled: true, List: name, Key: FullURI}
}

// Ruleset is the account's bulk redirect rules, of which the first that matches a request redirects it.
type Ruleset struct {
	// ID is empty for an account that never had such a rule.
	ID    string
	Rules []Rule
}

func object(raw json.RawMessage) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	_ = json.Unmarshal(raw, &m)
	if m == nil {
		return map[string]json.RawMessage{}
	}
	return m
}

func encode(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func ruleOf(fields map[string]json.RawMessage) Rule {
	r := Rule{Enabled: true, fields: fields}
	for name, to := range map[string]any{"id": &r.ID, "description": &r.Description, "expression": &r.Expression, "enabled": &r.Enabled, "last_updated": &r.Modified} {
		_ = json.Unmarshal(fields[name], to)
	}
	from := object(object(fields["action_parameters"])["from_list"])
	_ = json.Unmarshal(from["name"], &r.List)
	_ = json.Unmarshal(from["key"], &r.Key)
	return r
}

// body is r as Cloudflare takes it, from before, the rule as it was. A change replaces the whole rule, so every part that Rule does not show goes back as it came.
func (r Rule) body(before Rule) map[string]json.RawMessage {
	fields := maps.Clone(before.fields)
	if fields == nil {
		fields = map[string]json.RawMessage{"action": encode(redirect)}
	}
	for _, name := range []string{"id", "version", "last_updated", "categories"} {
		delete(fields, name)
	}
	fields["description"], fields["expression"], fields["enabled"] = encode(r.Description), encode(r.Expression), encode(r.Enabled)
	if r.List != before.List || r.Key != before.Key {
		params := object(fields["action_parameters"])
		from := object(params["from_list"])
		from["name"], from["key"] = encode(r.List), encode(r.Key)
		params["from_list"] = encode(from)
		fields["action_parameters"] = encode(params)
	}
	return fields
}

// rulesets sends a request about the account's rulesets, path under them, and reads the ruleset it answers. The SDK's types would drop the parts of a rule they do not know from what is written back, so rules travel as they are.
func (c *Client) rulesets(ctx context.Context, method, accountID, path string, in any) (Ruleset, error) {
	var out struct {
		ID    string                       `json:"id"`
		Rules []map[string]json.RawMessage `json:"rules"`
	}
	if err := c.session.JSON(ctx, method, "accounts/"+url.PathEscape(accountID)+"/rulesets"+path, nil, in, &out); err != nil {
		return Ruleset{}, err
	}
	set := Ruleset{ID: out.ID, Rules: make([]Rule, 0, len(out.Rules))}
	for _, r := range out.Rules {
		set.Rules = append(set.Rules, ruleOf(r))
	}
	return set, nil
}

// noneYet reports whether err says that the account has no bulk redirect rules yet, and not that the request led nowhere, as with an account's ID that is empty or malformed.
func noneYet(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && e.Status == http.StatusNotFound && !slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == 7000 || p.Code == 7003 })
}

// Rules returns the account's bulk redirect rules in the order they run, none when it never had any.
func (c *Client) Rules(ctx context.Context, accountID string) (Ruleset, error) {
	set, err := c.rulesets(ctx, http.MethodGet, accountID, "/phases/"+phase+"/entrypoint", nil)
	if noneYet(err) {
		return Ruleset{}, nil
	}
	return set, err
}

// AddRule puts r after the account's bulk redirect rules, making their ruleset when it is the first, and returns them all.
func (c *Client) AddRule(ctx context.Context, accountID string, r Rule) (Ruleset, error) {
	set, err := c.Rules(ctx, accountID)
	if err != nil {
		return Ruleset{}, err
	}
	body := r.body(Rule{})
	if set.ID == "" {
		return c.rulesets(ctx, http.MethodPost, accountID, "", map[string]any{"name": "default", "kind": "root", "phase": phase, "rules": []any{body}})
	}
	return c.rulesets(ctx, http.MethodPost, accountID, "/"+url.PathEscape(set.ID)+"/rules", body)
}

// ErrGone is a change of a rule that the account no longer has.
var ErrGone = errors.New("the rule no longer exists")

// EditRule reads the rule id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does every part Rule does not show. It returns all the rules. An error of change saves nothing.
func (c *Client) EditRule(ctx context.Context, accountID, id string, change func(*Rule) error) (Ruleset, error) {
	set, err := c.Rules(ctx, accountID)
	if err != nil {
		return Ruleset{}, err
	}
	i := slices.IndexFunc(set.Rules, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		return Ruleset{}, ErrGone
	}
	next := set.Rules[i]
	if err := change(&next); err != nil {
		return Ruleset{}, err
	}
	return c.rulesets(ctx, http.MethodPatch, accountID, rulePath(set.ID, id), next.body(set.Rules[i]))
}

func rulePath(ruleset, id string) string {
	return "/" + url.PathEscape(ruleset) + "/rules/" + url.PathEscape(id)
}

// DeleteRule removes the rule id of the ruleset and returns the others. A rule that is gone already is no failure.
func (c *Client) DeleteRule(ctx context.Context, accountID, rulesetID, id string) (Ruleset, error) {
	set, err := c.rulesets(ctx, http.MethodDelete, accountID, rulePath(rulesetID, id), nil)
	if session.KindOf(err) == session.KindNotFound {
		return c.Rules(ctx, accountID)
	}
	return set, err
}

// keyOf is the field that expression looks for on its list, which a rule's Key has to be too.
func keyOf(expression string) string {
	if strings.Contains(expression, RawFullURI) {
		return RawFullURI
	}
	return FullURI
}
