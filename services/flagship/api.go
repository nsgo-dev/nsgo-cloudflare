// Package flagship shows and changes an account's Flagship apps and their feature flags, which Workers evaluate at the edge: Client for a program's own use, View for an app's screen.
package flagship

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	// MaxName is the length of the names of apps, flags, variations and attributes.
	MaxName = 64
	// MaxDescription is the length of a flag's Description.
	MaxDescription = 512
)

// ValidName reports whether s can name an app, a flag or a variation: letters, digits, hyphens and underscores.
func ValidName(s string) bool {
	return s != "" && len(s) <= MaxName && strings.IndexFunc(s, func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && r != '-' && r != '_'
	}) < 0
}

// App is a set of flags, usually those of one project.
type App struct {
	ID, Name         string
	Created, Updated time.Time
	// UpdatedBy is the email address of who changed the app last, "unknown" where Cloudflare does not know.
	UpdatedBy string
}

// Type is what the values of a flag's variations are, which Cloudflare reads off them.
type Type string

const (
	Boolean Type = "boolean"
	String  Type = "string"
	Number  Type = "number"
	JSON    Type = "json"
)

// Variation is a value a flag can have.
type Variation struct {
	Name string
	// Value is JSON: true, "a text", 12 or an object or array.
	Value string
}

// Rollout gives a rule to a part of those it is for.
type Rollout struct {
	// Percentage is from 0 to 100. Of rules that follow each other with the same Attribute, each counts those before it in: 30, 70 and 100 are shares of 30, 40 and 30.
	Percentage float64
	// Attribute is what decides who is in that part, always the same for one value of it: "targetingKey" when empty.
	Attribute string
}

// Rule serves a variation to those it is for.
type Rule struct {
	// Conditions must all hold. Without one the rule is for everyone.
	Conditions []Condition
	// Serve names the variation.
	Serve   string
	Rollout *Rollout
	// fields are the rule as Cloudflare has it, with what Rule does not show.
	fields map[string]json.RawMessage
}

// Condition compares an attribute of the context a flag is evaluated in, or holds Clauses together.
type Condition struct {
	// Attribute is a name, or a path into nested objects such as "profile.plan".
	Attribute string
	Operator  Operator
	// Value is a string, a json.Number, a bool, or a []any of those for In and NotIn.
	Value any
	// Logic is "AND" or "OR" for a group of Clauses, which has none of the fields above, and empty otherwise.
	Logic   string
	Clauses []Condition
}

// Flag is a feature flag.
type Flag struct {
	Key         string
	Description string
	Type        Type
	// Enabled is whether the rules count. A flag that is off serves Default to everyone.
	Enabled bool
	// Default names the variation of those no rule is for.
	Default string
	// Variations are in the order of their names.
	Variations []Variation
	// Rules are in the order they are tried in, and the first that fits is served.
	Rules     []Rule
	Updated   time.Time
	UpdatedBy string
	// fields are the flag as Cloudflare has it, with what Flag does not show, such as its metadata.
	fields map[string]json.RawMessage
}

// Change is an entry of a flag's history.
type Change struct {
	// Event is "create", "update" or "delete".
	Event string
	// Flag is the flag as the change left it, or as it was when deleted, with who changed it and when.
	Flag Flag
}

// Evaluation is what a flag comes to in a context.
type Evaluation struct {
	// Value is JSON, that of the variation Variant.
	Value   string
	Variant string
	Reason  Reason
}

// Reason is why a flag came to a variation.
type Reason string

const (
	// Static is a flag without rules, Matched one whose rule fits, Split one whose rule fits a part of those it is for, Fallback one none of whose rules fits, and Disabled one that is off.
	Static   Reason = "STATIC"
	Matched  Reason = "TARGETING_MATCH"
	Split    Reason = "SPLIT"
	Fallback Reason = "DEFAULT"
	Disabled Reason = "DISABLED"
)

// Client reads and changes the apps and flags of accounts.
type Client struct{ session *session.Session }

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client { return &Client{session: s} }

func path(accountID string, parts ...string) string {
	p := "accounts/" + url.PathEscape(accountID) + "/flagship/apps"
	for _, one := range parts {
		p += "/" + url.PathEscape(one)
	}
	return p
}

type app struct {
	ID, Name  string
	Created   time.Time `json:"created_at"`
	Updated   time.Time `json:"updated_at"`
	UpdatedBy string    `json:"updated_by"`
}

func byName[T any](name func(T) string) func(a, b T) int {
	return func(a, b T) int { return input.CompareFold(name(a), name(b)) }
}

