// Package firewall shows and changes what a zone lets through: its WAF custom and managed rules, IP access rules, rate limiting rules, bot settings, security.txt, recent security events and the scripts its pages load. Client is for a program's own use, View for an app's screen.
package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	cffirewall "github.com/cloudflare/cloudflare-go/v7/firewall"
	"github.com/cloudflare/cloudflare-go/v7/leaked_credential_checks"
	"github.com/cloudflare/cloudflare-go/v7/option"
	"github.com/cloudflare/cloudflare-go/v7/rulesets"
	segjson "github.com/segmentio/encoding/json"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// The actions custom rules take, as Cloudflare names them. Rules can have others, which Client keeps as they are.
const (
	Block                = "block"
	ManagedChallenge     = "managed_challenge"
	NonInteractive       = "js_challenge"
	InteractiveChallenge = "challenge"
	Log                  = "log"
	SkipRules            = "skip"
)

// Allow is the mode of an AccessRule whose visitors pass every check.
const Allow = "whitelist"

// The phases of a request whose rules a Skip can leave out.
const (
	RateLimiting = "http_ratelimit"
	ManagedRules = "http_request_firewall_managed"
	SuperBots    = "http_request_sbfm"
)

// Products are the older features a Skip can leave out.
var Products = []string{"zoneLockdown", "uaBlock", "bic", "hot", "securityLevel", "rateLimit", "waf"}

// Skip is what a rule whose action is SkipRules leaves out for the requests it matches.
type Skip struct {
	// Rest leaves out the custom rules after this one.
	Rest bool
	// Phases are other phases, such as RateLimiting, and Products some of Products.
	Phases, Products []string
	// Quiet keeps the matching requests out of the security events.
	Quiet bool
}

// Any reports whether s leaves anything out.
func (s Skip) Any() bool { return s.Rest || len(s.Phases) > 0 || len(s.Products) > 0 }

// RateLimit is when a rate limiting rule acts.
type RateLimit struct {
	// Requests in Period with the same Characteristics, such as "ip.src", set the rule off for Timeout. A rule that adds up scores instead has 0 of them, and Score.
	Requests int
	// Score is the sum over which a rule based on complexity acts, of the numbers the origin puts in the header ScoreHeader of its answers.
	Score       int
	ScoreHeader string
	// Timeout is the Period or longer, or 0 for a rule that acts only on what comes over the limit.
	Period, Timeout time.Duration
	// Characteristics always have ColoID, which Client adds to those without it.
	Characteristics []string
	// Counting is the expression of the requests that count, the rule's own when empty.
	Counting string
	// OriginOnly leaves out of the count what the cache answered.
	OriginOnly bool
}

// The characteristics a RateLimit usually has. ColoID is Cloudflare's data center, by which every rule counts.
const (
	ColoID = "cf.colo.id"
	IP     = "ip.src"
	// Visitor tells the visitors behind one address apart by a cookie. A rule has it or IP, not both.
	Visitor = "cf.unique_visitor_id"
)

func (l RateLimit) characteristics() []string {
	if slices.Contains(l.Characteristics, ColoID) {
		return l.Characteristics
	}
	return append([]string{ColoID}, l.Characteristics...)
}

// Rule is a rule of a zone's ruleset.
type Rule struct {
	ID          string
	Description string
	// Expression is what the rule matches, in Cloudflare's rules language.
	Expression string
	Action     string
	Enabled    bool
	// Skip belongs to the action SkipRules, Limit to rate limiting rules, which have one.
	Skip     Skip
	Limit    *RateLimit
	Modified time.Time
	// fields are the rule as Cloudflare keeps it, with what Rule does not show.
	fields map[string]json.RawMessage
	raw    json.RawMessage
}

func (r Rule) rawFields() map[string]json.RawMessage {
	if r.fields != nil {
		return r.fields
	}
	if len(r.raw) == 0 {
		return nil
	}
	return object(r.raw)
}

// Setting is a part of a Rule that Rule has no field for, by its path in Cloudflare's API, with its value in JSON.
type Setting struct {
	Name, Value string
}

// shown are the parts of a rule that Rule shows, or that say nothing about what it does.
var shown = []string{"id", "version", "last_updated", "ref", "description", "expression", "action", "enabled", "ratelimit", "categories"}

// Settings returns what else the rule sets, such as the response of a block, by name. Changing the rule keeps it while its action stays.
func (r Rule) Settings() []Setting {
	var list []Setting
	fields := r.rawFields()
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		switch {
		case slices.Contains(shown, name) || name == "logging" && r.Action == SkipRules:
		case name == "action_parameters":
			params := object(fields[name])
			for _, p := range slices.Sorted(maps.Keys(params)) {
				if r.Action == SkipRules && (p == "phases" || p == "products" || p == "ruleset" && string(params[p]) == `"current"`) {
					continue
				}
				list = append(list, Setting{Name: name + "." + p, Value: string(params[p])})
			}
		default:
			list = append(list, Setting{Name: name, Value: string(fields[name])})
		}
	}
	return list
}

// Ruleset is a list of rules, which run in its order.
type Ruleset struct {
	// ID is empty for a zone that never had rules of the kind.
	ID    string
	Rules []Rule
}

func object(raw json.RawMessage) map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	_ = segjson.Unmarshal(raw, &m)
	return m
}

func encode(v any) json.RawMessage {
	raw, _ := segjson.Marshal(v)
	return raw
}

