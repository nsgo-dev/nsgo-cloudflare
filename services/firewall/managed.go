package firewall

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/cloudflare/cloudflare-go/v7/leaked_credential_checks"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/rulesets"
	segjson "github.com/segmentio/encoding/json"
	"github.com/tidwall/gjson"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// execute is the action of a zone's rule that runs a managed ruleset.
const execute = "execute"

// owaspSet is the ID of Cloudflare's OWASP Core Ruleset, the same in every zone.
const owaspSet = "4814384a9e5d4991b9815dcfc25d2f1f"

// ManagedSet is a list of rules that Cloudflare writes, and what the zone does with it.
type ManagedSet struct {
	ID, Name, Description string
	// RuleID is the zone's rule that runs the set, empty when the zone has none.
	RuleID  string
	Enabled bool
	// Expression is the requests the set sees, "true" for all.
	Expression string
	// Action is what every rule of the set does, each its own when empty. A RuleChange goes before it.
	Action string
	// Paranoia is the level up to which the rules of the OWASP set run, 1 to 4, and 4 for the sets without levels.
	Paranoia int
	Changes  []RuleChange
	// Tags are the changes of all rules with a tag, the last of which counts for a rule with several, and All turns every rule on or off. Client keeps both, and changes of them only those of Paranoia.
	Tags []TagChange
	All  *bool
}

// TagChange is what a zone changes about the rules of a ManagedSet that have Tag. A RuleChange goes before it.
type TagChange struct {
	Tag, Action string
	Enabled     *bool
}

// RuleChange is what a zone changes about one rule of a ManagedSet. What is empty stays as Cloudflare has it.
type RuleChange struct {
	ID, Action string
	Enabled    *bool
	// Threshold is the score at which the last rule of the OWASP set acts.
	Threshold int
}

func (r RuleChange) same(o RuleChange) bool {
	return r.ID == o.ID && r.Action == o.Action && r.Threshold == o.Threshold && (r.Enabled == nil) == (o.Enabled == nil) && (r.Enabled == nil || *r.Enabled == *o.Enabled)
}

// Change returns what s changes about the rule id, which is nothing but the ID when it leaves it alone.
func (s ManagedSet) Change(id string) RuleChange {
	if i := slices.IndexFunc(s.Changes, func(r RuleChange) bool { return r.ID == id }); i >= 0 {
		return s.Changes[i]
	}
	return RuleChange{ID: id}
}

// Set puts change in the place of what s changes about the same rule.
func (s *ManagedSet) Set(change RuleChange) {
	list := slices.Clone(s.Changes)
	i := slices.IndexFunc(list, func(r RuleChange) bool { return r.ID == change.ID })
	switch {
	case i < 0:
		list = append(list, change)
	default:
		list[i] = change
	}
	s.Changes = slices.DeleteFunc(list, func(r RuleChange) bool { return r.same(RuleChange{ID: r.ID}) })
}

// Does returns r as the zone runs it.
func (s ManagedSet) Does(r ManagedRule) ManagedRule {
	apply := func(action string, enabled *bool) {
		if action != "" {
			r.Action = action
		}
		if enabled != nil {
			r.Enabled = *enabled
		}
	}
	apply(s.Action, s.All)
	for _, t := range s.Tags {
		if slices.Contains(r.Tags, t.Tag) {
			apply(t.Action, t.Enabled)
		}
	}
	change := s.Change(r.ID)
	apply(change.Action, change.Enabled)
	if change.Threshold > 0 {
		r.Threshold = change.Threshold
	}
	return r
}

// ManagedRule is a rule of a ManagedSet as Cloudflare has it. What it looks for is not public.
type ManagedRule struct {
	ID, Description, Action string
	Enabled                 bool
	Tags                    []string
	// Threshold is set for the rule of the OWASP set that acts on the sum of the others' scores.
	Threshold int
}

