package firewall_test

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
)

// demoOn is the demo with its zone on plan.
func demoOn(plan string) *cftest.Server {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}", func(r *cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": r.PathValue("zone"), "name": "example.com", "plan": map[string]any{"legacy_id": plan}})
	})
	return s
}

// fill puts text in a field in place of what it has.
func fill(app *nsgotest.App, field, text string) {
	app.Clear(field)
	app.Type(field, text)
}

func limits(t *testing.T, s *cftest.Server) firewall.Ruleset {
	t.Helper()
	set, err := firewall.NewClient(s.Session()).RateLimits(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// TestRateLimitClient makes the first rule of a zone, which makes the ruleset, then changes, moves and deletes rules.
func TestRateLimitClient(t *testing.T) {
	s := demoOn("business")
	c := firewall.NewClient(s.Session())
	set, err := c.AddRateLimit(t.Context(), otherZone, firewall.Rule{Description: "Search", Expression: `http.request.uri.path eq "/search"`, Action: firewall.Block, Enabled: true,
		Limit: &firewall.RateLimit{Requests: 20, Period: time.Minute, Timeout: 10 * time.Minute, Characteristics: []string{firewall.IP}, Counting: "http.response.code eq 404", OriginOnly: true}})
	if err != nil || len(set.Rules) != 1 {
		t.Fatalf("%+v, %v", set, err)
	}
	want := firewall.RateLimit{Requests: 20, Period: time.Minute, Timeout: 10 * time.Minute, Characteristics: []string{firewall.ColoID, firewall.IP}, Counting: "http.response.code eq 404", OriginOnly: true}
	if got := *set.Rules[0].Limit; !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	set, err = c.EditRateLimit(t.Context(), otherZone, set.Rules[0].ID, func(r *firewall.Rule) error {
		r.Action, r.Limit.Timeout, r.Limit.Counting, r.Limit.OriginOnly = firewall.ManagedChallenge, 0, "", false
		return nil
	})
	want.Timeout, want.Counting, want.OriginOnly = 0, "", false
	if err != nil || set.Rules[0].Action != firewall.ManagedChallenge || !reflect.DeepEqual(*set.Rules[0].Limit, want) {
		t.Fatalf("%+v, %v", set.Rules, err)
	}

	set = limits(t, s)
	if set, err = c.MoveRule(t.Context(), cftest.ZoneID, set.ID, set.Rules[0].ID, ""); err != nil || !slices.Equal(names(set), []string{"Sign-in attempts", "API"}) {
		t.Fatalf("%q, %v", names(set), err)
	}
	first := set.Rules[0].ID
	for range 2 {
		// Deleting it again finds it gone, which is no failure.
		if set, err = c.DeleteRateLimit(t.Context(), cftest.ZoneID, set.ID, first); err != nil || !slices.Equal(names(set), []string{"API"}) {
			t.Fatalf("%q, %v", names(set), err)
		}
	}
}

// TestAllowance has the fake refuse what each plan is said not to have, and take what it has.
func TestAllowance(t *testing.T) {
	for _, plan := range []string{"free", "pro", "business", "enterprise"} {
		t.Run(plan, func(t *testing.T) {
			c := firewall.NewClient(demoOn(plan).Session())
			a, err := c.Allowance(t.Context(), cftest.ZoneID)
			if err != nil || !reflect.DeepEqual(a, firewall.AllowanceOf(plan)) {
				t.Fatalf("%+v, %v", a, err)
			}
			if partner := firewall.AllowanceOf("partners_" + plan); !reflect.DeepEqual(a, partner) {
				t.Errorf("a partner's plan allows %+v", partner)
			}
			rule := firewall.Rule{Expression: "ssl", Action: firewall.Block, Limit: &firewall.RateLimit{Requests: 5, Characteristics: []string{firewall.IP}}}
			set, err := c.RateLimits(t.Context(), cftest.ZoneID)
			if err != nil {
				t.Fatal(err)
			}
			try := func(change func(r *firewall.Rule)) error {
				_, err := c.EditRateLimit(t.Context(), cftest.ZoneID, set.Rules[0].ID, func(r *firewall.Rule) error {
					limit := *rule.Limit
					limit.Period, limit.Timeout = a.Periods[0], a.Timeouts[0]
					r.Action, r.Limit = rule.Action, &limit
					change(r)
					return nil
				})
				return err
			}
			for _, period := range a.Periods {
				if err := try(func(r *firewall.Rule) { r.Limit.Period, r.Limit.Timeout = period, a.Timeouts[len(a.Timeouts)-1] }); err != nil {
					t.Errorf("a period of %v: %v", period, err)
				}
			}
			for _, action := range a.Actions {
				if err := try(func(r *firewall.Rule) {
					if r.Action = action; action != firewall.Block {
						r.Limit.Timeout = 0
					}
				}); err != nil {
					t.Errorf("%s: %v", action, err)
				}
			}
			for name, test := range map[string]struct {
				allowed bool
				change  func(r *firewall.Rule)
			}{
				"a longer period": {a.Periods[len(a.Periods)-1] >= time.Hour, func(r *firewall.Rule) { r.Limit.Period, r.Limit.Timeout = time.Hour, 24*time.Hour }},
				"throttling":      {a.Throttle, func(r *firewall.Rule) { r.Limit.Timeout = 0 }},
				"visitors":        {a.Visitors, func(r *firewall.Rule) { r.Limit.Characteristics = []string{firewall.Visitor} }},
				"countries":       {a.Anything, func(r *firewall.Rule) { r.Limit.Characteristics = []string{"ip.src.country"} }},
				"counting":        {a.Counting, func(r *firewall.Rule) { r.Limit.Counting = "http.response.code eq 404" }},
				"logging":         {slices.Contains(a.Actions, firewall.Log), func(r *firewall.Rule) { r.Action, r.Limit.Timeout = firewall.Log, 0 }},
			} {
				if err := try(test.change); (err == nil) != test.allowed {
					t.Errorf("%s: allowed is %v, and the answer %v", name, test.allowed, err)
				}
			}
		})
	}
}

// TestAddLimit adds a rule on the Free plan, whose form offers only what that plan has.
func TestAddLimit(t *testing.T) {
	s := demoOn("free")
	app := startZone(t, s, otherZone, 1000, false)
	app.Press("text:Rate limits")
	app.WaitFor("id:no-limits", wait)
	app.Press("id:add")
	app.WaitFor("id:rule-page", wait)
	// The form offers everything until the plan is known.
	app.WaitForGone("id:limit-counts", wait)
	if app.Exists("id:limit-keys") {
		t.Error("the form offers what the plan does not have")
	}
	for field, options := range map[string]int{"limit-period": 1, "limit-timeout": 1, "limit-by": 1, "form-action": 1} {
		app.Press("id:" + field)
		app.WaitFor("id:"+field+"-0", wait)
		if app.Exists("id:" + field + "-" + string(rune('0'+options))) {
			t.Errorf("%s has more than %d choices", field, options)
		}
		app.Press("id:" + field + "-0")
		app.WaitForGone("id:"+field+"-0", wait)
	}
	app.Type("id:form-name", "Sign-in")
	app.Type("id:expression", `http.request.uri.path eq "/login"`)
	if app.Enabled("id:form-save") {
		t.Fatal("a rule without a number of requests can be saved")
	}
	app.Type("id:limit-most", "0")
	app.WaitFor("text:A whole number, 1 or more", wait)
	fill(app, "id:limit-most", "8")
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", wait)
	app.WaitFor("text:8 requests in 10 seconds", wait)
	if app.Enabled("id:add") {
		t.Error("a second rule is offered")
	}
	set, err := firewall.NewClient(s.Session()).RateLimits(t.Context(), otherZone)
	want := firewall.RateLimit{Requests: 8, Period: 10 * time.Second, Timeout: 10 * time.Second, Characteristics: []string{firewall.ColoID, firewall.IP}}
	if err != nil || len(set.Rules) != 1 || !set.Rules[0].Enabled || set.Rules[0].Action != firewall.Block || !reflect.DeepEqual(*set.Rules[0].Limit, want) {
		t.Fatalf("%+v, %v", set, err)
	}
}

// TestEditLimit changes a rule's limit on a plan with everything, the time it acts for following the period and the action.
func TestEditLimit(t *testing.T) {
	s := demoOn("enterprise")
	app := start(t, s)
	app.Press("text:Rate limits")
	app.WaitFor("text:Sign-in attempts", wait)
	app.Press("text:Sign-in attempts")
	app.WaitFor("id:rule-page", wait)
	pick := func(field, option string) {
		t.Helper()
		app.Press("id:" + field)
		app.WaitFor("role:option >> text:"+option, wait)
		app.Press("role:option >> text:" + option)
		app.WaitForGone("role:option >> text:"+option, wait)
	}
	fill(app, "id:limit-most", "12")
	pick("limit-period", "10 minutes")
	pick("form-action", "Block")
	pick("limit-timeout", "1 hour")
	pick("limit-by", "Other")
	app.WaitFor("id:limit-keys", wait)
	fill(app, "id:limit-keys", "ip.src.country\n http.request.headers[\"x-api-key\"] \n\n")
	app.Press("id:limit-origin")
	app.Press("id:limit-counts")
	app.WaitFor("id:limit-counting", wait)
	if app.Enabled("id:form-save") {
		t.Error("a rule that counts by an empty expression can be saved")
	}
	app.Type("id:limit-counting", "http.response.co")
	app.WaitFor("text:http.response.code", wait)
	fill(app, "id:limit-counting", "http.response.code eq 401")
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", wait)
	app.WaitFor("text:12 requests in 10 minutes", wait)
	got := limits(t, s).Rules[1]
	want := firewall.RateLimit{Requests: 12, Period: 10 * time.Minute, Timeout: time.Hour, Characteristics: []string{firewall.ColoID, "ip.src.country", `http.request.headers["x-api-key"]`}, Counting: "http.response.code eq 401", OriginOnly: true}
	if got.Action != firewall.Block || !reflect.DeepEqual(*got.Limit, want) {
		t.Fatalf("%s, %+v", got.Action, *got.Limit)
	}
}

// TestLimitTimeout picks periods and actions on the Pro plan: a block lasts at least the period, and a challenge only while the limit is exceeded.
func TestLimitTimeout(t *testing.T) {
	s := demoOn("pro")
	app := start(t, s)
	app.Press("text:Rate limits")
	app.WaitFor("text:Sign-in attempts", wait)
	app.Press("text:Sign-in attempts")
	app.WaitFor("id:rule-page", wait)
	if app.Exists("id:limit-timeout") {
		t.Error("a challenge can last on this plan")
	}
	app.Press("id:form-action")
	app.WaitFor("role:option >> text:Block", wait)
	app.Press("role:option >> text:Block")
	app.WaitFor("id:limit-timeout >> text:10 seconds", wait)
	app.Press("id:limit-period")
	app.WaitFor("role:option >> text:1 minute", wait)
	app.Press("role:option >> text:1 minute")
	app.WaitFor("id:limit-timeout >> text:1 minute", wait)
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", wait)
	if got := limits(t, s).Rules[1]; got.Action != firewall.Block || got.Limit.Timeout != time.Minute || got.Limit.Period != time.Minute {
		t.Fatalf("%s, %+v", got.Action, *got.Limit)
	}
}

// TestLimitRefused shows what Cloudflare says when it does not take a rule, as one made on a larger plan.
func TestLimitRefused(t *testing.T) {
	s := demoOn("free")
	app := start(t, s)
	app.Press("text:Rate limits")
	app.WaitFor("text:Sign-in attempts", wait)
	app.Press("text:Sign-in attempts")
	app.WaitFor("id:rule-page", wait)
	fill(app, "id:limit-most", "9")
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
	if got := app.Find("id:form-error").Text; !strings.Contains(got, "not entitled to use the managed_challenge action in ratelimiting") {
		t.Fatalf("the error is %q", got)
	}
}

// TestLimitStale edits a rule whose limit was changed elsewhere: another part of it stays, and the same part is not overwritten.
func TestLimitStale(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	app := start(t, s)
	app.Press("text:Rate limits")
	app.WaitFor("text:API", wait)
	id := limits(t, s).Rules[0].ID
	elsewhere := func(change func(l *firewall.RateLimit)) {
		t.Helper()
		if _, err := c.EditRateLimit(t.Context(), cftest.ZoneID, id, func(r *firewall.Rule) error { change(r.Limit); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	app.Press("text:API")
	app.WaitFor("id:rule-page", wait)
	elsewhere(func(l *firewall.RateLimit) { l.Timeout = 30 * time.Minute })
	fill(app, "id:limit-most", "250")
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", wait)
	if l := limits(t, s).Rules[0].Limit; l.Requests != 250 || l.Timeout != 30*time.Minute {
		t.Fatalf("%+v", l)
	}
	app.Press("text:API")
	app.WaitFor("id:rule-page", wait)
	elsewhere(func(l *firewall.RateLimit) { l.Requests = 100 })
	fill(app, "id:limit-most", "500")
	app.Press("id:form-save")
	app.WaitFor("text:This rule was changed elsewhere. Refresh, then try again.", wait)
	if l := limits(t, s).Rules[0].Limit; l.Requests != 100 {
		t.Fatalf("%+v", l)
	}
}

// TestSwitchMoveDeleteLimit does what a row offers, which then makes room for another rule.
func TestSwitchMoveDeleteLimit(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s)
	app.Press("text:Rate limits")
	app.WaitFor("text:Sign-in attempts", wait)
	rules := limits(t, s).Rules
	row := "id:limit-" + rules[1].ID
	app.Press(row + " >> id:rule-enabled")
	app.WaitUntil(wait, func() bool { return !limits(t, s).Rules[1].Enabled })
	app.WaitUntil(wait, func() bool { return app.Enabled(row + " >> id:rule-enabled") })
	app.Press(row + " >> id:rule-menu")
	app.Press("id:rule-up")
	app.WaitUntil(wait, func() bool { return limits(t, s).Rules[0].ID == rules[1].ID })
	app.WaitUntil(wait, func() bool { return app.Enabled(row + " >> id:rule-enabled") })
	app.Press(row + " >> id:rule-menu")
	app.Press("id:rule-delete")
	app.WaitFor("text:Delete Sign-in attempts?", wait)
	app.Press("id:confirm-action")
	app.WaitForGone(row, wait)
	app.WaitForGone("id:limits-full", wait)
	if !app.Enabled("id:add") || len(limits(t, s).Rules) != 1 {
		t.Fatal("the rule is still there")
	}
}

// TestLimitPhone makes a rule at a phone's width, where nothing may stick out.
func TestLimitPhone(t *testing.T) {
	s := demoOn("enterprise")
	app := startZone(t, s, otherZone, 360, false)
	app.Press("text:Rate limits")
	app.WaitFor("id:no-limits", wait)
	app.Press("id:add")
	app.WaitFor("id:rule-page", wait)
	app.Advance(time.Second)
	for _, field := range []string{"limit-most", "limit-period", "limit-by", "limit-origin", "limit-counts", "limit-timeout", "form-action"} {
		if b := app.Find("id:" + field).Bounds(); b.Size.Width <= 0 || b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360 {
			t.Errorf("%s is at %v", field, b)
		}
	}
	app.Type("id:expression", "ssl")
	app.Type("id:limit-most", "3")
	app.Press("id:form-save")
	app.WaitFor("text:3 requests in 10 seconds", wait)
}

// TestPlanUnknown offers everything while the plan cannot be read, and leaves it to Cloudflare to refuse.
func TestPlanUnknown(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	app := start(t, s)
	app.Press("text:Rate limits")
	app.WaitFor("text:Sign-in attempts", wait)
	app.Press("id:add")
	app.WaitFor("id:limit-counts", wait)
}

// TestPlanLate picks what the plan does not have before the plan is known. It stays in the form, to be seen and undone.
func TestPlanLate(t *testing.T) {
	s := late.New(demoOn("free"))
	app := showLate(t, s.Session())
	app.WaitFor("text:Uptime checks", wait)
	plan := s.Hold(http.MethodGet, "/zones/"+cftest.ZoneID)
	app.Press("text:Rate limits")
	plan.Given()
	app.WaitFor("text:Sign-in attempts", wait)
	app.Press("id:add")
	app.WaitFor("id:limit-counts", wait)
	app.Press("id:limit-counts")
	app.Press("id:form-action")
	app.WaitFor("role:option >> text:Log", wait)
	app.Press("role:option >> text:Log")
	app.WaitFor("id:form-action >> text:Log", wait)
	plan.Arrive()
	app.WaitUntil(wait, func() bool {
		app.Press("id:limit-period")
		app.WaitFor("id:limit-period-0", wait)
		known := !app.Exists("id:limit-period-1")
		app.Press("id:limit-period-0")
		app.WaitForGone("id:limit-period-0", wait)
		return known
	})
	if !app.Exists("id:limit-counts") || !app.Exists("id:form-action >> text:Log") {
		t.Fatal("the form hides what it would send")
	}
	app.Press("id:limit-counts")
	app.WaitForGone("id:limit-counts", wait)
}

// TestLimitKeysKept saves another part of a rule that counts by an expression over several lines, which stays one.
func TestLimitKeysKept(t *testing.T) {
	s := demoOn("enterprise")
	want := []string{firewall.ColoID, "lower(\n  http.host)", "ip.src.country"}
	if _, err := firewall.NewClient(s.Session()).EditRateLimit(t.Context(), cftest.ZoneID, limits(t, s).Rules[0].ID, func(r *firewall.Rule) error {
		r.Limit.Characteristics = want
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	app := start(t, s)
	app.Press("text:Rate limits")
	app.WaitFor("text:API", wait)
	app.Press("text:API")
	app.WaitFor("id:limit-keys", wait)
	fill(app, "id:limit-most", "250")
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", wait)
	if l := limits(t, s).Rules[0].Limit; l.Requests != 250 || !slices.Equal(l.Characteristics, want) {
		t.Fatalf("%+v", l)
	}
}

// TestRuleWithoutLimit edits a rule of the phase that has no limit, which is not one of the custom rules for that.
func TestRuleWithoutLimit(t *testing.T) {
	s := cftest.Demo()
	rule := map[string]any{"id": "y", "enabled": true, "description": "Bare", "action": "block", "expression": "ssl"}
	answer := func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "x", "phase": "http_ratelimit", "rules": []any{rule}})
	}
	s.Handle("GET /zones/{zone}/rulesets/phases/http_ratelimit/entrypoint", answer)
	s.Handle("PATCH /zones/{zone}/rulesets/x/rules/y", func(r *cftest.Request) cftest.Response {
		r.Decode(&rule)
		return answer(r)
	})
	app := start(t, s)
	app.Press("text:Rate limits")
	app.WaitFor("text:Bare", wait)
	app.Press("text:Bare")
	app.WaitFor("id:rule-page", wait)
	fill(app, "id:form-name", "Bare one")
	app.Press("id:form-save")
	app.WaitForGone("id:rule-page", wait)
	app.WaitFor("text:Bare one", wait)
}

// TestLimitsPhone reads the rules at a phone's width, where the limit has the line under the name and the expression would leave it no room.
func TestLimitsPhone(t *testing.T) {
	app := startZone(t, cftest.Demo(), cftest.ZoneID, 360, false)
	app.Press("text:Rate limits")
	app.WaitFor("text:Sign-in attempts", wait)
	app.Advance(time.Second)
	if app.Exists("text:/starts_with/") {
		t.Error("the expression takes the limit's room")
	}
	for _, text := range []string{"300 requests in 1 minute", "5 requests in 10 seconds"} {
		if b := app.Find("text:" + text).Bounds(); b.Size.Width < 90 || b.Origin.X+b.Size.Width > 360 {
			t.Errorf("%q is at %v", text, b)
		}
	}
}