type wireRule struct {
	ID          string          `json:"id"`
	Description string          `json:"description"`
	Expression  string          `json:"expression"`
	Action      string          `json:"action"`
	Enabled     *bool           `json:"enabled"`
	Modified    time.Time       `json:"last_updated"`
	Params      json.RawMessage `json:"action_parameters"`
	Logging     *struct {
		Enabled *bool `json:"enabled"`
	} `json:"logging"`
	RateLimit *struct {
		Characteristics []string `json:"characteristics"`
		Period          int      `json:"period"`
		Requests        int      `json:"requests_per_period"`
		Score           int      `json:"score_per_period"`
		ScoreHeader     string   `json:"score_response_header_name"`
		Timeout         int      `json:"mitigation_timeout"`
		Counting        string   `json:"counting_expression"`
		OriginOnly      bool     `json:"requests_to_origin"`
	} `json:"ratelimit"`
}

func ruleOfRaw(raw json.RawMessage) Rule {
	var w wireRule
	_, _ = segjson.Parse(raw, &w, segjson.DontCopyRawMessage)
	r := Rule{
		ID:          w.ID,
		Description: w.Description,
		Expression:  w.Expression,
		Action:      w.Action,
		Enabled:     w.Enabled == nil || *w.Enabled,
		Modified:    w.Modified,
		raw:         raw,
	}
	if r.Action == SkipRules {
		var params struct {
			Ruleset          string `json:"ruleset"`
			Phases, Products []string
		}
		if len(w.Params) > 0 {
			_ = segjson.Unmarshal(w.Params, &params)
		}
		loggingEnabled := w.Logging == nil || w.Logging.Enabled == nil || *w.Logging.Enabled
		r.Skip = Skip{Rest: params.Ruleset == "current", Phases: params.Phases, Products: params.Products, Quiet: !loggingEnabled}
	}
	if l := w.RateLimit; l != nil {
		r.Limit = &RateLimit{Requests: l.Requests, Score: l.Score, ScoreHeader: l.ScoreHeader, Period: time.Duration(l.Period) * time.Second, Timeout: time.Duration(l.Timeout) * time.Second, Characteristics: l.Characteristics, Counting: l.Counting, OriginOnly: l.OriginOnly}
	}
	return r
}

// readOnly are the parts of a rule that Cloudflare writes.
var readOnly = []string{"id", "version", "last_updated", "categories"}

// body is r as Cloudflare takes it, from before, the rule as it was. What Rule does not show stays, but for the parameters of an action that changed, which mean nothing to another.
func (r Rule) body(before Rule) map[string]json.RawMessage {
	fields := maps.Clone(before.rawFields())
	if fields == nil {
		fields = map[string]json.RawMessage{}
	}
	for _, name := range readOnly {
		delete(fields, name)
	}
	fields["description"], fields["expression"], fields["action"], fields["enabled"] = encode(r.Description), encode(r.Expression), encode(r.Action), encode(r.Enabled)
	if r.Action != before.Action {
		delete(fields, "action_parameters")
		delete(fields, "logging")
	}
	if r.Limit != nil {
		fields["ratelimit"] = r.Limit.body(object(fields["ratelimit"]))
	}
	if r.Action != SkipRules {
		return fields
	}
	params := object(fields["action_parameters"])
	if r.Skip.Rest {
		params["ruleset"] = encode("current")
	} else if string(params["ruleset"]) == `"current"` {
		delete(params, "ruleset")
	}
	for name, list := range map[string][]string{"phases": r.Skip.Phases, "products": r.Skip.Products} {
		if len(list) == 0 {
			delete(params, name)
			continue
		}
		params[name] = encode(list)
	}
	fields["action_parameters"] = encode(params)
	logging := object(fields["logging"])
	logging["enabled"] = encode(!r.Skip.Quiet)
	fields["logging"] = encode(logging)
	return fields
}

// body is l as Cloudflare takes it, over fields, the limit as it was.
func (l RateLimit) body(fields map[string]json.RawMessage) json.RawMessage {
	fields["characteristics"], fields["period"], fields["mitigation_timeout"] = encode(l.characteristics()), encode(int(l.Period.Seconds())), encode(int(l.Timeout.Seconds()))
	for _, name := range []string{"requests_per_period", "score_per_period", "score_response_header_name", "counting_expression", "requests_to_origin"} {
		delete(fields, name)
	}
	if l.Score > 0 {
		fields["score_per_period"], fields["score_response_header_name"] = encode(l.Score), encode(l.ScoreHeader)
	} else {
		fields["requests_per_period"] = encode(l.Requests)
	}
	if l.Counting != "" {
		fields["counting_expression"] = encode(l.Counting)
	}
	if l.OriginOnly {
		fields["requests_to_origin"] = encode(true)
	}
	return encode(fields)
}

// Client reads and changes the protection of zones.
type Client struct {
	session *session.Session
	access  *cffirewall.AccessRuleService
	sets    *rulesets.RulesetService
	leaked  *leaked_credential_checks.LeakedCredentialCheckService
}

// NewClient returns a client sending its requests as s.
func NewClient(s *session.Session) *Client {
	return &Client{session: s, access: cffirewall.NewAccessRuleService(s.Options()...), sets: rulesets.NewRulesetService(s.Options()...), leaked: leaked_credential_checks.NewLeakedCredentialCheckService(s.Options()...)}
}

const customPhase = "http_request_firewall_custom"

