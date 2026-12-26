package firewall_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
)

func ddos(t *testing.T, s *cftest.Server, zone string) firewall.DDoS {
	t.Helper()
	d, err := firewall.NewClient(s.Session()).DDoS(t.Context(), zone)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestDDoSClient makes the zone's rule with the first change, takes it away with the last, and keeps the changes of single rules in it.
func TestDDoSClient(t *testing.T) {
	s := cftest.Demo()
	c, ctx := firewall.NewClient(s.Session()), t.Context()
	d := ddos(t, s, cftest.ZoneID)
	if d.Set == "" || d.RuleID != "" || d.Sensitivity != firewall.DDoSHigh || d.Action != "" {
		t.Fatalf("DDoS = %+v", d)
	}
	next := d
	if err := c.SetDDoS(ctx, cftest.ZoneID, d, next); err != nil || ddos(t, s, cftest.ZoneID).RuleID != "" {
		t.Fatalf("changing nothing made a rule, or %v", err)
	}
	next.Sensitivity = firewall.DDoSLow
	if err := c.SetDDoS(ctx, cftest.ZoneID, d, next); err != nil {
		t.Fatal(err)
	}
	low := ddos(t, s, cftest.ZoneID)
	if low.RuleID == "" || low.Sensitivity != firewall.DDoSLow {
		t.Fatalf("after the change: %+v", low)
	}
	if err := c.SetDDoS(ctx, cftest.ZoneID, d, next); !errors.Is(err, firewall.ErrDDoSChanged) {
		t.Errorf("a change of what was = %v", err)
	}
	next = low
	next.Sensitivity, next.Action = firewall.DDoSHigh, firewall.Block
	if err := c.SetDDoS(ctx, cftest.ZoneID, low, next); err != nil {
		t.Fatal(err)
	}
	block := ddos(t, s, cftest.ZoneID)
	if block.Action != firewall.Block || block.Sensitivity != firewall.DDoSHigh || block.RuleID != low.RuleID {
		t.Fatalf("after the second change: %+v", block)
	}
	next.Action = ""
	if err := c.SetDDoS(ctx, cftest.ZoneID, block, next); err != nil {
		t.Fatal(err)
	}
	if d := ddos(t, s, cftest.ZoneID); d.RuleID != "" || d.Sensitivity != firewall.DDoSHigh {
		t.Errorf("without a change left: %+v", d)
	}
	next.Action = firewall.Log
	if err := c.SetDDoS(ctx, cftest.ZoneID, ddos(t, s, cftest.ZoneID), next); err == nil {
		t.Error("a zone without the enterprise plan can log alone")
	}

	kept := map[string]any{"id": "f1", "action": "execute", "expression": "true", "enabled": true, "action_parameters": map[string]any{"id": "set", "version": "latest", "overrides": map[string]any{"sensitivity_level": "low",
		"rules": []any{map[string]any{"id": "r", "sensitivity_level": "medium"}}, "future": 1}}}
	s.Handle("GET /zones/{zone}/rulesets/phases/{phase}/entrypoint", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "s1", "rules": []any{kept, map[string]any{"id": "f2", "action": "execute", "expression": "ssl"}}})
	})
	var sent string
	s.Handle("PATCH /zones/{zone}/rulesets/{ruleset}/rules/{rule}", func(r *cftest.Request) cftest.Response {
		sent = string(r.Body)
		return cftest.Result(map[string]any{"id": "s1"})
	})
	kept["enabled"] = false
	if d := ddos(t, s, cftest.ZoneID); d.RuleID != "" || d.Sensitivity != firewall.DDoSHigh || d.Changes != 0 || !d.Partial {
		t.Errorf("with its rule off: %+v", d)
	}
	kept["enabled"] = true
	was := ddos(t, s, cftest.ZoneID)
	if was.Changes != 1 || !was.Partial || was.Set != "set" {
		t.Errorf("the zone's own changes are %+v", was)
	}
	next = was
	next.Sensitivity = firewall.DDoSHigh
	if err := c.SetDDoS(ctx, cftest.ZoneID, was, next); err != nil || !strings.Contains(sent, `"future":1`) || !strings.Contains(sent, `"medium"`) || !strings.Contains(sent, `"latest"`) || strings.Contains(sent, `"low"`) {
		t.Errorf("sent %s, %v", sent, err)
	}
}

func TestDDoS(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		s := cftest.Demo()
		app := openManaged(t, s, cftest.ZoneID, width)
		app.WaitFor("id:ddos >> text:High", wait)
		app.ScrollIntoView("id:ddos")
		app.Press("id:ddos")
		app.WaitFor("id:ddos-form", wait)
		if app.Enabled("id:ddos-form-submit") {
			t.Error("there is something to save before a change")
		}
		pick(app, "ddos-sensitivity", "Essentially off")
		app.WaitFor("id:ddos-off", wait)
		pick(app, "ddos-sensitivity", "Medium")
		pick(app, "ddos-action", "Block")
		app.Press("id:ddos-form-submit")
		app.WaitForGone("id:ddos-form", wait)
		app.WaitFor("id:ddos >> text:Medium", wait)
		if d := ddos(t, s, cftest.ZoneID); d.Sensitivity != firewall.DDoSMedium || d.Action != firewall.Block {
			t.Errorf("saved %+v", d)
		}
	}
	// A token that may not see these rulesets leaves the others to use.
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/rulesets/phases/ddos_l7/entrypoint", func(*cftest.Request) cftest.Response { return cftest.Refuse(403, 10000, "Authentication error") })
	app := openManaged(t, s, cftest.ZoneID, 1000)
	app.WaitFor("id:ddos >> text:/lacks the permission/", wait)
	if !app.Exists("id:set-" + managedSet) {
		t.Error("the managed rules are gone")
	}
	if slices.Contains(app.Texts(), "High") {
		t.Error("a sensitivity nobody knows shows")
	}
}

func TestLookDDoS(t *testing.T) {
	for name, width := range map[string]core.Points{"": 1000, "phone-": 360} {
		t.Run(name, func(t *testing.T) {
			app := openManaged(t, cftest.Demo(), cftest.ZoneID, width)
			app.WaitFor("id:ddos >> text:High", wait)
			app.ScrollIntoView("id:ddos")
			app.Advance(time.Second)
			app.Screenshot(name + "ddos")
			app.Press("id:ddos")
			app.WaitFor("id:ddos-form", wait)
			pick(app, "ddos-sensitivity", "Low")
			app.Advance(time.Second)
			app.Screenshot(name + "ddos-form")
		})
	}
}
