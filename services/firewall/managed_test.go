package firewall_test

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/patient"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
)

const (
	managedSet = "efb7b8c949ac4650a09736fc376e9aee"
	owaspSet   = "4814384a9e5d4991b9815dcfc25d2f1f"
	freeSet    = "77454fe2d30c4220b5701f6fdfb893ba"
	anomaly    = "6179ae15870a4bb7b2d480d4843b323c"
	scriptTag  = "f2b6c8e0a4d14e2f8c7a9b3d5e1f0672"
	comment    = "3e4c1f0b7d5a49c28f16b0a9d2e7c455"
	upload     = "e8a2d6c4b1f94073957d0c3e2f6b8a1d"
)

func managed(t *testing.T, s *cftest.Server, zone string) firewall.Managed {
	t.Helper()
	m, err := firewall.NewClient(s.Session()).Managed(t.Context(), zone)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func setOf(t *testing.T, s *cftest.Server, zone, id string) firewall.ManagedSet {
	t.Helper()
	m := managed(t, s, zone)
	i := slices.IndexFunc(m.Sets, func(s firewall.ManagedSet) bool { return s.ID == id })
	if i < 0 {
		t.Fatalf("no set %s among %+v", id, m.Sets)
	}
	return m.Sets[i]
}

// raw are the zone's rules of the managed phase as Cloudflare keeps them.
func raw(t *testing.T, s *cftest.Server) []map[string]json.RawMessage {
	t.Helper()
	var out struct {
		Rules []map[string]json.RawMessage `json:"rules"`
	}
	if err := s.Session().JSON(t.Context(), http.MethodGet, "zones/"+cftest.ZoneID+"/rulesets/phases/http_request_firewall_managed/entrypoint", nil, nil, &out); err != nil {
		t.Fatal(err)
	}
	return out.Rules
}

func yes(v bool) *bool { return &v }

func TestManagedSets(t *testing.T) {
	s := cftest.Demo()
	c, ctx := firewall.NewClient(s.Session()), t.Context()
	m := managed(t, s, cftest.ZoneID)
	if len(m.Sets) != 3 || m.Sets[0].ID != managedSet || m.Sets[1].ID != owaspSet || m.Sets[2].RuleID != "" || m.Sets[2].Enabled || m.Sets[0].Name != "Cloudflare Managed Ruleset" {
		t.Fatalf("the sets are %+v", m.Sets)
	}
	if len(m.Exceptions) != 1 || !slices.Equal(m.Exceptions[0].Rules[managedSet], []string{comment}) {
		t.Fatalf("the exceptions are %+v", m.Exceptions)
	}
	if o := m.Sets[1]; o.Paranoia != 2 || o.Change(anomaly).Threshold != 60 || o.Change(anomaly).Action != firewall.ManagedChallenge {
		t.Errorf("the OWASP set is %+v", o)
	}
	rules, err := c.RulesOf(ctx, cftest.ZoneID, managedSet)
	if err != nil || len(rules) != 8 || rules[0].ID != comment || !slices.Equal(rules[0].Tags, []string{"sqli"}) {
		t.Fatalf("RulesOf = %+v, %v", rules, err)
	}
	does := map[string]firewall.ManagedRule{}
	for _, r := range rules {
		does[r.ID] = m.Sets[0].Does(r)
	}
	if r := does[scriptTag]; r.Action != firewall.Log || !r.Enabled {
		t.Errorf("a rule with a change of its own does %+v", r)
	}
	if r := does[upload]; r.Action != firewall.Block || !r.Enabled {
		t.Errorf("a rule that is on by its tag does %+v", r)
	}
	// A zone's first set makes its ruleset.
	if err := c.TurnOnManaged(ctx, otherZone, freeSet, "Free"); err != nil {
		t.Fatal(err)
	}
	if got := setOf(t, s, otherZone, freeSet); got.RuleID == "" || !got.Enabled || got.Expression != "true" {
		t.Errorf("the set is %+v", got)
	}
	if err := c.TurnOnManaged(ctx, otherZone, owaspSet, "OWASP"); err != nil {
		t.Fatal(err)
	}
	if got := setOf(t, s, otherZone, owaspSet); got.Paranoia != 1 || len(got.Tags) != 3 || got.Does(firewall.ManagedRule{Enabled: true, Tags: []string{"paranoia-level-2"}}).Enabled {
		t.Errorf("the OWASP set starts with %+v", got)
	}
	free := firewall.NewClient(demoOn("free").Session())
	if err := free.TurnOnManaged(ctx, otherZone, owaspSet, "OWASP"); err == nil {
		t.Error("the Free plan took the OWASP set")
	}
	if set, err := free.Managed(ctx, ""); err == nil {
		t.Errorf("no zone has %v", set)
	}
}

// TestManagedKeeps changes one thing about a set, and nothing else in what Cloudflare has of it.
func TestManagedKeeps(t *testing.T) {
	const params = `{"id":"` + managedSet + `","version":"180","matched_data":{"public_key":"key"},"overrides":{"action":"log","sensitivity_level":"low","enabled":true,
		"categories":[{"category":"wordpress","action":"block","future":1},{"category":"paranoia-level-4","enabled":false,"action":"log"},{"category":"paranoia-level-3","enabled":false}],
		"rules":[{"id":"` + scriptTag + `","action":"log","sensitivity_level":"low"},{"id":"` + comment + `","enabled":false}]}}`
	for name, test := range map[string]struct {
		change func(*firewall.ManagedSet)
		want   map[string]string
	}{
		"off":           {func(s *firewall.ManagedSet) { s.Enabled = false }, nil},
		"action":        {func(s *firewall.ManagedSet) { s.Action = "" }, map[string]string{`"action":"log","sensitivity_level":"low","enabled":true,`: `"sensitivity_level":"low","enabled":true,`}},
		"paranoia up":   {func(s *firewall.ManagedSet) { s.Paranoia = 4 }, map[string]string{`,"enabled":false,"action":"log"}`: `,"action":"log"}`, `,{"category":"paranoia-level-3","enabled":false}`: ``}},
		"paranoia down": {func(s *firewall.ManagedSet) { s.Paranoia = 1 }, map[string]string{`"enabled":false}],`: `"enabled":false},{"category":"paranoia-level-2","enabled":false}],`}},
		"a rule": {func(s *firewall.ManagedSet) {
			s.Set(firewall.RuleChange{ID: scriptTag, Action: firewall.Block, Enabled: yes(true)})
		},
			map[string]string{`"action":"log","sensitivity_level":"low"},{"id"`: `"action":"block","enabled":true,"sensitivity_level":"low"},{"id"`}},
		"a rule as it was": {func(s *firewall.ManagedSet) { s.Set(firewall.RuleChange{ID: comment}) }, map[string]string{`,{"id":"` + comment + `","enabled":false}`: ``}},
		"another rule":     {func(s *firewall.ManagedSet) { s.Set(firewall.RuleChange{ID: upload, Enabled: yes(true)}) }, map[string]string{`"enabled":false}]}`: `"enabled":false},{"id":"` + upload + `","enabled":true}]}`}},
	} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			s.Handle("GET /zones/{zone}/rulesets/phases/{phase}/entrypoint", func(*cftest.Request) cftest.Response {
				return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":{"id":"set","rules":[null,{"id":"r","ref":"mine","version":"3","action":"execute","expression":"true","description":"Mine","enabled":true,"future":{"a":1},"action_parameters":`+params+`}]}}`))
			})
			var sent map[string]any
			s.Handle("PATCH /zones/{zone}/rulesets/{ruleset}/rules/{rule}", func(r *cftest.Request) cftest.Response {
				r.Decode(&sent)
				return cftest.Result(nil)
			})
			if err := firewall.NewClient(s.Session()).EditManaged(t.Context(), cftest.ZoneID, "r", func(s *firewall.ManagedSet) error { test.change(s); return nil }); err != nil {
				t.Fatal(err)
			}
			text := params
			for from, to := range test.want {
				if strings.Count(text, from) != 1 {
					t.Fatalf("the parameters do not have %s once", from)
				}
				text = strings.Replace(text, from, to, 1)
			}
			var want any
			if err := json.Unmarshal([]byte(text), &want); err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(sent["action_parameters"])
			expect, _ := json.Marshal(want)
			if string(got) != string(expect) {
				t.Errorf("sent %s\nwant %s", got, expect)
			}
			if sent["ref"] != "mine" || sent["future"] == nil || sent["version"] != nil || sent["id"] != nil || sent["enabled"] != (name != "off") {
				t.Errorf("the rule was sent as %v", sent)
			}
		})
	}
}