// rulesets sends a request about a zone's rulesets, path under them, and reads the ruleset it answers. The SDK's types know only some of a rule's parts and would drop the others from what is written back, so rules travel as they are.
func (c *Client) rulesets(ctx context.Context, method, zoneID, path string, in any) (Ruleset, error) {
	var out struct {
		ID    string            `json:"id"`
		Rules []json.RawMessage `json:"rules"`
	}
	if err := c.session.JSON(ctx, method, "zones/"+url.PathEscape(zoneID)+"/rulesets"+path, nil, in, &out); err != nil {
		return Ruleset{}, err
	}
	set := Ruleset{ID: out.ID, Rules: make([]Rule, len(out.Rules))}
	for i, raw := range out.Rules {
		set.Rules[i] = ruleOfRaw(raw)
	}
	return set, nil
}

// noneYet reports whether err says that the zone has no rules of a phase yet, and not that the request led nowhere, as with a zone's ID that is empty or malformed.
func noneYet(err error) bool {
	e, ok := session.AsAPIError(err)
	return ok && e.Status == http.StatusNotFound && !slices.ContainsFunc(e.Problems, func(p session.Problem) bool { return p.Code == 7000 || p.Code == 7003 })
}

// entry returns the zone's own rules of a phase, none when it never had any.
func (c *Client) entry(ctx context.Context, zoneID, phase string) (Ruleset, error) {
	set, err := c.rulesets(ctx, http.MethodGet, zoneID, "/phases/"+phase+"/entrypoint", nil)
	if noneYet(err) {
		return Ruleset{}, nil
	}
	return set, err
}

// CustomRules returns the zone's WAF custom rules in the order they run.
func (c *Client) CustomRules(ctx context.Context, zoneID string) (Ruleset, error) {
	return c.entry(ctx, zoneID, customPhase)
}

// RateLimits returns the zone's rate limiting rules in the order they run.
func (c *Client) RateLimits(ctx context.Context, zoneID string) (Ruleset, error) {
	return c.entry(ctx, zoneID, RateLimiting)
}

// AddRule puts r after the zone's custom rules, making their ruleset when it is the first, and returns them all.
func (c *Client) AddRule(ctx context.Context, zoneID string, r Rule) (Ruleset, error) {
	return c.add(ctx, zoneID, customPhase, r)
}

// AddRateLimit puts r, which has a Limit, after the zone's rate limiting rules, making their ruleset when it is the first, and returns them all. AllowanceOf tells what the zone's plan lets it have.
func (c *Client) AddRateLimit(ctx context.Context, zoneID string, r Rule) (Ruleset, error) {
	return c.add(ctx, zoneID, RateLimiting, r)
}

func (c *Client) add(ctx context.Context, zoneID, phase string, r Rule) (Ruleset, error) {
	return c.addTo(ctx, zoneID, phase, r.body(Rule{}), false)
}

// addTo puts the rule body after the zone's rules of phase, or before them when first.
func (c *Client) addTo(ctx context.Context, zoneID, phase string, body map[string]json.RawMessage, first bool) (Ruleset, error) {
	set, err := c.entry(ctx, zoneID, phase)
	if err != nil {
		return Ruleset{}, err
	}
	if set.ID == "" {
		return c.rulesets(ctx, http.MethodPost, zoneID, "", map[string]any{"name": "default", "kind": "zone", "phase": phase, "rules": []any{body}})
	}
	if first {
		body["position"] = encode(map[string]string{"before": ""})
	}
	return c.rulesets(ctx, http.MethodPost, zoneID, "/"+url.PathEscape(set.ID)+"/rules", body)
}

// ErrGone is a change of a rule that the zone no longer has.
var ErrGone = errors.New("the rule no longer exists")

// EditRule reads the custom rule id again, has change edit it and saves the result, so what was changed elsewhere in the meantime stays, as does every part Rule does not show. It returns all the custom rules. An error of change saves nothing.
func (c *Client) EditRule(ctx context.Context, zoneID, id string, change func(*Rule) error) (Ruleset, error) {
	return c.edit(ctx, zoneID, customPhase, id, change)
}

// EditRateLimit is EditRule for the rate limiting rule id, and returns all the rate limiting rules.
func (c *Client) EditRateLimit(ctx context.Context, zoneID, id string, change func(*Rule) error) (Ruleset, error) {
	return c.edit(ctx, zoneID, RateLimiting, id, change)
}

func (c *Client) edit(ctx context.Context, zoneID, phase, id string, change func(*Rule) error) (Ruleset, error) {
	set, err := c.entry(ctx, zoneID, phase)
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
	return c.rulesets(ctx, http.MethodPatch, zoneID, rulePath(set.ID, id), next.body(set.Rules[i]))
}

func rulePath(ruleset, id string) string {
	return "/" + url.PathEscape(ruleset) + "/rules/" + url.PathEscape(id)
}

// MoveRule puts the rule id, custom or rate limiting, before the rule of its ruleset called before, or last when that is empty, and returns all the ruleset's rules.
func (c *Client) MoveRule(ctx context.Context, zoneID, rulesetID, id, before string) (Ruleset, error) {
	position := map[string]string{"before": before}
	if before == "" {
		position = map[string]string{"after": ""}
	}
	return c.rulesets(ctx, http.MethodPatch, zoneID, rulePath(rulesetID, id), map[string]any{"position": position})
}

// DeleteRule removes the custom rule id and returns the others. A rule that is gone already is no failure.
func (c *Client) DeleteRule(ctx context.Context, zoneID, rulesetID, id string) (Ruleset, error) {
	return c.remove(ctx, zoneID, customPhase, rulesetID, id)
}

