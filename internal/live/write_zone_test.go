package live

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo-cloudflare/services/email"
	"github.com/nsgo-dev/nsgo-cloudflare/services/rules"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// host is a name in the zone that has no DNS record, so nobody gets there.
func (b *bench) host(ctx context.Context) string {
	b.Helper()
	if b.zone == "" {
		b.Skip("no zone to write to")
	}
	z, err := zones.NewClient(b.s).Get(ctx, b.zone)
	b.begin("zone", err)
	return b.name + "." + z.Name
}

// writeRules adds two rules of every kind that are off and match no visitor, and leaves the zone's rules as they were.
func writeRules(b *bench, ctx context.Context) {
	c, host := rules.NewClient(b.s), b.host(ctx)
	text := func(s string) *rules.Value { return &rules.Value{Text: s} }
	for phase, rule := range map[rules.Phase]rules.Rule{
		rules.Redirects:       {Redirect: rules.Redirect{Target: rules.Value{Text: "https://example.com/"}, Status: 302}},
		rules.Rewrites:        {Path: text("/new"), Query: text("a=1")},
		rules.Configuration:   {Config: map[string]string{"email_obfuscation": rules.Off}},
		rules.Origins:         {Origin: rules.Origin{Port: 8443}},
		rules.RequestHeaders:  {Headers: []rules.Header{{Name: "X-Flaredeck", Operation: rules.SetHeader, Value: rules.Value{Text: "1"}}, {Name: "X-Old", Operation: rules.RemoveHeader}}},
		rules.CacheRules:      {Cache: rules.Cache{Eligibility: rules.Eligible, Edge: rules.TTL{Mode: rules.OverrideOrigin, Time: 2 * time.Hour}, Browser: rules.TTL{Mode: rules.OverrideOrigin, Time: 24 * time.Hour}}},
		rules.ResponseHeaders: {Headers: []rules.Header{{Name: "X-Flaredeck", Operation: rules.AddHeader, Value: rules.Value{Text: "http.host", Dynamic: true}}}},
		rules.Compression:     {Compression: []string{"brotli", "gzip"}},
	} {
		kind := strings.TrimPrefix(string(phase), "http_")
		before, err := c.Rules(ctx, b.zone, phase)
		b.begin(kind+" rules", err)
		rule.Description, rule.Expression = b.name, `(http.host eq "`+host+`")`
		set, err := c.AddRule(ctx, b.zone, phase, rule)
		if err != nil {
			b.tell(kind+" add", err)
			continue
		}
		find := func(set rules.Ruleset, name string) int {
			return slices.IndexFunc(set.Rules, func(r rules.Rule) bool { return r.Description == name })
		}
		i := find(set, b.name)
		if i < 0 {
			b.Fatalf("%s: the new rule is not in the answer", kind)
		}
		first, setID := set.Rules[i], set.ID
		ids := []string{first.ID}
		b.later(kind+" rules", func(ctx context.Context) error {
			for _, id := range ids {
				if _, err := c.DeleteRule(ctx, b.zone, phase, setID, id); err != nil {
					return err
				}
			}
			// A second time is no error.
			after, err := c.DeleteRule(ctx, b.zone, phase, setID, first.ID)
			if err != nil {
				return err
			}
			if !slices.EqualFunc(before.Rules, after.Rules, func(a, b rules.Rule) bool { return a.ID == b.ID && a.Same(b) }) {
				b.Errorf("%s: the zone's own rules are not what they were", kind)
			}
			if before.ID != "" || len(after.Rules) > 0 || b.demo() {
				return nil
			}
			// The zone had no rules of this kind, so the empty set is of this check's making too.
			return b.s.JSON(ctx, http.MethodDelete, "zones/"+b.zone+"/rulesets/"+setID, nil, nil, nil)
		})
		want := rule
		want.ID, want.Action = first.ID, first.Action
		b.is(kind+" add", first.Same(want) && !first.Enabled && len(set.Rules) == len(before.Rules)+1 && i == len(set.Rules)-1)

		rule.Description = b.name + "-b"
		set, err = c.AddRule(ctx, b.zone, phase, rule)
		b.do(kind+" add another", err)
		i = find(set, b.name+"-b")
		if i < 0 {
			b.Fatalf("%s: the second rule is not in the answer", kind)
		}
		second := set.Rules[i].ID
		ids = append(ids, second)
		set, err = c.MoveRule(ctx, b.zone, setID, second, first.ID)
		b.do(kind+" move", err)
		b.is(kind+" move", len(set.Rules) == len(before.Rules)+2 && set.Rules[len(set.Rules)-2].ID == second && set.Rules[len(set.Rules)-1].Same(first))
		set, err = c.MoveRule(ctx, b.zone, setID, second, "")
		b.do(kind+" move last", err)
		b.is(kind+" move last", len(set.Rules) > 0 && set.Rules[len(set.Rules)-1].ID == second)

		set, err = c.EditRule(ctx, b.zone, phase, first.ID, func(r *rules.Rule) error { r.Description = b.name + "-c"; return nil })
		b.do(kind+" edit", err)
		want = first
		want.Description = b.name + "-c"
		i = find(set, b.name+"-c")
		b.is(kind+" edit", i >= 0 && set.Rules[i].ID == first.ID && set.Rules[i].Same(want))

		switch phase {
		case rules.Redirects:
			_, err = c.EditRule(ctx, b.zone, phase, first.ID, func(r *rules.Rule) error { r.Expression = `http.host eq "`; return nil })
			b.tell("a broken expression", err)
			if err == nil && !b.demo() {
				b.Error("Cloudflare took a broken expression")
			}
			now, err := c.Rules(ctx, b.zone, phase)
			b.do("rules", err)
			i = find(now, b.name+"-c")
			b.is("rules after it", i >= 0 && (now.Rules[i].Same(want) || b.demo()))
			_, err = c.MoveRule(ctx, b.zone, setID, second, strings.Repeat("0", 32))
			b.tell("move before no rule", err)
		case rules.CacheRules:
			_, err = c.EditRule(ctx, b.zone, phase, first.ID, func(r *rules.Rule) error { r.Cache.Eligibility = rules.Bypass; return nil })
			b.tell("bypass with TTLs", err)
		}
	}
}

