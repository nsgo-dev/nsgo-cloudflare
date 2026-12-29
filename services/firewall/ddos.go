package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/cloudflare/cloudflare-go/v7/rulesets"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/sdk"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// ddosPhase is that of Cloudflare's rules against HTTP floods, which run in every zone whatever it says about them.
const ddosPhase = "ddos_l7"

// How soon Cloudflare takes requests for an attack. DDoSOff still stops very large ones.
const (
	DDoSHigh   = "default"
	DDoSMedium = "medium"
	DDoSLow    = "low"
	DDoSOff    = "eoff"
)

// DDoS is what a zone changes about Cloudflare's protection against HTTP floods, for all requests and rules.
type DDoS struct {
	// Set is Cloudflare's ruleset, empty when the zone's catalogue has none, and RuleID the zone's rule that changes it, empty while everything is as Cloudflare has it.
	Set, RuleID string
	// Sensitivity is DDoSHigh, which is Cloudflare's own, or another of the levels.
	Sensitivity string
	// Action is what every rule of the set does, each its own when empty.
	Action string
	// Changes is how many single rules and tags the zone changes, and Partial whether it has other changes for some requests only. Client keeps both.
	Changes int
	Partial bool
}

// ErrDDoSChanged is a change of a protection that is no longer as it was read.
var ErrDDoSChanged = errors.New("the DDoS protection was changed elsewhere")

// ddosOf returns what the rules of the phase change, and where the rule is that holds for all requests, or -1. One that is off changes nothing.
func ddosOf(rules []Rule) (DDoS, int) {
	d := DDoS{Sensitivity: DDoSHigh}
	at := slices.IndexFunc(rules, func(r Rule) bool { return r.Enabled && r.Action == execute && r.Expression == "true" })
	for i, r := range rules {
		d.Partial = d.Partial || r.Enabled && i != at
	}
	if at < 0 {
		return d, at
	}
	params := object(rules[at].rawFields()["action_parameters"])
	changes := object(params["overrides"])
	d.RuleID = rules[at].ID
	_ = json.Unmarshal(params["id"], &d.Set)
	_ = json.Unmarshal(changes["action"], &d.Action)
	_ = json.Unmarshal(changes["sensitivity_level"], &d.Sensitivity)
	d.Changes = len(objects(changes["rules"])) + len(objects(changes["categories"]))
	return d, at
}

// DDoS returns what the zone changes about the protection against HTTP floods.
func (c *Client) DDoS(ctx context.Context, zoneID string) (DDoS, error) {
	entry, err := c.entry(ctx, zoneID, ddosPhase)
	if err != nil {
		return DDoS{}, err
	}
	d, _ := ddosOf(entry.Rules)
	if d.Set != "" {
		return d, nil
	}
	catalogue, err := session.All(ctx, c.sets.ListAutoPaging(ctx, rulesets.RulesetListParams{ZoneID: sdk.String(zoneID)}))
	if err != nil {
		return DDoS{}, err
	}
	if i := slices.IndexFunc(catalogue, func(r rulesets.RulesetListResponse) bool {
		return r.Kind == rulesets.KindManaged && r.Phase == rulesets.PhaseDDoSL7
	}); i >= 0 {
		d.Set = catalogue[i].ID
	}
	return d, nil
}

// SetDDoS puts the sensitivity and the action of next in the place of those of was, which DDoS returned, and keeps every other change. Where nothing is left to change, the zone's rule goes. A protection that was changed since is ErrDDoSChanged.
func (c *Client) SetDDoS(ctx context.Context, zoneID string, was, next DDoS) error {
	entry, err := c.entry(ctx, zoneID, ddosPhase)
	if err != nil {
		return err
	}
	now, at := ddosOf(entry.Rules)
	if now.RuleID != was.RuleID || now.Sensitivity != was.Sensitivity || now.Action != was.Action {
		return ErrDDoSChanged
	}
	write := func(changes map[string]json.RawMessage) {
		put(changes, "action", next.Action)
		put(changes, "sensitivity_level", next.Sensitivity)
		if next.Sensitivity == DDoSHigh {
			delete(changes, "sensitivity_level")
		}
	}
	if at < 0 {
		changes := map[string]json.RawMessage{}
		if write(changes); len(changes) == 0 {
			return nil
		}
		params := map[string]json.RawMessage{"id": encode(was.Set), "overrides": encode(changes)}
		_, err := c.addTo(ctx, zoneID, ddosPhase, map[string]json.RawMessage{"action": encode(execute), "action_parameters": encode(params), "expression": encode("true"), "enabled": encode(true)}, false)
		return err
	}
	changes := object(object(entry.Rules[at].rawFields()["action_parameters"])["overrides"])
	if write(changes); len(changes) == 0 {
		_, err := c.remove(ctx, zoneID, ddosPhase, entry.ID, now.RuleID)
		return err
	}
	return c.editManaged(ctx, zoneID, ddosPhase, now.RuleID, func(_ Rule, fields map[string]json.RawMessage) error {
		params := object(fields["action_parameters"])
		changes := object(params["overrides"])
		write(changes)
		params["overrides"] = encode(changes)
		fields["action_parameters"] = encode(params)
		return nil
	})
}