// DeleteRateLimit is DeleteRule for the rate limiting rule id, and returns the other rate limiting rules.
func (c *Client) DeleteRateLimit(ctx context.Context, zoneID, rulesetID, id string) (Ruleset, error) {
	return c.remove(ctx, zoneID, RateLimiting, rulesetID, id)
}

func (c *Client) remove(ctx context.Context, zoneID, phase, rulesetID, id string) (Ruleset, error) {
	set, err := c.rulesets(ctx, http.MethodDelete, zoneID, rulePath(rulesetID, id), nil)
	if session.KindOf(err) == session.KindNotFound {
		return c.entry(ctx, zoneID, phase)
	}
	return set, err
}

// Allowance is what a zone's plan lets its rate limiting rules have, as Cloudflare documents it. A contract may differ: what counts is whether Cloudflare takes the rule.
type Allowance struct {
	// Rules is how many the zone can have, 0 when that depends on its contract.
	Rules   int
	Actions []string
	// Periods and Timeouts are the times to choose from, the shortest first.
	Periods, Timeouts []time.Duration
	// Throttle lets a Timeout of 0 go with Block and other ones with a challenge. Without it a challenge takes 0 alone, and Block never does.
	Throttle bool
	// Visitors lets rules count by Visitor, Anything by any other characteristic.
	Visitors, Anything bool
	// Counting lets rules have a Counting expression and OriginOnly.
	Counting bool
	// Fields are those an expression can ask about, all when nil.
	Fields []string
}

// AllowanceOf returns what the plan called id lets rate limiting rules have, and for a plan it does not know what the largest one does. The IDs are "free", "pro", "business" and "enterprise".
func AllowanceOf(id string) Allowance {
	upTo := func(longest time.Duration) []time.Duration {
		return slices.DeleteFunc(slices.Clone(times), func(d time.Duration) bool { return d > longest })
	}
	challenges := []string{Block, ManagedChallenge, NonInteractive, InteractiveChallenge}
	switch strings.TrimPrefix(id, "partners_") {
	case "free":
		return Allowance{Rules: 1, Actions: []string{Block}, Periods: upTo(10 * time.Second), Timeouts: upTo(10 * time.Second), Fields: []string{"cf.bot_management.verified_bot", "http.request.uri.path"}}
	case "pro":
		return Allowance{Rules: 2, Actions: challenges, Periods: upTo(time.Minute), Timeouts: upTo(time.Hour),
			Fields: []string{"cf.bot_management.verified_bot", "http.host", "http.request.full_uri", "http.request.uri", "http.request.uri.path", "http.request.uri.query"}}
	case "business":
		return Allowance{Rules: 5, Actions: challenges, Periods: upTo(10 * time.Minute), Timeouts: upTo(24 * time.Hour), Visitors: true, Counting: true,
			Fields: []string{"cf.bot_management.verified_bot", "http.host", "http.request.full_uri", "http.request.method", "http.request.uri", "http.request.uri.path", "http.request.uri.query", "http.user_agent", "ip.src"}}
	}
	return Allowance{Actions: append(challenges, Log), Periods: upTo(65535 * time.Second), Timeouts: upTo(24 * time.Hour), Throttle: true, Visitors: true, Anything: true, Counting: true}
}

// times are what Cloudflare takes for a rate limit's period and timeout.
var times = func() []time.Duration {
	var list []time.Duration
	for _, seconds := range []int{10, 15, 20, 30, 40, 45, 60, 90, 120, 180, 240, 300, 480, 600, 900, 1200, 1800, 2400, 3600, 65535, 86400} {
		list = append(list, time.Duration(seconds)*time.Second)
	}
	return list
}()

// Allowance reads the zone's plan and returns AllowanceOf it.
func (c *Client) Allowance(ctx context.Context, zoneID string) (Allowance, error) {
	var zone struct {
		Plan struct {
			ID string `json:"legacy_id"`
		} `json:"plan"`
	}
	if err := c.session.JSON(ctx, http.MethodGet, "zones/"+url.PathEscape(zoneID), nil, nil, &zone); err != nil {
		return Allowance{}, err
	}
	return AllowanceOf(zone.Plan.ID), nil
}

// AccessRule lets in, challenges or blocks visitors by where they come from, before any other rule.
type AccessRule struct {
	ID string
	// Mode is Block, ManagedChallenge, NonInteractive, InteractiveChallenge or Allow.
	Mode string
	// Target is what Value is: "ip", "ip6", "ip_range", "asn" or "country". TargetOf finds it.
	Target, Value string
	Notes         string
	// Inherited is a rule of the whole account or user, which this zone cannot change.
	Inherited         bool
	Created, Modified time.Time
}