// Apps returns every app of the account, by name.
func (c *Client) Apps(ctx context.Context, accountID string) ([]App, error) {
	var found []app
	if err := c.session.JSON(ctx, http.MethodGet, path(accountID), nil, nil, &found); err != nil {
		return nil, err
	}
	list := make([]App, len(found))
	for i, a := range found {
		list[i] = App(a)
	}
	slices.SortStableFunc(list, byName(func(a App) string { return a.Name }))
	return list, nil
}

// CreateApp adds an app called name.
func (c *Client) CreateApp(ctx context.Context, accountID, name string) (App, error) {
	var made app
	err := c.session.JSON(ctx, http.MethodPost, path(accountID), nil, map[string]string{"name": name}, &made)
	return App(made), err
}

// RenameApp calls the app name. What uses it knows it by its ID.
func (c *Client) RenameApp(ctx context.Context, accountID, appID, name string) (App, error) {
	var now app
	err := c.session.JSON(ctx, http.MethodPut, path(accountID, appID), nil, map[string]string{"name": name}, &now)
	return App(now), err
}

// DeleteApp removes the app with its flags and their history. Cloudflare refuses while a Worker is bound to it.
func (c *Client) DeleteApp(ctx context.Context, accountID, appID string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, path(accountID, appID), nil, nil, nil))
}

// pageSize is the most Cloudflare gives of a list at once.
const pageSize = 200

// page reads the items of a list from cursor on, and says where the next begin, empty at the end.
func (c *Client) page(ctx context.Context, path, cursor string, limit int, out any) (string, error) {
	query := url.Values{"limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		query.Set("cursor", cursor)
	}
	resp, err := c.session.Do(ctx, http.MethodGet, path, query, "", nil)
	if err != nil {
		return "", err
	}
	answer := struct {
		Result any `json:"result"`
		Info   struct {
			Cursors struct{ After string }
		} `json:"result_info"`
	}{Result: out}
	if err := session.Read(resp, &answer); err != nil {
		return "", err
	}
	return answer.Info.Cursors.After, nil
}

// Flags returns every flag of the app, by key.
func (c *Client) Flags(ctx context.Context, accountID, appID string) ([]Flag, error) {
	var list []Flag
	seen := map[string]bool{}
	for cursor := ""; ; {
		var found []json.RawMessage
		next, err := c.page(ctx, path(accountID, appID, "flags"), cursor, pageSize, &found)
		if err != nil {
			return nil, err
		}
		before := len(list)
		for _, raw := range found {
			f, err := flagOf(raw)
			if err != nil {
				return nil, err
			}
			if !seen[f.Key] {
				seen[f.Key] = true
				list = append(list, f)
			}
		}
		if next == "" || len(list) == before {
			break
		}
		cursor = next
	}
	slices.SortStableFunc(list, byName(func(f Flag) string { return f.Key }))
	return list, nil
}

// ask sends in and returns the flag of the answer.
func (c *Client) ask(ctx context.Context, method, path string, in any) (Flag, error) {
	// A struct, so that JSON takes an answer without a flag for a failure: the next change would write it back over the one there is.
	var raw struct{ json.RawMessage }
	if err := c.session.JSON(ctx, method, path, nil, in, &raw); err != nil {
		return Flag{}, err
	}
	return flagOf(raw.RawMessage)
}

// Flag returns the flag key of the app.
func (c *Client) Flag(ctx context.Context, accountID, appID, key string) (Flag, error) {
	return c.ask(ctx, http.MethodGet, path(accountID, appID, "flags", key), nil)
}

// CreateFlag adds the flag.
func (c *Client) CreateFlag(ctx context.Context, accountID, appID string, f Flag) (Flag, error) {
	f.fields = nil
	return c.ask(ctx, http.MethodPost, path(accountID, appID, "flags"), f.body())
}

// Switch turns the flag on or off and leaves the rest of it as it is. Workers follow within half a minute.
func (c *Client) Switch(ctx context.Context, accountID, appID, key string, on bool) (Flag, error) {
	return c.ask(ctx, http.MethodPatch, path(accountID, appID, "flags", key), map[string]bool{"enabled": on})
}

// UpdateFlag reads the flag again, has change edit it and sends it whole, since Cloudflare replaces all of it, so what was changed elsewhere in the meantime stays. An error of change saves nothing. The key stays as it is.
func (c *Client) UpdateFlag(ctx context.Context, accountID, appID, key string, change func(*Flag) error) (Flag, error) {
	now, err := c.Flag(ctx, accountID, appID, key)
	if err != nil {
		return Flag{}, err
	}
	if err := change(&now); err != nil {
		return Flag{}, err
	}
	now.Key = key
	return c.ask(ctx, http.MethodPut, path(accountID, appID, "flags", key), now.body())
}