// writePageRules makes its two page rules itself, as the client only shows and deletes them.
func writePageRules(b *bench, ctx context.Context) {
	if b.demo() {
		b.Skip("cftest makes no page rules")
	}
	c, host := rules.NewClient(b.s), b.host(ctx)
	before, err := c.PageRules(ctx, b.zone)
	b.begin("page rules", err)
	for _, status := range []string{"active", "disabled"} {
		var made struct{ ID string }
		err := b.s.JSON(ctx, http.MethodPost, "zones/"+b.zone+"/pagerules", nil, map[string]any{
			"targets": []any{map[string]any{"target": "url", "constraint": map[string]any{"operator": "matches", "value": host + "/" + status + "/*"}}},
			"actions": []any{map[string]any{"id": "browser_check", "value": "on"}},
			"status":  status,
		}, &made)
		b.begin("create "+status, err)
		b.later(status+" page rule", func(ctx context.Context) error {
			if err := c.DeletePageRule(ctx, b.zone, made.ID); err != nil {
				return err
			}
			return c.DeletePageRule(ctx, b.zone, made.ID)
		})
	}
	got, err := c.PageRules(ctx, b.zone)
	b.do("page rules", err)
	b.is("page rules", len(got) == len(before)+2)
	for _, status := range []string{"active", "disabled"} {
		b.is(status, slices.ContainsFunc(got, func(r rules.PageRule) bool {
			return strings.Contains(r.Target, host+"/"+status) && r.Enabled == (status == "active") && len(r.Actions) == 1
		}))
	}
}

// writeEmail makes rules that are off, for an address nobody uses. Whether mail is routed, and the DNS records for it, stay as they are.
func writeEmail(b *bench, ctx context.Context) {
	c, host := email.NewClient(b.s), b.host(ctx)
	before, err := c.Rules(ctx, b.zone)
	b.begin("rules", err)
	rule := email.Rule{Name: b.name, Matchers: email.To(b.name + "@" + strings.TrimPrefix(host, b.name+".")), Actions: email.Do(email.Drop, "")}
	made, err := c.CreateRule(ctx, b.zone, rule)
	b.begin("create rule", err)
	b.later("rule", func(ctx context.Context) error {
		if err := c.DeleteRule(ctx, b.zone, made.ID); err != nil {
			return err
		}
		if err := c.DeleteRule(ctx, b.zone, made.ID); err != nil {
			return err
		}
		after, err := c.Rules(ctx, b.zone)
		if err == nil && len(after.List) != len(before.List) {
			b.Errorf("%d rules after, %d before", len(after.List), len(before.List))
		}
		return err
	})
	b.is("create rule", made.ID != "" && !made.Enabled && made.Source != email.SourceWrangler)
	_, err = c.UpdateRule(ctx, b.zone, made.ID, func(r *email.Rule) error { r.Name = b.name + "-b"; return nil })
	b.do("update", err)
	got, err := c.Rules(ctx, b.zone)
	b.do("rules", err)
	i := slices.IndexFunc(got.List, func(r email.Rule) bool { return r.ID == made.ID })
	if i < 0 {
		b.Fatal("the new rule is not listed")
	}
	address, kind, _, ok := got.List[i].Simple()
	b.is("update", ok && got.List[i].Name == b.name+"-b" && address == rule.Matchers[0].Value && kind == email.Drop && !got.List[i].Enabled)
	b.is("catch-all", got.CatchAll.ID == before.CatchAll.ID && got.CatchAll.Enabled == before.CatchAll.Enabled)

	again := func(what string, r email.Rule) {
		extra, err := c.CreateRule(ctx, b.zone, r)
		b.tell(what, err)
		if err == nil {
			b.later(what, func(ctx context.Context) error { return session.Gone(c.DeleteRule(ctx, b.zone, extra.ID)) })
		}
	}
	again("the same address again", rule)
	rule.Name, rule.Matchers, rule.Actions = b.name+"-w", email.To("w-"+rule.Matchers[0].Value), email.Do(email.Worker, b.name)
	again("a Worker that is not", rule)
}