// AccessRules returns the IP access rules that apply to the zone, the newest first.
func (c *Client) AccessRules(ctx context.Context, zoneID string) ([]AccessRule, error) {
	var list []AccessRule
	var seen map[string]struct{}
	for pageNum := 1; ; pageNum++ {
		var page struct {
			sdk.Status
			Result []struct {
				ID            string `json:"id"`
				Mode          string `json:"mode"`
				Configuration struct {
					Target string `json:"target"`
					Value  string `json:"value"`
				} `json:"configuration"`
				Notes string `json:"notes"`
				Scope struct {
					Type string `json:"type"`
				} `json:"scope"`
				CreatedOn  time.Time `json:"created_on"`
				ModifiedOn time.Time `json:"modified_on"`
			} `json:"result"`
			Info struct {
				TotalCount int `json:"total_count"`
				TotalPages int `json:"total_pages"`
			} `json:"result_info"`
		}
		var resp *http.Response
		if _, err := c.access.List(ctx, cffirewall.AccessRuleListParams{ZoneID: sdk.String(zoneID), Page: sdk.Float(float64(pageNum)), PerPage: sdk.Float(100.0)}, option.WithResponseBodyInto(&resp), sdk.DeferRefusal); err != nil {
			return nil, err
		}
		if err := session.Read(resp, &page); err != nil {
			return nil, err
		}
		if len(page.Result) == 0 {
			break
		}
		if pageNum == 1 && page.Info.TotalCount > len(page.Result) {
			list = make([]AccessRule, 0, min(page.Info.TotalCount, 100000))
		}
		if pageNum == 1 && (page.Info.TotalPages == 0 || page.Info.TotalPages > 1) {
			seen = make(map[string]struct{}, len(page.Result))
		}
		added := 0
		for i := range page.Result {
			r := &page.Result[i]
			if seen != nil {
				if _, dup := seen[r.ID]; dup {
					continue
				}
				seen[r.ID] = struct{}{}
			}
			list = append(list, AccessRule{ID: r.ID, Mode: r.Mode, Target: r.Configuration.Target, Value: r.Configuration.Value, Notes: r.Notes,
				Inherited: r.Scope.Type == string(cffirewall.AccessRuleListResponseScopeTypeOrganization) || r.Scope.Type == string(cffirewall.AccessRuleListResponseScopeTypeUser), Created: r.CreatedOn, Modified: r.ModifiedOn})
			added++
		}
		if added == 0 || (page.Info.TotalPages > 0 && pageNum >= page.Info.TotalPages) {
			break
		}
	}
	if list == nil {
		list = []AccessRule{}
	}
	slices.SortStableFunc(list, func(a, b AccessRule) int { return b.Created.Compare(a.Created) })
	return list, nil
}

// AddAccess adds r to the zone by its mode, target, value and notes.
func (c *Client) AddAccess(ctx context.Context, zoneID string, r AccessRule) error {
	params := cffirewall.AccessRuleNewParams{ZoneID: sdk.String(zoneID), Notes: sdk.String(r.Notes)}
	params.Mode.Value, params.Mode.Present = cffirewall.AccessRuleNewParamsMode(r.Mode), true
	configuration := cffirewall.AccessRuleNewParamsConfiguration{Value: sdk.String(r.Value)}
	configuration.Target.Value, configuration.Target.Present = cffirewall.AccessRuleNewParamsConfigurationTarget(r.Target), true
	params.Configuration.Value, params.Configuration.Present = configuration, true
	_, err := c.access.New(ctx, params, session.Once())
	return err
}

// EditAccess reads the zone's rule id again, has change edit its mode and notes and saves the result, so what was changed elsewhere in the meantime stays. Whom it is about stays too: that takes another rule. An error of change saves nothing.
func (c *Client) EditAccess(ctx context.Context, zoneID, id string, change func(*AccessRule) error) error {
	now, err := c.access.Get(ctx, id, cffirewall.AccessRuleGetParams{ZoneID: sdk.String(zoneID)})
	if err != nil {
		return err
	}
	r := AccessRule{ID: id, Mode: string(now.Mode), Target: string(now.Configuration.Target), Value: now.Configuration.Value, Notes: now.Notes, Created: now.CreatedOn, Modified: now.ModifiedOn}
	if err := change(&r); err != nil {
		return err
	}
	params := cffirewall.AccessRuleEditParams{ZoneID: sdk.String(zoneID), Notes: sdk.String(r.Notes)}
	params.Mode.Value, params.Mode.Present = cffirewall.AccessRuleEditParamsMode(r.Mode), true
	configuration := cffirewall.AccessRuleEditParamsConfiguration{Value: sdk.String(now.Configuration.Value)}
	configuration.Target.Value, configuration.Target.Present = cffirewall.AccessRuleEditParamsConfigurationTarget(now.Configuration.Target), true
	params.Configuration.Value, params.Configuration.Present = configuration, true
	_, err = c.access.Edit(ctx, id, params)
	return err
}

// DeleteAccess removes the zone's IP access rule id.
func (c *Client) DeleteAccess(ctx context.Context, zoneID, id string) error {
	_, err := c.access.Delete(ctx, id, cffirewall.AccessRuleDeleteParams{ZoneID: sdk.String(zoneID)})
	return session.Gone(err)
}

// TargetOf tells what an access rule's value is, and writes it as Cloudflare does: an address, a range of it, a network's number with or without "AS", or a country's two letters. The target is empty for anything else, such as a range of a size these rules do not take.
func TargetOf(value string) (target, clean string) {
	value = strings.TrimSpace(input.Narrow(value))
	upper := strings.ToUpper(value)
	if prefix, err := netip.ParsePrefix(value); err == nil {
		sizes := []int{16, 24}
		if prefix.Addr().Is6() {
			sizes = []int{32, 48, 64}
		}
		if !slices.Contains(sizes, prefix.Bits()) {
			return "", value
		}
		return "ip_range", prefix.Masked().String()
	}
	if addr, err := netip.ParseAddr(value); err == nil {
		if addr.Is6() {
			return "ip6", addr.String()
		}
		return "ip", addr.String()
	}
	if number := strings.TrimPrefix(upper, "AS"); number != "" && len(number) <= 10 && strings.Trim(number, "0123456789") == "" {
		return "asn", "AS" + number
	}
	if len(upper) == 2 && upper[0] >= 'A' && upper[0] <= 'Z' && (upper[1] >= 'A' && upper[1] <= 'Z' || upper == "T1") {
		return "country", upper
	}
	return "", value
}