func TestExceptionsClient(t *testing.T) {
	s := cftest.Demo()
	c, ctx := firewall.NewClient(s.Session()), t.Context()
	if err := c.AddException(ctx, cftest.ZoneID, firewall.Exception{Description: "API", Expression: "ssl", Enabled: true, Sets: []string{owaspSet}}); err != nil {
		t.Fatal(err)
	}
	m := managed(t, s, cftest.ZoneID)
	if len(m.Exceptions) != 2 || m.Exceptions[0].Description != "API" || !slices.Equal(m.Exceptions[0].Sets, []string{owaspSet}) {
		t.Fatalf("the exceptions are %+v", m.Exceptions)
	}
	if first := raw(t, s)[0]; string(first["action"]) != `"skip"` || string(first["description"]) != `"API"` {
		t.Fatalf("the exception is not before what it is about: %s", first)
	}
	before := string(raw(t, s)[1]["action_parameters"])
	if err := c.EditException(ctx, cftest.ZoneID, m.Exceptions[1].ID, func(e *firewall.Exception) error { e.Enabled = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if got := raw(t, s)[1]; string(got["action_parameters"]) != before || string(got["enabled"]) != "false" || got["logging"] != nil {
		t.Errorf("turning an exception off made %s", got)
	}
	if err := c.EditException(ctx, cftest.ZoneID, m.Exceptions[1].ID, func(e *firewall.Exception) error { e.All, e.Rules = true, nil; return nil }); err != nil {
		t.Fatal(err)
	}
	if got := string(raw(t, s)[1]["action_parameters"]); got != `{"ruleset":"current"}` {
		t.Errorf("an exception for all is %s", got)
	}
	for range 2 {
		if err := c.DeleteException(ctx, cftest.ZoneID, m.ID, m.Exceptions[0].ID); err != nil {
			t.Fatal(err)
		}
	}
	if got := managed(t, s, cftest.ZoneID); len(got.Exceptions) != 1 || len(got.Sets) != 3 {
		t.Errorf("deleting one left %+v", got)
	}
	if err := c.AddException(ctx, otherZone, firewall.Exception{Expression: "ssl", Enabled: true, All: true}); err != nil {
		t.Errorf("a zone's first exception: %v", err)
	}
	on := func() bool {
		on, err := c.LeakedCredentials(ctx, cftest.ZoneID)
		if err != nil {
			t.Fatal(err)
		}
		return on
	}
	if on() {
		t.Error("the search for leaked passwords is on")
	}
	if err := c.SetLeakedCredentials(ctx, cftest.ZoneID, true); err != nil || !on() {
		t.Errorf("turning it on: %v", err)
	}
}

func openManaged(t *testing.T, s server, zone string, width core.Points) *nsgotest.App {
	t.Helper()
	app := startZone(t, s, zone, width, false)
	app.Press("id:tab-managed")
	app.WaitFor("id:sets", wait)
	return app
}

func pick(app *nsgotest.App, field, option string) {
	app.Press("id:" + field)
	app.WaitFor("role:option >> text:"+option, wait)
	app.Press("role:option >> text:" + option)
	app.WaitForGone("role:option >> text:"+option, wait)
}

func TestTurnManagedOn(t *testing.T) {
	s := demoOn("free")
	app := openManaged(t, s, otherZone, 1000)
	app.Press("id:set-" + owaspSet)
	app.WaitFor("text:/Inbound Anomaly/", wait)
	if app.Enabled("id:configure") {
		t.Error("a set that does not run can be set up")
	}
	app.Press("id:set-enabled")
	app.WaitFor("text:/not entitled/", wait)
	app.Press("label:Back")
	app.WaitForGone("id:set-page", wait)
	app.Press("id:set-" + freeSet)
	app.WaitFor("text:/Shellshock/", wait)
	app.Press("text:/Shellshock/")
	app.WaitFor("id:managed-info", wait)
	app.Press("id:managed-info-close")
	app.WaitForGone("id:managed-info", wait)
	patient.Press(app, wait, "id:set-enabled")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:configure") })
	if got := setOf(t, s, otherZone, freeSet); !got.Enabled || got.RuleID == "" {
		t.Fatalf("the set is %+v", got)
	}
	app.Press("id:set-enabled")
	app.WaitUntil(wait, func() bool { return !setOf(t, s, otherZone, freeSet).Enabled })
	if got := setOf(t, s, otherZone, freeSet); got.RuleID == "" {
		t.Error("turning a set off took its rule away")
	}
}

func TestOwasp(t *testing.T) {
	s := cftest.Demo()
	app := openManaged(t, s, cftest.ZoneID, 1000)
	app.Press("id:set-" + owaspSet)
	app.WaitUntil(wait, func() bool { return app.Exists("id:configure") && app.Enabled("id:configure") })
	app.Press("id:configure")
	app.WaitFor("id:set-sensitivity", wait)
	for _, text := range []string{"Low, score 60 and up", "PL2", "Managed challenge"} {
		if !app.Exists("id:set-form >> text:" + text) {
			t.Errorf("the dialog does not show %s", text)
		}
	}
	pick(app, "set-sensitivity", "High, score 25 and up")
	pick(app, "set-paranoia", "PL3")
	pick(app, "set-scope", "Matching requests")
	if app.Enabled("id:set-form-submit") {
		t.Error("matching requests need no expression")
	}
	app.Type("id:set-expression", "ssl")
	app.Press("id:set-form-submit")
	app.WaitForGone("id:set-form", wait)
	got := setOf(t, s, cftest.ZoneID, owaspSet)
	if got.Paranoia != 3 || got.Expression != "ssl" || got.Change(anomaly).Threshold != 25 || got.Change(anomaly).Action != firewall.ManagedChallenge {
		t.Fatalf("the set is %+v", got)
	}
	// Somebody else changes the same meanwhile.
	app.WaitUntil(wait, func() bool { return app.Enabled("id:configure") })
	app.Press("id:configure")
	app.WaitFor("id:set-sensitivity", wait)
	if err := firewall.NewClient(s.Session()).EditManaged(t.Context(), cftest.ZoneID, got.RuleID, func(m *firewall.ManagedSet) error { m.Expression = "not ssl"; return nil }); err != nil {
		t.Fatal(err)
	}
	pick(app, "set-scope", "All requests")
	app.Press("id:set-form-submit")
	app.WaitFor("id:set-form-error", wait)
	if got := setOf(t, s, cftest.ZoneID, owaspSet); got.Expression != "not ssl" {
		t.Errorf("the other change is lost: %+v", got)
	}
}

func TestManagedRule(t *testing.T) {
	s := cftest.Demo()
	app := openManaged(t, s, cftest.ZoneID, 1000)
	app.Press("id:set-" + managedSet)
	app.WaitFor("text:/Script Tag/", wait)
	app.Press("id:only-changed")
	app.WaitForGone("text:/October/", wait)
	app.Press("id:only-changed")
	app.Type("id:search", "october")
	app.WaitForGone("text:/Script Tag/", wait)
	app.Press("text:/October/")
	app.WaitFor("id:managed-form", wait)
	if !app.Exists("id:managed-form >> text:Default (Block)") || !app.Exists("id:managed-form >> text:Default (On)") {
		t.Error("the dialog does not say what the rule does by itself")
	}
	pick(app, "managed-action", "Log")
	pick(app, "managed-status", "Off")
	app.Press("id:managed-form-submit")
	app.WaitForGone("id:managed-form", wait)
	const october = "d9e350f1b72d4730899c8a420e48a85d"
	got := setOf(t, s, cftest.ZoneID, managedSet)
	if c := got.Change(october); c.Action != firewall.Log || c.Enabled == nil || *c.Enabled || got.Change(scriptTag).Action != firewall.Log {
		t.Fatalf("the changes are %+v", got.Changes)
	}
	app.WaitFor("text:Changed >> nth=0", wait)
	app.Press("text:/October/")
	app.WaitFor("id:managed-form", wait)
	pick(app, "managed-action", "Default (Block)")
	pick(app, "managed-status", "Default (On)")
	app.Press("id:managed-form-submit")
	app.WaitForGone("id:managed-form", wait)
	if got := setOf(t, s, cftest.ZoneID, managedSet); len(got.Changes) != 1 {
		t.Fatalf("a rule put back stays among the changes: %+v", got.Changes)
	}
	// From the rule to an exception for it.
	app.Press("text:/October/")
	app.WaitFor("id:managed-except", wait)
	app.Press("id:managed-except")
	app.WaitFor("id:excepted-"+october, wait)
	app.Type("id:expression", "ssl")
	app.Press("id:form-save")
	app.WaitForGone("id:exception-page", wait)
	if m := managed(t, s, cftest.ZoneID); len(m.Exceptions) != 2 || !slices.Equal(m.Exceptions[0].Rules[managedSet], []string{october}) || m.Exceptions[0].Description != "October CMS - File Inclusion" {
		t.Fatalf("the exceptions are %+v", m.Exceptions)
	}
	if !app.Exists("id:set-page") {
		t.Error("saving the exception left the set too")
	}
}

func TestExceptionForm(t *testing.T) {
	s := cftest.Demo()
	app := openManaged(t, s, cftest.ZoneID, 1000)
	app.Press("text:Payment provider's callbacks")
	app.WaitFor("id:excepted-"+comment, wait)
	app.WaitFor("text:SQLi - Comment, benchmark", wait)
	app.Type("id:search", "log4j")
	app.WaitFor("id:found", wait)
	app.Press("id:found >> text:/Log4j/")
	app.WaitFor("id:excepted >> text:/Log4j/", wait)
	app.Clear("id:search")
	app.Type("id:search", "nothing like it")
	app.WaitFor("id:none-found", wait)
	app.Press("id:excepted-" + comment + " >> id:except-remove")
	app.WaitForGone("id:excepted-"+comment, wait)
	app.Press("id:form-save")
	app.WaitForGone("id:exception-page", wait)
	const log4j = "b0c5d1a27e8f4a639c1e7d4b6f2a8c90"
	e := managed(t, s, cftest.ZoneID).Exceptions[0]
	if !maps.EqualFunc(e.Rules, map[string][]string{managedSet: {log4j}}, slices.Equal) {
		t.Fatalf("the exception is %+v", e)
	}
	app.Press("text:Payment provider's callbacks")
	app.WaitFor("id:except-what", wait)
	pick(app, "except-what", "Whole rulesets")
	if app.Enabled("id:form-save") {
		t.Error("an exception for nothing can be saved")
	}
	app.WaitFor("id:except-"+owaspSet, wait)
	app.Press("id:except-" + owaspSet)
	app.Press("label:Back")
	app.WaitFor("id:confirm-cancel", wait)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-cancel", wait)
	app.Press("id:form-save")
	app.WaitForGone("id:exception-page", wait)
	if e := managed(t, s, cftest.ZoneID).Exceptions[0]; !slices.Equal(e.Sets, []string{owaspSet}) || len(e.Rules) > 0 {
		t.Fatalf("the exception is %+v", e)
	}
	app.WaitFor("id:exceptions >> text:Cloudflare OWASP Core Ruleset", wait)
	app.Press("text:Payment provider's callbacks")
	app.WaitFor("id:form-delete", wait)
	app.Press("id:form-delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:exception-page", wait)
	app.WaitForGone("id:exceptions", wait)
	app.Press("id:add")
	app.WaitFor("id:except-what", wait)
	app.Type("id:form-name", "Everything")
	app.Type("id:expression", "ssl )")
	pick(app, "except-what", "All managed rules")
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
	app.Clear("id:expression")
	app.Type("id:expression", "ssl")
	app.Press("id:form-save")
	app.WaitForGone("id:exception-page", wait)
	app.WaitFor("id:exceptions >> text:All managed rules", wait)
}

func TestLeakedCredentials(t *testing.T) {
	s := cftest.Demo()
	app := openManaged(t, s, cftest.ZoneID, 1000)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:leaked") })
	app.Press("id:leaked")
	app.WaitUntil(wait, func() bool {
		on, err := firewall.NewClient(s.Session()).LeakedCredentials(t.Context(), cftest.ZoneID)
		return err == nil && on
	})
	s.Handle("GET /zones/{zone}/leaked-credential-checks", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = openManaged(t, s, cftest.ZoneID, 1000)
	app.WaitFor("text:/Authentication error/", wait)
	if app.Enabled("id:leaked") || !app.Exists("id:set-"+owaspSet) {
		t.Error("a token without this alone loses the rulesets too")
	}
}

func TestManagedPhone(t *testing.T) {
	app := openManaged(t, cftest.Demo(), cftest.ZoneID, 360)
	fits := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			if box := app.Find("id:" + id).Bounds(); box.Size.Width <= 0 || box.Origin.X < 0 || box.Origin.X+box.Size.Width > 360 {
				t.Errorf("%s is at %v", id, box)
			}
		}
	}
	fits("set-"+managedSet, "leaked")
	if !app.Exists("label:Cloudflare OWASP Core Ruleset, 1 rule changed, On") {
		t.Error("a set is not read out with its state")
	}
	app.Press("id:set-" + managedSet)
	app.WaitFor("text:/Script Tag/", wait)
	fits("set-enabled", "search", "only-changed", "configure")
	for _, label := range []string{"Enabled", "Search by name, tag or ID"} {
		if !app.Exists("label:" + label) {
			t.Errorf("nothing is called %s", label)
		}
	}
	app.Press("text:/Script Tag/")
	app.WaitFor("id:managed-except", wait)
	fits("managed-action", "managed-status", "managed-except", "managed-form-submit")
	app.Press("id:managed-except")
	app.WaitFor("id:excepted", wait)
	fits("expression", "except-what", "search", "except-remove")
	// The button that takes a rule off the list is called by the rule's name, once that is read.
	app.WaitFor("label:Remove XSS, HTML Injection - Script Tag", wait)
}

// TestManagedStale opens the dialogs of a set while an answer with somebody else's change is on its way: what the user leaves alone stays as the other has it.
func TestManagedStale(t *testing.T) {
	s := cftest.Demo()
	var hold atomic.Bool
	held, free := make(chan struct{}), make(chan struct{})
	var answered atomic.Int32
	s.Handle("GET /zones/{zone}/rulesets", func(*cftest.Request) cftest.Response {
		if hold.CompareAndSwap(true, false) {
			close(held)
			<-free
		}
		answered.Add(1)
		return cftest.Result(nil)
	})
	app := openManaged(t, s, cftest.ZoneID, 1000)
	app.Press("id:set-" + managedSet)
	app.WaitUntil(wait, func() bool { return app.Exists("id:configure") && app.Enabled("id:configure") })
	if err := firewall.NewClient(s.Session()).EditManaged(t.Context(), cftest.ZoneID, setOf(t, s, cftest.ZoneID, managedSet).RuleID, func(m *firewall.ManagedSet) error { m.Expression = "ssl"; return nil }); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	hold.Store(true)
	app.Press("id:refresh")
	<-held
	if app.Enabled("id:set-enabled") {
		t.Error("the switch works on a set that is being loaded")
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:configure") })
	app.Press("id:configure")
	app.WaitFor("id:set-action", wait)
	before := answered.Load()
	close(free)
	app.WaitUntil(wait, func() bool { return answered.Load() > before })
	app.Settle()
	pick(app, "set-action", "Log")
	app.Press("id:set-form-submit")
	app.WaitForGone("id:set-form", wait)
	if got := setOf(t, s, cftest.ZoneID, managedSet); got.Expression != "ssl" || got.Action != firewall.Log {
		t.Fatalf("the set is %+v", got)
	}
}

// TestManagedAgain edits an exception and a set once more while the list is still being read after the first time: both start from what was just saved.
func TestManagedAgain(t *testing.T) {
	s := late.New(cftest.Demo())
	app := openManaged(t, s, cftest.ZoneID, 1000)
	list := s.HoldEvery(http.MethodGet, "/rulesets")
	for _, on := range []bool{false, true} {
		app.Press("text:Payment provider's callbacks")
		app.WaitFor("id:form-enabled", wait)
		app.Press("id:form-enabled")
		app.Press("id:form-save")
		app.WaitForGone("id:exception-page", wait)
		list.Given()
		if e := managed(t, s.Server, cftest.ZoneID).Exceptions[0]; e.Enabled != on {
			t.Fatalf("the exception is %+v", e)
		}
	}
	list.Arrive()
	app.Press("id:set-" + managedSet)
	list = s.HoldEvery(http.MethodGet, "/rulesets")
	for _, action := range []string{"Log", "Block"} {
		app.WaitUntil(wait, func() bool { return app.Exists("id:configure") && app.Enabled("id:configure") })
		app.Press("id:configure")
		app.WaitFor("id:set-action", wait)
		pick(app, "set-action", action)
		app.Press("id:set-form-submit")
		app.WaitForGone("id:set-form", wait)
		list.Given()
	}
	list.Arrive()
	if got := setOf(t, s.Server, cftest.ZoneID, managedSet); got.Action != firewall.Block {
		t.Fatalf("the set is %+v", got)
	}
}

// TestOwaspRules offers no action for a rule that only adds to the score, and no settings while nobody knows what the set is.
func TestOwaspRules(t *testing.T) {
	s := cftest.Demo()
	app := openManaged(t, s, cftest.ZoneID, 1000)
	app.Press("id:set-" + owaspSet)
	app.WaitFor("text:/libinjection/", wait)
	if !app.Exists("text:Score >> nth=0") {
		t.Error("the action of a scoring rule has no name")
	}
	app.Press("text:/libinjection/")
	app.WaitFor("id:managed-status", wait)
	if app.Exists("id:managed-action") {
		t.Error("a scoring rule can be given another action")
	}
	pick(app, "managed-status", "Off")
	app.Press("id:managed-form-submit")
	app.WaitForGone("id:managed-form", wait)
	if c := setOf(t, s, cftest.ZoneID, owaspSet).Change("2b6d0f4c8e3a4971a5d9b1f7a2e40683"); c.Enabled == nil || *c.Enabled || c.Action != "" {
		t.Errorf("the change is %+v", c)
	}
	s.Handle("GET /zones/{zone}/rulesets/{ruleset}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = openManaged(t, s, cftest.ZoneID, 1000)
	app.Press("id:set-" + owaspSet)
	app.WaitFor("text:/Authentication error/", wait)
	if app.Enabled("id:configure") {
		t.Error("a set whose rules did not load can be set up")
	}
}

// TestUnnamedSet calls a set that Cloudflare does not list, and whose rule has no description, by its ID.
func TestUnnamedSet(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/rulesets", func(*cftest.Request) cftest.Response { return cftest.Result(nil) })
	s.Handle("GET /zones/{zone}/rulesets/phases/{phase}/entrypoint", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "a", "rules": []any{map[string]any{"id": "b", "action": "execute", "expression": "true", "action_parameters": map[string]any{"id": "c", "overrides": nil}}}})
	})
	if m := managed(t, s, cftest.ZoneID); len(m.Sets) != 1 || m.Sets[0].Name != "c" {
		t.Errorf("the sets are %+v", m.Sets)
	}
}