// Exception leaves managed rules out for the requests it matches.
type Exception struct {
	ID, Description, Expression string
	Enabled                     bool
	// All leaves out every managed rule that would run after the exception, Sets whole sets by their ID, and Rules some rules of a set, by its ID.
	All   bool
	Sets  []string
	Rules map[string][]string
}

// SameTarget reports whether e and o leave out the same.
func (e Exception) SameTarget(o Exception) bool {
	sorted := func(list []string) []string { return slices.Sorted(slices.Values(list)) }
	return e.All == o.All && slices.Equal(sorted(e.Sets), sorted(o.Sets)) && maps.EqualFunc(e.Rules, o.Rules, func(a, b []string) bool { return slices.Equal(sorted(a), sorted(b)) })
}

// Managed is a zone's managed rules.
type Managed struct {
	// ID is that of the zone's own ruleset, empty when it never had one.
	ID string
	// Sets are those that run, in their order, and then the others the zone can turn on.
	Sets       []ManagedSet
	Exceptions []Exception
}

// overrides are the parts of a rule's action_parameters.overrides that ManagedSet shows.
type overrides struct {
	Action     string `json:"action"`
	Enabled    *bool  `json:"enabled"`
	Categories []struct {
		Category string `json:"category"`
		Action   string `json:"action"`
		Enabled  *bool  `json:"enabled"`
	} `json:"categories"`
	Rules []struct {
		ID        string `json:"id"`
		Action    string `json:"action"`
		Enabled   *bool  `json:"enabled"`
		Threshold int    `json:"score_threshold"`
	} `json:"rules"`
}

const highestParanoia = 4

// paranoiaTag is the tag of the OWASP rules of a level.
func paranoiaTag(level int) string { return "paranoia-level-" + strconv.Itoa(level) }

func managedSet(r Rule) ManagedSet {
	params := object(r.rawFields()["action_parameters"])
	s := ManagedSet{RuleID: r.ID, Enabled: r.Enabled, Expression: r.Expression, Name: r.Description, Paranoia: highestParanoia}
	_ = segjson.Unmarshal(params["id"], &s.ID)
	var o overrides
	_ = segjson.Unmarshal(params["overrides"], &o)
	s.Action, s.All = o.Action, o.Enabled
	for _, c := range o.Categories {
		s.Tags = append(s.Tags, TagChange{Tag: c.Category, Action: c.Action, Enabled: c.Enabled})
		for level := 2; level <= highestParanoia; level++ {
			if c.Category == paranoiaTag(level) && c.Enabled != nil && !*c.Enabled {
				s.Paranoia = min(s.Paranoia, level-1)
			}
		}
	}
	for _, c := range o.Rules {
		if change := (RuleChange{ID: c.ID, Action: c.Action, Enabled: c.Enabled, Threshold: c.Threshold}); !change.same(RuleChange{ID: c.ID}) {
			s.Changes = append(s.Changes, change)
		}
	}
	return s
}

// objects are the members of a list in JSON, with what this package does not know of them.
func objects(raw json.RawMessage) []map[string]json.RawMessage {
	var list []map[string]json.RawMessage
	_ = segjson.Unmarshal(raw, &list)
	return slices.DeleteFunc(list, func(m map[string]json.RawMessage) bool { return m == nil })
}

// overrideOf returns where in list the override is that has value for key, or -1.
func overrideOf(list []map[string]json.RawMessage, key, value string) int {
	return slices.IndexFunc(list, func(m map[string]json.RawMessage) bool { return string(m[key]) == string(encode(value)) })
}

// put sets or, for a zero value, removes a field.
func put[T comparable](fields map[string]json.RawMessage, name string, value T) {
	if value == *new(T) {
		delete(fields, name)
		return
	}
	fields[name] = encode(value)
}

// putList sets a list or removes the empty one.
func putList(fields map[string]json.RawMessage, name string, list []map[string]json.RawMessage) {
	if len(list) == 0 {
		delete(fields, name)
		return
	}
	fields[name] = encode(list)
}