// What Bots does about a kind of automated visitor, besides Block and ManagedChallenge.
const (
	// AllowBots and AllowAI let it through, the first for Super Bot Fight Mode and the second for AI.
	AllowBots = "allow"
	AllowAI   = "disabled"
	// BlockOnAds blocks it on the pages where Cloudflare finds ads.
	BlockOnAds = "only_on_ad_pages"
	// Disallow asks it in robots.txt to stay away and blocks crawlers that do nothing but train, both once PreferenceSync is on. Only Training has it.
	Disallow = "disallow"
)

// Bots is what a zone does about automated visitors. What the zone does not have, as its plan decides, is nil or empty.
type Bots struct {
	// FightMode is Bot Fight Mode, which challenges what looks automated. It belongs to the Free plan, and may still be on after a zone left that.
	FightMode *bool `json:"fight_mode,omitempty"`

	// Definitely, Likely and Verified are what Super Bot Fight Mode does about requests by how sure Cloudflare is of them, and about the bots it knows as good: AllowBots, Block or, but for Verified, ManagedChallenge.
	Definitely string `json:"sbfm_definitely_automated,omitempty"`
	Likely     string `json:"sbfm_likely_automated,omitempty"`
	Verified   string `json:"sbfm_verified_bots,omitempty"`
	// Static has the three cover files such as images and scripts too.
	Static    *bool `json:"sbfm_static_resource_protection,omitempty"`
	WordPress *bool `json:"optimize_wordpress,omitempty"`
	// JavaScript has pages run a script that tells browsers from bots. Bot Fight Mode always does.
	JavaScript *bool `json:"enable_js,omitempty"`

	// Search, Agents and Training are what happens to what AI companies send, by what it is for: AllowAI, Block or BlockOnAds, and for Training also Disallow.
	Search   string `json:"ai_search,omitempty"`
	Agents   string `json:"ai_user,omitempty"`
	Training string `json:"ai_training,omitempty"`
	// PreferenceSync writes the three into the zone's robots.txt.
	PreferenceSync *bool `json:"bot_preference_sync_enabled,omitempty"`
	// Labyrinth leads crawlers that ignore the rules through a maze of links.
	Labyrinth *bool `json:"-"`

	// AIBots and ManagedRobots are what Search, Agents, Training and PreferenceSync took the place of. Cloudflare has deprecated them and still answers with them.
	AIBots        string `json:"ai_bots_protection,omitempty"`
	ManagedRobots *bool  `json:"is_robots_txt_managed,omitempty"`
}

// Super reports whether the zone has Super Bot Fight Mode.
func (b Bots) Super() bool { return b.Definitely != "" }

// botsBody is Bots as Cloudflare writes it.
type botsBody struct {
	Bots
	Crawlers string `json:"crawler_protection,omitempty"`
	// Stale is what another plan left on.
	Stale *struct {
		FightMode bool `json:"fight_mode"`
	} `json:"stale_zone_configuration,omitempty"`
}

// bots sends a request about the zone's bot settings, and reads those it answers. The SDK takes the answer for one of four plans' and drops what that plan should not have.
func (c *Client) bots(ctx context.Context, method, zoneID string, in any) (Bots, error) {
	var out botsBody
	if err := c.session.JSON(ctx, method, "zones/"+url.PathEscape(zoneID)+"/bot_management", nil, in, &out); err != nil {
		return Bots{}, err
	}
	b := out.Bots
	if out.Crawlers != "" {
		b.Labyrinth = new(out.Crawlers == "enabled")
	}
	if b.FightMode == nil && out.Stale != nil && out.Stale.FightMode {
		b.FightMode = new(true)
	}
	return b, nil
}

// Bots returns what the zone does about automated visitors.
func (c *Client) Bots(ctx context.Context, zoneID string) (Bots, error) {
	return c.bots(ctx, http.MethodGet, zoneID, nil)
}

// SetBots changes the settings that change has, leaves those that are nil or empty in it, and returns them all.
func (c *Client) SetBots(ctx context.Context, zoneID string, change Bots) (Bots, error) {
	body := botsBody{Bots: change}
	if change.Labyrinth != nil {
		body.Crawlers = "disabled"
		if *change.Labyrinth {
			body.Crawlers = "enabled"
		}
	}
	now, err := c.bots(ctx, http.MethodPut, zoneID, body)
	if err == nil && now == (Bots{}) {
		// An answer without the settings must not pass for a zone that has none.
		return c.Bots(ctx, zoneID)
	}
	return now, err
}

// Event is a request that a security feature acted on or logged.
type Event struct {
	Time   time.Time
	Action string
	// Source is the feature that acted, such as "firewallCustom", and RuleID its rule, whose Description is empty for most sources.
	Source, RuleID, Description string
	IP                          string
	// Country is two letters, ASN the number of the visitor's network.
	Country, ASN              string
	Method, Host, Path, Query string
	UserAgent                 string
	// Ray names the request, and part tells apart the events of one request.
	Ray  string
	part int
}

// Key tells an event apart from every other.
func (e Event) Key() string {
	return e.Ray + " " + e.RuleID + " " + strconv.Itoa(e.part) + " " + e.Time.Format(time.RFC3339Nano) + e.IP
}

// EventPart is what events can be chosen and counted by.
type EventPart string