// DeleteFlag removes the flag. Workers that ask for it get the value their code falls back to.
func (c *Client) DeleteFlag(ctx context.Context, accountID, appID, key string) error {
	return session.Gone(c.session.JSON(ctx, http.MethodDelete, path(accountID, appID, "flags", key), nil, nil, nil))
}

// ChangesPage is how many entries Changes returns at once.
const ChangesPage = 50

// Changes returns the entries of the flag's history from cursor on, the newest first, and the cursor of those before them, empty when there are none. An empty cursor starts at the newest.
func (c *Client) Changes(ctx context.Context, accountID, appID, key, cursor string) ([]Change, string, error) {
	var found []struct {
		Event string
		After json.RawMessage
	}
	next, err := c.page(ctx, path(accountID, appID, "flags", key, "changelog"), cursor, ChangesPage, &found)
	if err != nil {
		return nil, "", err
	}
	list := make([]Change, len(found))
	for i, one := range found {
		list[i].Event = one.Event
		if list[i].Flag, err = flagOf(one.After); err != nil {
			return nil, "", err
		}
	}
	return list, next, nil
}

// Evaluate returns what the flag comes to for a context, whose values are anything JSON has. It changes nothing. A flag changed less than half a minute ago may still come to what it did before.
func (c *Client) Evaluate(ctx context.Context, accountID, appID, key string, values map[string]any) (Evaluation, error) {
	if values == nil {
		values = map[string]any{}
	}
	body, err := json.Marshal(map[string]any{"flagKey": key, "context": values})
	if err != nil {
		return Evaluation{}, err
	}
	resp, err := c.session.Do(ctx, http.MethodPost, path(accountID, appID, "evaluate"), nil, "application/json", bytes.NewReader(body))
	if err != nil {
		return Evaluation{}, err
	}
	// The answer is the evaluation itself, without the API's envelope.
	var r struct {
		Value   json.RawMessage
		Variant string
		Reason  Reason
	}
	if err := session.Read(resp, &r); err != nil {
		return Evaluation{}, err
	}
	return Evaluation{Value: string(r.Value), Variant: r.Variant, Reason: r.Reason}, nil
}

// flagOf reads a flag's JSON, whose conditions the SDK has a type of its own for at every depth.
func flagOf(raw json.RawMessage) (Flag, error) {
	if len(raw) == 0 {
		return Flag{}, nil
	}
	var r struct {
		Key         string
		Description string
		Type        Type
		Enabled     bool
		Default     string `json:"default_variation"`
		Variations  map[string]json.RawMessage
		Rules       []map[string]json.RawMessage
		Updated     time.Time `json:"updated_at"`
		UpdatedBy   string    `json:"updated_by"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Flag{}, err
	}
	f := Flag{Key: r.Key, Description: r.Description, Type: r.Type, Enabled: r.Enabled, Default: r.Default, Updated: r.Updated, UpdatedBy: r.UpdatedBy}
	for _, name := range slices.Sorted(maps.Keys(r.Variations)) {
		f.Variations = append(f.Variations, Variation{Name: name, Value: string(r.Variations[name])})
	}
	slices.SortStableFunc(r.Rules, func(a, b map[string]json.RawMessage) int { return priority(a) - priority(b) })
	for _, fields := range r.Rules {
		one, err := ruleOf(fields)
		if err != nil {
			return Flag{}, err
		}
		f.Rules = append(f.Rules, one)
	}
	return f, json.Unmarshal(raw, &f.fields)
}

func priority(rule map[string]json.RawMessage) int {
	var n int
	_ = json.Unmarshal(rule["priority"], &n)
	return n
}

// body is f as Cloudflare takes it, with what it had that Flag does not show.
func (f Flag) body() map[string]any {
	all := map[string]any{}
	for name, v := range f.fields {
		all[name] = v
	}
	// Cloudflare reads the type off the values, and says itself who changed the flag when.
	for _, name := range []string{"type", "updated_at", "updated_by", "description"} {
		delete(all, name)
	}
	variations := map[string]json.RawMessage{}
	for _, v := range f.Variations {
		variations[v.Name] = json.RawMessage(v.Value)
	}
	rules := make([]map[string]any, len(f.Rules))
	for i, r := range f.Rules {
		rules[i] = r.body(i + 1)
	}
	all["key"], all["enabled"], all["default_variation"], all["variations"], all["rules"] = f.Key, f.Enabled, f.Default, variations, rules
	if f.Description != "" {
		all["description"] = f.Description
	}
	return all
}