// write puts into raw, the overrides Cloudflare has, what s changes from was. All else stays as it is.
func (s ManagedSet) write(raw map[string]json.RawMessage, was ManagedSet) {
	if s.Action != was.Action {
		put(raw, "action", s.Action)
	}
	if s.Paranoia != was.Paranoia {
		list := objects(raw["categories"])
		for level := 2; level <= highestParanoia; level++ {
			i := overrideOf(list, "category", paranoiaTag(level))
			if level > s.Paranoia {
				if i < 0 {
					i = len(list)
					list = append(list, map[string]json.RawMessage{"category": encode(paranoiaTag(level))})
				}
				list[i]["enabled"] = encode(false)
			} else if i >= 0 && string(list[i]["enabled"]) == "false" {
				delete(list[i], "enabled")
				if len(list[i]) == 1 {
					list = slices.Delete(list, i, i+1)
				}
			}
		}
		putList(raw, "categories", list)
	}
	list := objects(raw["rules"])
	changed := false
	for _, id := range idsOf(s, was) {
		next := s.Change(id)
		if next.same(was.Change(id)) {
			continue
		}
		changed = true
		i := overrideOf(list, "id", id)
		if i < 0 {
			i = len(list)
			list = append(list, map[string]json.RawMessage{"id": encode(id)})
		}
		put(list[i], "action", next.Action)
		put(list[i], "score_threshold", next.Threshold)
		delete(list[i], "enabled")
		if next.Enabled != nil {
			list[i]["enabled"] = encode(*next.Enabled)
		}
		if len(list[i]) == 1 {
			list = slices.Delete(list, i, i+1)
		}
	}
	if changed {
		putList(raw, "rules", list)
	}
}

// idsOf are the rules that any of sets changes, each once.
func idsOf(sets ...ManagedSet) []string {
	var ids []string
	for _, s := range sets {
		for _, c := range s.Changes {
			if !slices.Contains(ids, c.ID) {
				ids = append(ids, c.ID)
			}
		}
	}
	return ids
}

func exceptionOf(r Rule) Exception {
	e := Exception{ID: r.ID, Description: r.Description, Expression: r.Expression, Enabled: r.Enabled}
	var params struct {
		Ruleset  string
		Rulesets []string
		Rules    map[string][]string
	}
	_ = segjson.Unmarshal(r.rawFields()["action_parameters"], &params)
	e.All, e.Sets, e.Rules = params.Ruleset == "current", params.Rulesets, params.Rules
	return e
}

// write puts what e leaves out into the parameters of its action.
func (e Exception) write(params map[string]json.RawMessage) {
	for _, name := range []string{"ruleset", "rulesets", "rules"} {
		delete(params, name)
	}
	if e.All {
		params["ruleset"] = encode("current")
	}
	if len(e.Sets) > 0 {
		params["rulesets"] = encode(e.Sets)
	}
	if len(e.Rules) > 0 {
		params["rules"] = encode(e.Rules)
	}
}

type rulesetSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Kind        string `json:"kind"`
	Phase       string `json:"phase"`
}