const (
	ByIP      EventPart = "clientIP"
	ByCountry EventPart = "clientCountryName"
	ByPath    EventPart = "clientRequestPath"
	ByHost    EventPart = "clientRequestHTTPHost"
	ByRule    EventPart = "ruleId"
)

// EventParts are all of them.
var EventParts = []EventPart{ByIP, ByCountry, ByPath, ByHost, ByRule}

// Part returns what the event has for by, which is empty where it has none.
func (e Event) Part(by EventPart) string {
	switch by {
	case ByIP:
		return e.IP
	case ByCountry:
		return e.Country
	case ByPath:
		return e.Path
	case ByHost:
		return e.Host
	case ByRule:
		return e.RuleID
	}
	return ""
}

// EventQuery chooses events: those from Since to Until, both included, with exactly what the other fields have unless they are empty.
type EventQuery struct {
	Since, Until time.Time
	Action       string
	// Country is two letters, and Path has no query.
	IP, Country, Path, Host, RuleID string
}

// part is the field of q that chooses by by.
func (q *EventQuery) part(by EventPart) *string {
	switch by {
	case ByIP:
		return &q.IP
	case ByCountry:
		return &q.Country
	case ByPath:
		return &q.Path
	case ByHost:
		return &q.Host
	}
	return &q.RuleID
}

// Part returns what q chooses by by, empty where it leaves all.
func (q EventQuery) Part(by EventPart) string { return *q.part(by) }

// With returns q choosing only the events that have value for by, or all again when it is empty.
func (q EventQuery) With(by EventPart, value string) EventQuery {
	*q.part(by) = value
	return q
}

// variables are the values of the ones q declares.
func (q EventQuery) variables(zoneID string) map[string]any {
	v := map[string]any{"zone": zoneID, "since": q.Since.UTC().Format(time.RFC3339), "until": q.Until.UTC().Format(time.RFC3339), "action": q.Action}
	for _, by := range EventParts {
		if value := q.Part(by); value != "" {
			v[string(by)] = value
		}
	}
	return v
}

// declared are the variables of a query with q's filter, by the types Cloudflare documents.
func (q EventQuery) declared() string {
	s := "($zone: string, $since: Time, $until: Time, $action: string"
	for _, by := range EventParts {
		if q.Part(by) != "" {
			s += ", $" + string(by) + ": string"
		}
	}
	return s + ")"
}

// filter is q's filter in a query, which names only what it chooses by.
func (q EventQuery) filter() string {
	s := "{datetime_geq: $since, datetime_leq: $until"
	if q.Action != "" {
		s += ", action: $action"
	}
	for _, by := range EventParts {
		if q.Part(by) != "" {
			s += ", " + string(by) + ": $" + string(by)
		}
	}
	return s + "}"
}

// EventLimit is the most events Events returns at once.
const EventLimit = 100

// Cloudflare's documentation shows these of an event's fields, and only other clients of the API the ones in moreFields.
const (
	eventFields = "action clientAsn clientCountryName clientIP clientRequestPath clientRequestQuery datetime source userAgent"
	moreFields  = " clientRequestHTTPHost clientRequestHTTPMethodName description matchIndex rayName ruleId"
)

// Events returns the newest events q chooses, at most EventLimit. For older ones ask again with Until at the last one's time, and leave out those already there. Cloudflare keeps events for a time that depends on the zone's plan, and may give a sample of many.
func (c *Client) Events(ctx context.Context, zoneID string, q EventQuery) ([]Event, error) {
	list, err := c.events(ctx, zoneID, q, eventFields+moreFields)
	if err != nil && strings.Contains(err.Error(), "unknown field") {
		return c.events(ctx, zoneID, q, eventFields)
	}
	return list, err
}

// AllEvents returns every event q chooses, the newest first, EventLimit at a time. progress, unless nil, hears of how many there are so far. Of a second with more events than Cloudflare gives at once, only the newest are among them, and crowded is then set.
func (c *Client) AllEvents(ctx context.Context, zoneID string, q EventQuery, progress func(events int)) (all []Event, crowded bool, err error) {
	seen := map[string]bool{}
	for {
		list, err := c.Events(ctx, zoneID, q)
		if err != nil {
			return nil, false, err
		}
		before := len(all)
		for _, e := range list {
			if !seen[e.Key()] {
				seen[e.Key()] = true
				all = append(all, e)
			}
		}
		if progress != nil {
			progress(len(all))
		}
		if len(list) < EventLimit {
			return all, crowded, nil
		}
		if q.Until = list[len(list)-1].Time; len(all) == before {
			crowded = true
			q.Until = q.Until.Truncate(time.Second).Add(-time.Second)
		}
		if q.Until.Before(q.Since) {
			return all, crowded, nil
		}
	}
}