func (c *Client) listRulesets(ctx context.Context, zoneID string) ([]rulesetSummary, error) {
	var list []rulesetSummary
	var seen map[string]struct{}
	cursor := ""
	for {
		params := rulesets.RulesetListParams{ZoneID: sdk.String(zoneID)}
		if cursor != "" {
			params.Cursor = sdk.String(cursor)
		}
		var page struct {
			sdk.Status
			Result []rulesetSummary `json:"result"`
			Info   struct {
				Cursor string `json:"cursor"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.sets.List(ctx, params, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if cursor != "" && seen == nil {
			seen = make(map[string]struct{}, len(list)+len(page.Result))
			for i := range list {
				seen[list[i].ID] = struct{}{}
			}
		}
		added := 0
		for i := range page.Result {
			r := page.Result[i]
			if seen != nil {
				if _, dup := seen[r.ID]; dup {
					continue
				}
				seen[r.ID] = struct{}{}
			}
			list = append(list, r)
			added++
		}
		if added == 0 || page.Info.Cursor == "" || page.Info.Cursor == cursor {
			break
		}
		cursor = page.Info.Cursor
	}
	return list, nil
}

// Managed returns what the zone runs of Cloudflare's managed rules and can turn on. The rules the whole account runs are not among them.
func (c *Client) Managed(ctx context.Context, zoneID string) (Managed, error) {
	entry, err := c.entry(ctx, zoneID, ManagedRules)
	if err != nil {
		return Managed{}, err
	}
	catalogue, err := c.listRulesets(ctx, zoneID)
	if err != nil {
		return Managed{}, err
	}
	catalogue = slices.DeleteFunc(catalogue, func(r rulesetSummary) bool {
		return r.Kind != string(rulesets.KindManaged) || r.Phase != string(rulesets.PhaseHTTPRequestFirewallManaged)
	})
	m := Managed{ID: entry.ID}
	for _, r := range entry.Rules {
		switch r.Action {
		case execute:
			s := managedSet(r)
			if i := slices.IndexFunc(catalogue, func(o rulesetSummary) bool { return o.ID == s.ID }); i >= 0 {
				s.Name, s.Description = catalogue[i].Name, catalogue[i].Description
			}
			s.Name = cmp.Or(s.Name, s.ID)
			m.Sets = append(m.Sets, s)
		case SkipRules:
			m.Exceptions = append(m.Exceptions, exceptionOf(r))
		}
	}
	running := len(m.Sets)
	for _, r := range catalogue {
		if !slices.ContainsFunc(m.Sets[:running], func(s ManagedSet) bool { return s.ID == r.ID }) {
			m.Sets = append(m.Sets, ManagedSet{ID: r.ID, Name: r.Name, Description: r.Description, Paranoia: highestParanoia})
		}
	}
	return m, nil
}

// RulesOf returns the rules of the managed set id in the order they run.
func (c *Client) RulesOf(ctx context.Context, zoneID, id string) ([]ManagedRule, error) {
	set, err := c.rulesets(ctx, http.MethodGet, zoneID, "/"+url.PathEscape(id), nil)
	if err != nil {
		return nil, err
	}
	list := make([]ManagedRule, len(set.Rules))
	for i, r := range set.Rules {
		list[i] = ManagedRule{ID: r.ID, Description: r.Description, Action: r.Action, Enabled: r.Enabled}
		if len(r.raw) > 0 && r.fields == nil {
			res := gjson.ParseBytes(r.raw)
			if cats := res.Get("categories"); cats.IsArray() {
				cats.ForEach(func(_, v gjson.Result) bool {
					if v.Type == gjson.String {
						list[i].Tags = append(list[i].Tags, v.Str)
					}
					return true
				})
			}
			if th := res.Get("score_threshold"); th.Type == gjson.Number {
				list[i].Threshold = int(th.Int())
			}
		} else {
			rf := r.rawFields()
			_ = segjson.Unmarshal(rf["categories"], &list[i].Tags)
			_ = segjson.Unmarshal(rf["score_threshold"], &list[i].Threshold)
		}
	}
	return list, nil
}

// TurnOnManaged runs the managed set id on all requests of the zone, after its other managed rules, with what Cloudflare suggests for each rule. The OWASP set starts at the first level of Paranoia, as in Cloudflare's dashboard: the API runs all four when nothing is said. For a set the zone has a rule for, edit that instead.
func (c *Client) TurnOnManaged(ctx context.Context, zoneID, id, name string) error {
	params := map[string]json.RawMessage{"id": encode(id)}
	if id == owaspSet {
		changes := map[string]json.RawMessage{}
		ManagedSet{Paranoia: 1}.write(changes, ManagedSet{Paranoia: highestParanoia})
		params["overrides"] = encode(changes)
	}
	_, err := c.addTo(ctx, zoneID, ManagedRules, map[string]json.RawMessage{"action": encode(execute), "action_parameters": encode(params), "expression": encode("true"), "description": encode(name), "enabled": encode(true)}, false)
	return err
}

// EditManaged reads the zone's rule ruleID again, which runs a managed set, has change edit it and saves what is different, so what was changed elsewhere stays, as does what ManagedSet does not show. An error of change saves nothing.
func (c *Client) EditManaged(ctx context.Context, zoneID, ruleID string, change func(*ManagedSet) error) error {
	return c.editManaged(ctx, zoneID, ManagedRules, ruleID, func(r Rule, fields map[string]json.RawMessage) error {
		was := managedSet(r)
		next := was
		if err := change(&next); err != nil {
			return err
		}
		fields["enabled"], fields["expression"] = encode(next.Enabled), encode(next.Expression)
		params := object(fields["action_parameters"])
		changes := object(params["overrides"])
		next.write(changes, was)
		if len(changes) > 0 {
			params["overrides"] = encode(changes)
		} else {
			delete(params, "overrides")
		}
		fields["action_parameters"] = encode(params)
		return nil
	})
}

// AddException puts e before all of the zone's managed rules, since an exception concerns only those after it.
func (c *Client) AddException(ctx context.Context, zoneID string, e Exception) error {
	params := map[string]json.RawMessage{}
	e.write(params)
	_, err := c.addTo(ctx, zoneID, ManagedRules, map[string]json.RawMessage{"action": encode(SkipRules), "action_parameters": encode(params), "expression": encode(e.Expression), "description": encode(e.Description), "enabled": encode(e.Enabled)}, true)
	return err
}

// EditException is EditManaged for the exception id.
func (c *Client) EditException(ctx context.Context, zoneID, id string, change func(*Exception) error) error {
	return c.editManaged(ctx, zoneID, ManagedRules, id, func(r Rule, fields map[string]json.RawMessage) error {
		was := exceptionOf(r)
		next := was
		if err := change(&next); err != nil {
			return err
		}
		fields["enabled"], fields["expression"], fields["description"] = encode(next.Enabled), encode(next.Expression), encode(next.Description)
		if !next.SameTarget(was) {
			params := object(fields["action_parameters"])
			next.write(params)
			fields["action_parameters"] = encode(params)
		}
		return nil
	})
}

// DeleteException removes the exception id from the zone's ruleset. One that is gone already is no failure.
func (c *Client) DeleteException(ctx context.Context, zoneID, rulesetID, id string) error {
	_, err := c.remove(ctx, zoneID, ManagedRules, rulesetID, id)
	return err
}

// editManaged reads a rule of the zone's rules of phase again and sends it back with what change does to its fields.
func (c *Client) editManaged(ctx context.Context, zoneID, phase, id string, change func(r Rule, fields map[string]json.RawMessage) error) error {
	set, err := c.entry(ctx, zoneID, phase)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(set.Rules, func(r Rule) bool { return r.ID == id })
	if i < 0 {
		return ErrGone
	}
	fields := maps.Clone(set.Rules[i].rawFields())
	for _, name := range readOnly {
		delete(fields, name)
	}
	if err := change(set.Rules[i], fields); err != nil {
		return err
	}
	_, err = c.rulesets(ctx, http.MethodPatch, zoneID, rulePath(set.ID, id), fields)
	return err
}

// LeakedCredentials reports whether Cloudflare looks for leaked passwords in the zone's requests. By itself that does nothing to a request: a custom rule can ask for what it finds, such as cf.waf.credential_check.password_leaked.
func (c *Client) LeakedCredentials(ctx context.Context, zoneID string) (bool, error) {
	now, err := c.leaked.Get(ctx, leaked_credential_checks.LeakedCredentialCheckGetParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return false, err
	}
	return now.Enabled, nil
}

// SetLeakedCredentials turns that on or off.
func (c *Client) SetLeakedCredentials(ctx context.Context, zoneID string, on bool) error {
	_, err := c.leaked.New(ctx, leaked_credential_checks.LeakedCredentialCheckNewParams{ZoneID: sdk.String(zoneID), Enabled: sdk.Bool(on)})
	return err
}