func (c *Client) events(ctx context.Context, zoneID string, q EventQuery, fields string) ([]Event, error) {
	var out struct {
		Viewer struct {
			Zones []struct {
				Events []struct {
					Action      string    `json:"action"`
					ASN         string    `json:"clientAsn"`
					Country     string    `json:"clientCountryName"`
					IP          string    `json:"clientIP"`
					Host        string    `json:"clientRequestHTTPHost"`
					Method      string    `json:"clientRequestHTTPMethodName"`
					Path        string    `json:"clientRequestPath"`
					Query       string    `json:"clientRequestQuery"`
					Time        time.Time `json:"datetime"`
					Description string    `json:"description"`
					Part        int       `json:"matchIndex"`
					Ray         string    `json:"rayName"`
					RuleID      string    `json:"ruleId"`
					Source      string    `json:"source"`
					UserAgent   string    `json:"userAgent"`
				} `json:"firewallEventsAdaptive"`
			} `json:"zones"`
		} `json:"viewer"`
	}
	query := "query Events" + q.declared() + ` {
  viewer { zones(filter: {zoneTag: $zone}) { firewallEventsAdaptive(filter: ` + q.filter() + `, limit: ` + strconv.Itoa(EventLimit) + `, orderBy: [datetime_DESC]) { ` + fields + ` } } }
}`
	if err := c.session.GraphQL(ctx, query, q.variables(zoneID), &out); err != nil {
		return nil, err
	}
	list := []Event{}
	for _, z := range out.Viewer.Zones {
		for _, e := range z.Events {
			list = append(list, Event{Time: e.Time, Action: e.Action, Source: e.Source, RuleID: e.RuleID, Description: e.Description, IP: e.IP, Country: e.Country, ASN: e.ASN,
				Method: e.Method, Host: e.Host, Path: e.Path, Query: e.Query, UserAgent: e.UserAgent, Ray: e.Ray, part: e.Part})
		}
	}
	return list, nil
}

// ActionCount is how many events had an action.
type ActionCount struct {
	Action string
	Count  int
}

// EventCounts returns how many events each action had from Since to Until, the most first. Zones on the Free plan are refused; Tally counts the events at hand instead.
func (c *Client) EventCounts(ctx context.Context, zoneID string, q EventQuery) ([]ActionCount, error) {
	var out struct {
		Viewer struct {
			Zones []struct {
				Groups []struct {
					Count      int `json:"count"`
					Dimensions struct {
						Action string `json:"action"`
					} `json:"dimensions"`
				} `json:"firewallEventsAdaptiveGroups"`
			} `json:"zones"`
		} `json:"viewer"`
	}
	query := "query EventCounts" + q.declared() + ` {
  viewer { zones(filter: {zoneTag: $zone}) { firewallEventsAdaptiveGroups(filter: ` + q.filter() + `, limit: 50, orderBy: [count_DESC]) { count dimensions { action } } } }
}`
	if err := c.session.GraphQL(ctx, query, q.variables(zoneID), &out); err != nil {
		return nil, err
	}
	list := []ActionCount{}
	for _, z := range out.Viewer.Zones {
		for _, g := range z.Groups {
			list = append(list, ActionCount{Action: g.Dimensions.Action, Count: g.Count})
		}
	}
	return list, nil
}

// Tally counts events by their action, the most first.
func Tally(events []Event) []ActionCount {
	counts := map[string]int{}
	for _, e := range events {
		counts[e.Action]++
	}
	list := make([]ActionCount, 0, len(counts))
	for _, action := range slices.Sorted(maps.Keys(counts)) {
		list = append(list, ActionCount{Action: action, Count: counts[action]})
	}
	slices.SortStableFunc(list, func(a, b ActionCount) int { return b.Count - a.Count })
	return list
}

// EventShare is how many events had Value.
type EventShare struct {
	Value string
	Count int
}

// TopLimit is the most shares TopEvents and TopOf return.
const TopLimit = 15

// TopEvents returns what most of the events q chooses have for by, the most first, without those that have nothing, such as the rule of an event no rule caused. Zones on the Free plan are refused; TopOf counts the events at hand instead.
func (c *Client) TopEvents(ctx context.Context, zoneID string, q EventQuery, by EventPart) ([]EventShare, error) {
	var out struct {
		Viewer struct {
			Zones []struct {
				Groups []struct {
					Count      int `json:"count"`
					Dimensions struct {
						Value string `json:"value"`
					} `json:"dimensions"`
				} `json:"firewallEventsAdaptiveGroups"`
			} `json:"zones"`
		} `json:"viewer"`
	}
	query := "query EventTop" + q.declared() + ` {
  viewer { zones(filter: {zoneTag: $zone}) { firewallEventsAdaptiveGroups(filter: ` + q.filter() + `, limit: ` + strconv.Itoa(TopLimit+1) + `, orderBy: [count_DESC]) { count dimensions { value: ` + string(by) + ` } } } }
}`
	if err := c.session.GraphQL(ctx, query, q.variables(zoneID), &out); err != nil {
		return nil, err
	}
	list := []EventShare{}
	for _, z := range out.Viewer.Zones {
		for _, g := range z.Groups {
			if g.Dimensions.Value != "" && len(list) < TopLimit {
				list = append(list, EventShare{g.Dimensions.Value, g.Count})
			}
		}
	}
	return list, nil
}

// uncounted reports whether err refuses the counts of events that Events can still list: those of a plan without counts, or by a part Cloudflare does not count by.
func uncounted(err error) bool {
	return err != nil && (strings.Contains(err.Error(), "does not have access") || strings.Contains(err.Error(), "unknown field"))
}

// TopOf counts events by what they have for by, as TopEvents does.
func TopOf(events []Event, by EventPart) []EventShare {
	counts := map[string]int{}
	for _, e := range events {
		if value := e.Part(by); value != "" {
			counts[value]++
		}
	}
	list := make([]EventShare, 0, len(counts))
	for _, value := range slices.Sorted(maps.Keys(counts)) {
		list = append(list, EventShare{value, counts[value]})
	}
	slices.SortStableFunc(list, func(a, b EventShare) int { return b.Count - a.Count })
	return list[:min(len(list), TopLimit)]
}
