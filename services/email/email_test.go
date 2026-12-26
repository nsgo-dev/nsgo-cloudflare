package email_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/services/email"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	// The app's catalog decides which languages show: this one is an app's in both.
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const wait = 5 * time.Second

// env is a Mac's window in a language, dark or not.
func env(locale string, dark bool) nsgotest.Option {
	return nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark})
}

func view(s *cftest.Server) func(*core.Scope) core.Node {
	return func(*core.Scope) core.Node {
		return email.View{Session: s.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID}
	}
}

// start shows the Email Routing of the demo's zone in a window of width points, 900 for a desktop's.
func start(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, view(s), nsgotest.Size(width, 700), env("en-US", false))
	return app
}

// rules are the zone's now, which end in the catch-all rule.
func rules(t *testing.T, c *email.Client) []email.Rule {
	t.Helper()
	all, err := c.Rules(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	return append(all.List, all.CatchAll)
}

// rule is the zone's rule for the address, the catch-all rule for "".
func rule(t *testing.T, c *email.Client, address string) email.Rule {
	t.Helper()
	list := rules(t, c)
	i := slices.IndexFunc(list, func(r email.Rule) bool { return len(r.Matchers) == 1 && r.Matchers[0].Value == address })
	if i < 0 {
		t.Fatalf("no rule for %q in %+v", address, list)
	}
	return list[i]
}

// records changes the zone's DNS records of a type.
func records(t *testing.T, s *cftest.Server, typ string, change func(c *dns.Client, r dns.Record) error) {
	t.Helper()
	c := dns.NewClient(s.Session())
	list, err := c.List(t.Context(), cftest.ZoneID)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range list {
		if r.Type == typ && r.Name == "example.com" {
			if err := change(c, r); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func remove(t *testing.T) func(c *dns.Client, r dns.Record) error {
	return func(c *dns.Client, r dns.Record) error { return c.Delete(t.Context(), cftest.ZoneID, r.ID) }
}

func TestRules(t *testing.T) {
	s := cftest.Demo()
	c, ctx := email.NewClient(s.Session()), t.Context()
	all, err := c.Rules(ctx, cftest.ZoneID)
	if err != nil || len(all.List) != 5 || all.List[0].Name != "Front desk" || all.CatchAll.ID == "" || all.CatchAll.Matchers[0].Type != email.MatchAll {
		t.Fatalf("Rules = %+v, %v", all, err)
	}
	made, err := c.CreateRule(ctx, cftest.ZoneID, email.Rule{Name: "Shop", Enabled: true, Priority: 7, Matchers: email.To("shop@example.com"), Actions: email.Do(email.Worker, "webhooks")})
	if err != nil || made.ID == "" || !made.Enabled || made.Priority != 7 {
		t.Fatalf("CreateRule = %+v, %v", made, err)
	}
	// Its priority is kept, and so is what is not changed.
	made, err = c.UpdateRule(ctx, cftest.ZoneID, made.ID, func(r *email.Rule) error { r.Enabled = false; return nil })
	if address, kind, target, ok := made.Simple(); err != nil || made.Enabled || made.Priority != 7 || made.Name != "Shop" || !ok || address != "shop@example.com" || kind != email.Worker || target != "webhooks" {
		t.Fatalf("UpdateRule = %+v, %v", made, err)
	}
	no := errors.New("no")
	if _, err := c.UpdateRule(ctx, cftest.ZoneID, made.ID, func(*email.Rule) error { return no }); err != no {
		t.Fatalf("UpdateRule answers %v, not the error of change", err)
	}
	for range 2 {
		if err := c.DeleteRule(ctx, cftest.ZoneID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.UpdateRule(ctx, cftest.ZoneID, made.ID, func(*email.Rule) error { return nil }); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("a deleted rule is changed: %v", err)
	}
	last, err := c.UpdateCatchAll(ctx, cftest.ZoneID, func(r *email.Rule) error {
		r.Enabled, r.Actions = true, email.Do(email.Forward, "maya@acme.example")
		return nil
	})
	if _, kind, target, ok := last.Simple(); err != nil || !last.Enabled || !ok || kind != email.Forward || target != "maya@acme.example" {
		t.Fatalf("UpdateCatchAll = %+v, %v", last, err)
	}
	if _, err := c.CreateRule(ctx, cftest.ZoneID, email.Rule{Matchers: email.To("a@example.com"), Actions: email.Do(email.Forward, "finance@acme.example")}); err == nil || !strings.Contains(err.Error(), "not verified") {
		t.Fatalf("a rule to an address not verified answers %v", err)
	}
}

// TestPages reads past the first page of rules and of addresses.
func TestPages(t *testing.T) {
	c, ctx := email.NewClient(cftest.Demo().Session()), t.Context()
	for i := range 60 {
		if _, err := c.CreateRule(ctx, cftest.ZoneID, email.Rule{Matchers: email.To(fmt.Sprintf("n%d@example.com", i)), Actions: email.Do(email.Drop, "")}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.AddAddress(ctx, cftest.AccountID, fmt.Sprintf("n%d@example.net", i)); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(rules(t, c)); n != 66 {
		t.Errorf("%d rules of 66", n)
	}
	if list, err := c.Addresses(ctx, cftest.AccountID); err != nil || len(list) != 63 {
		t.Errorf("%d addresses of 63, %v", len(list), err)
	}
}

// TestKeepsUnknown turns off a rule from the future without losing what this package cannot read of it.
func TestKeepsUnknown(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	const at = "/zones/{zone}/email/routing/rules/{rule}"
	s.Handle("GET "+at, func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"errors":[],"messages":[],"result":{"id":"r1","tag":"r1","name":"New","enabled":true,"priority":3,"source":"wrangler","owner_worker_tag":"w1","note":null,
			"matchers":[{"type":"regex","field":"subject","value":"^x","flags":["i"]}],"actions":[{"type":"archive","value":["a","b"],"days":30}]}}`))
	})
	var sent map[string]any
	s.Handle("PUT "+at, func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(sent)
	})
	r, err := c.UpdateRule(t.Context(), cftest.ZoneID, "r1", func(r *email.Rule) error { r.Enabled = false; return nil })
	if err != nil || r.Enabled || r.Matchers[0].Type != "regex" {
		t.Fatalf("UpdateRule = %+v, %v", r, err)
	}
	got, _ := json.Marshal(sent)
	if want := `{"actions":[{"days":30,"type":"archive","value":["a","b"]}],"enabled":false,"matchers":[{"field":"subject","flags":["i"],"type":"regex","value":"^x"}],"name":"New","owner_worker_tag":"w1","priority":3,"source":"wrangler"}`; string(got) != want {
		t.Fatalf("sent %s\nwant %s", got, want)
	}
}

func TestAddresses(t *testing.T) {
	c, ctx := email.NewClient(cftest.Demo().Session()), t.Context()
	made, err := c.AddAddress(ctx, cftest.AccountID, "new@example.net")
	if err != nil || made.ID == "" || !made.Verified.IsZero() {
		t.Fatalf("AddAddress = %+v, %v", made, err)
	}
	list, err := c.Addresses(ctx, cftest.AccountID)
	if err != nil || len(list) != 4 || list[1].Email != "maya@acme.example" || list[1].Verified.IsZero() || list[2].ID != made.ID {
		t.Fatalf("Addresses = %+v, %v", list, err)
	}
	for range 2 {
		if err := c.DeleteAddress(ctx, cftest.AccountID, list[1].ID); err != nil {
			t.Fatal(err)
		}
	}
	// Cloudflare keeps a new address for some minutes, and that is no success.
	if err := c.DeleteAddress(ctx, cftest.AccountID, made.ID); err == nil || !strings.Contains(err.Error(), "2032") {
		t.Fatalf("deleting a new address answers %v", err)
	}
	if r := rule(t, c, "hello@example.com"); r.Enabled {
		t.Fatalf("a rule to the deleted address is on: %+v", r)
	}
}

// TestVerifiedMeanwhile finds an address confirmed between the requests that make the list.
func TestVerifiedMeanwhile(t *testing.T) {
	s := cftest.Demo()
	asked := 0
	s.Handle("GET /accounts/{account}/email/routing/addresses", func(r *cftest.Request) cftest.Response {
		if p := r.URL.Query().Get("page"); p != "" && p != "1" {
			return cftest.Page(r, []any{})
		}
		var when any
		if asked++; asked > 1 {
			when = "2026-12-01T09:00:00Z"
		}
		if v := r.URL.Query().Get("verified"); v != "" && (v == "true") != (when != nil) {
			return cftest.Page(r, []any{})
		}
		return cftest.Page(r, []map[string]any{{"id": "a1", "email": "new@example.net", "verified": when}})
	})
	list, err := email.NewClient(s.Session()).Addresses(t.Context(), cftest.AccountID)
	if err != nil || len(list) != 1 || list[0].Verified.IsZero() {
		t.Fatalf("Addresses = %+v, %v", list, err)
	}
}

func TestSettings(t *testing.T) {
	s := cftest.Demo()
	c, ctx := email.NewClient(s.Session()), t.Context()
	states := func() (list []email.State) {
		t.Helper()
		d, err := c.DNS(ctx, cftest.ZoneID, "")
		if err != nil || !d.Checked || len(d.Records) != 5 {
			t.Fatalf("DNS = %+v, %v", d, err)
		}
		for _, r := range d.Records {
			list = append(list, r.State)
		}
		return list
	}
	is := func(want string, enabled, locked bool) {
		t.Helper()
		if now, err := c.Settings(ctx, cftest.ZoneID); err != nil || now.Status != want || now.Enabled != enabled || now.Locked() != locked || now.Name != "example.com" {
			t.Fatalf("Settings = %+v, %v, want %s", now, err, want)
		}
	}
	const found, missing, differs = email.StateFound, email.StateMissing, email.StateDiffers
	is(email.StatusReady, true, true)
	// The SPF record has other servers beside Cloudflare's.
	if got := states(); !slices.Equal(got, []email.State{found, found, found, found, found}) {
		t.Fatalf("states %v", got)
	}
	if now, err := c.Unlock(ctx, cftest.ZoneID); err != nil || now.Status != email.StatusUnlocked || now.Locked() {
		t.Fatalf("Unlock = %+v, %v", now, err)
	}
	records(t, s, "MX", remove(t))
	records(t, s, "TXT", func(c *dns.Client, r dns.Record) error {
		_, err := c.Update(ctx, cftest.ZoneID, r.ID, func(r *dns.Record) error { r.Content = "v=spf1 -all"; return nil })
		return err
	})
	is(email.StatusMisconfigured, true, false)
	if got := states(); !slices.Equal(got, []email.State{missing, missing, missing, differs, found}) {
		t.Fatalf("states %v", got)
	}
	if now, err := c.Enable(ctx, cftest.ZoneID); err != nil || now.Status != email.StatusMisconfiguredLocked || !now.Misconfigured() {
		t.Fatalf("Enable = %+v, %v", now, err)
	}
	if got := states(); !slices.Equal(got, []email.State{found, found, found, differs, found}) {
		t.Fatalf("states %v", got)
	}
	if now, err := c.Disable(ctx, cftest.ZoneID); err != nil || now.Enabled {
		t.Fatalf("Disable = %+v, %v", now, err)
	}
	// Another provider's server keeps it from being turned on.
	if _, err := dns.NewClient(s.Session()).Create(ctx, cftest.ZoneID, dns.Record{Type: "MX", Name: "example.com", Content: "mail.example.net", Priority: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Enable(ctx, cftest.ZoneID); err == nil || !strings.Contains(err.Error(), "2008") {
		t.Fatalf("Enable beside another provider answers %v", err)
	}
	if d, err := c.DNS(ctx, cftest.ZoneID, "example.com"); err != nil || len(d.Others) != 1 || d.Others[0].Content != "mail.example.net" {
		t.Fatalf("DNS = %+v, %v", d, err)
	}
	// Without the permission to read records, the needed ones are still listed.
	s.Handle("GET /zones/{zone}/dns_records", denied)
	if d, err := c.DNS(ctx, cftest.ZoneID, "example.com"); err != nil || d.Checked || len(d.Records) != 5 || d.Missing() {
		t.Fatalf("DNS without the permission = %+v, %v", d, err)
	}
}

// TestEditedRecords: a record Cloudflare added stays its own when it is edited, and goes with the others when routing is turned off.
func TestEditedRecords(t *testing.T) {
	s := cftest.Demo()
	c, ctx := email.NewClient(s.Session()), t.Context()
	if _, err := c.Unlock(ctx, cftest.ZoneID); err != nil {
		t.Fatal(err)
	}
	records(t, s, "MX", func(c *dns.Client, r dns.Record) error {
		_, err := c.Update(ctx, cftest.ZoneID, r.ID, func(r *dns.Record) error { r.Content = "mail" + r.Content[5:6] + ".example.net"; return nil })
		return err
	})
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-settings")
	app.WaitFor("id:others >> text:mail1.example.net", wait)
	app.Press("id:routing")
	app.WaitFor("text:/including those edited since/", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:others", wait)
	records(t, s, "MX", func(_ *dns.Client, r dns.Record) error { return fmt.Errorf("%s is still there", r.Content) })
}

// TestOlderServers: the names of Cloudflare's servers differ between zones and have changed, so one that is not needed now is not another provider's, to be deleted.
func TestOlderServers(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	for _, host := range []string{"isaac.mx.cloudflare.net", "mx.cloudflare.net.example.org"} {
		if _, err := dns.NewClient(s.Session()).Create(t.Context(), cftest.ZoneID, dns.Record{Type: "MX", Name: "example.com", Content: host, Priority: 5}); err != nil {
			t.Fatal(err)
		}
	}
	d, err := c.DNS(t.Context(), cftest.ZoneID, "example.com")
	if err != nil || len(d.Others) != 1 || d.Others[0].Content != "mx.cloudflare.net.example.org" {
		t.Fatalf("others are %+v, %v", d.Others, err)
	}
}

func denied(*cftest.Request) cftest.Response {
	return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
}

// TestQuotedRecords compares records written as DNS writes them: names without the zone, TXT in quoted pieces, hosts with a dot, and two SPF records.
func TestQuotedRecords(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	s.Handle("GET /zones/{zone}/email/routing/dns", func(*cftest.Request) cftest.Response {
		return cftest.Result([]map[string]any{{"type": "MX", "name": "@", "content": "Route1.mx.cloudflare.net", "priority": 1}, {"type": "TXT", "name": "k._domainkey", "content": "v=DKIM1; p=abcdef"}, {"type": "TXT", "name": "@", "content": "v=spf1 include:_spf.mx.cloudflare.net ~all"}})
	})
	has := map[string][]map[string]any{"MX": {{"type": "MX", "name": "example.com", "content": "route1.mx.cloudflare.net."}},
		"TXT": {{"type": "TXT", "name": "k._domainkey.example.com", "content": `"v=DKIM1; p=abc" "def"`}, {"type": "TXT", "name": "example.com", "content": `"v=spf1 include:_spf.mx.cloudflare.net ~all"`}}}
	s.Handle("GET /zones/{zone}/dns_records", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, has[r.URL.Query().Get("type")])
	})
	d, err := c.DNS(t.Context(), cftest.ZoneID, "example.com")
	if err != nil || len(d.Others) != 0 || slices.ContainsFunc(d.Records, func(r email.Record) bool { return r.State != email.StateFound }) {
		t.Fatalf("DNS = %+v, %v", d, err)
	}
	has["TXT"] = append(has["TXT"], map[string]any{"type": "TXT", "name": "example.com", "content": "v=spf1 include:_spf.example.net ~all"})
	if d, err = c.DNS(t.Context(), cftest.ZoneID, "example.com"); err != nil || d.Records[2].State != email.StateDiffers || strings.Count(d.Records[2].Now, "\n") != 1 {
		t.Fatalf("DNS with two SPF records = %+v, %v", d, err)
	}
}

// pick chooses an option of a Select.
func pick(app *nsgotest.App, id, option string) {
	app.WaitUntil(wait, func() bool { return app.Exists("id:"+id) && app.Enabled("id:"+id) })
	app.Press("id:" + id)
	app.WaitFor("role:option "+option, wait)
	app.Press("role:option " + option)
}

func TestAddRule(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:add")
	app.WaitFor("id:rule-form", wait)
	submit := func() bool { return app.Enabled("id:rule-form-submit") }
	if submit() {
		t.Fatal("an empty rule can be saved")
	}
	app.Type("id:rule-address", "support")
	app.WaitFor("id:rule-problem", wait)
	app.Clear("id:rule-address")
	app.Type("id:rule-address", "jobs@example.org")
	if got := app.Find("id:rule-problem"); !strings.Contains(got.Text, "@example.com") || got.Props.Role != core.RoleAlert {
		t.Fatalf("an address of another domain says %q as %v", got.Text, got.Props.Role)
	}
	app.Clear("id:rule-address")
	app.Type("id:rule-address", "jobs＠example．com")
	app.WaitForGone("id:rule-problem", wait)
	pick(app, "rule-destination", "support@acme.example")
	app.Type("id:rule-name", "Hiring")
	app.Press("id:rule-form-submit")
	app.WaitForGone("id:rule-form", wait)
	app.WaitFor("text:jobs@example.com", wait)
	r := rule(t, email.NewClient(s.Session()), "jobs@example.com")
	if _, kind, target, _ := r.Simple(); kind != email.Forward || target != "support@acme.example" || r.Name != "Hiring" || !r.Enabled {
		t.Fatalf("the rule is %+v", r)
	}
}

// TestDestinationChoices offers verified addresses only, and Workers that handle mail.
func TestDestinationChoices(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:add")
	app.WaitUntil(wait, func() bool { return app.Exists("id:rule-destination") && app.Enabled("id:rule-destination") })
	app.Press("id:rule-destination")
	app.WaitFor("role:option maya@acme.example", wait)
	if app.Exists("role:option finance@acme.example") {
		t.Fatal("an address not verified is offered")
	}
	app.Press("role:option maya@acme.example")
	app.Press("id:action-worker")
	app.WaitUntil(wait, func() bool { return app.Exists("id:rule-worker") && app.Enabled("id:rule-worker") })
	app.Press("id:rule-worker")
	app.WaitFor("role:option webhooks", wait)
	if app.Exists("role:option acme-api") {
		t.Fatal("a Worker without an email handler is offered")
	}
}

// TestEditRule changes the action alone, and a rule changed elsewhere keeps that change.
func TestEditRule(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:support@example.com", wait)
	id := rule(t, c, "support@example.com").ID
	elsewhere := func(change func(*email.Rule)) {
		t.Helper()
		if _, err := c.UpdateRule(t.Context(), cftest.ZoneID, id, func(r *email.Rule) error { change(r); return nil }); err != nil {
			t.Fatal(err)
		}
	}
	elsewhere(func(r *email.Rule) { r.Name, r.Priority = "Help desk", 4 })
	app.Press("text:support@example.com")
	app.WaitFor("id:rule-form", wait)
	app.Press("id:action-drop")
	app.Press("id:rule-form-submit")
	app.WaitForGone("id:rule-form", wait)
	app.WaitFor("text:Help desk", wait)
	if r := rule(t, c, "support@example.com"); r.Actions[0].Type != email.Drop || r.Name != "Help desk" || r.Priority != 4 {
		t.Fatalf("the rule is now %+v", r)
	}
	// Saving loads the rules again: that load must not bring the next change, or it is no news to the dialog.
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	elsewhere(func(r *email.Rule) { r.Actions = email.Do(email.Worker, "webhooks") })
	app.Press("text:support@example.com")
	app.WaitFor("id:rule-form", wait)
	app.Press("id:action-forward")
	pick(app, "rule-destination", "maya@acme.example")
	app.Press("id:rule-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
	if r := rule(t, c, "support@example.com"); r.Actions[0].Type != email.Worker {
		t.Fatalf("the newer action was overwritten: %+v", r)
	}
}

func TestCatchAll(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:All other addresses", wait)
	app.Press("text:All other addresses")
	app.WaitFor("id:rule-form", wait)
	if app.Exists("id:rule-address") || app.Exists("id:rule-delete") {
		t.Fatal("the catch-all rule has an address, or can be deleted")
	}
	app.Press("id:action-worker")
	pick(app, "rule-worker", "webhooks")
	app.Press("id:rule-form-submit")
	app.WaitForGone("id:rule-form", wait)
	last := rule(t, c, "")
	if last.Actions[0].Type != email.Worker || last.Enabled {
		t.Fatalf("the catch-all rule is %+v", last)
	}
	app.WaitUntil(wait, func() bool { return app.Enabled("id:rule-" + last.ID + " >> id:rule-enabled") })
	app.Press("id:rule-" + last.ID + " >> id:rule-enabled")
	app.WaitUntil(wait, func() bool { return rule(t, c, "").Enabled })
}

func TestEnableAndDeleteRule(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:press@example.com", wait)
	press := rule(t, c, "press@example.com")
	app.Press("id:rule-" + press.ID + " >> id:rule-enabled")
	app.WaitUntil(wait, func() bool { return rule(t, c, "press@example.com").Enabled })
	app.WaitUntil(wait, func() bool { return app.Enabled("id:rule-" + press.ID + " >> id:rule-enabled") })
	app.Type("id:search", "press")
	app.WaitForGone("text:hello@example.com", wait)
	app.Press("id:rule >> text:press@example.com")
	app.WaitFor("id:rule-delete", wait)
	app.Press("id:rule-delete")
	app.WaitFor("text:/press@example.com is then rejected/", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:no-match", wait)
	if slices.ContainsFunc(rules(t, c), func(r email.Rule) bool { return r.ID == press.ID }) {
		t.Fatal("the rule is still there")
	}
}

// TestDeleteDuplicate: Cloudflare keeps several rules for an address, so deleting one hands its mail to the next.
func TestDeleteDuplicate(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	if _, err := c.CreateRule(t.Context(), cftest.ZoneID, email.Rule{Enabled: true, Matchers: email.To("Hello@example.com"), Actions: email.Do(email.Drop, "")}); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	app.WaitFor("text:Hello@example.com", wait)
	app.Press("text:hello@example.com")
	app.WaitFor("id:rule-delete", wait)
	app.Press("id:rule-delete")
	app.WaitFor("text:Its mail then follows the other rules.", wait)
}

// TestUnknownRule shows rules the dialog has no fields for, and those a Worker's configuration keeps, without offering to edit them.
func TestUnknownRule(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/email/routing/rules", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []map[string]any{
			{"id": "r1", "enabled": true, "matchers": []any{map[string]any{"type": "regex", "field": "subject", "value": "^x", "flags": 1}}, "actions": []any{map[string]any{"type": "archive", "days": 30}}},
			{"id": "r2", "enabled": true, "matchers": []any{map[string]any{"type": "literal", "field": "to", "value": "both@example.com"}}, "actions": []any{map[string]any{"type": "forward", "value": []string{"a@example.net", "b@example.net"}}}},
			{"id": "r3", "enabled": true, "source": "wrangler", "matchers": []any{map[string]any{"type": "literal", "field": "to", "value": "own@example.com"}}, "actions": []any{map[string]any{"type": "worker", "value": []string{"webhooks"}}}},
		})
	})
	app := start(t, s, 900)
	app.WaitFor("text:regex subject ^x", wait)
	app.WaitFor("text:a@example.net, b@example.net", wait)
	app.Press("text:regex subject ^x")
	app.WaitFor("id:rule-info", wait)
	if got := app.Find("id:rule-json").Text; !strings.Contains(got, `"days":30`) || !strings.Contains(got, `"flags":1`) {
		t.Fatalf("the rule reads %s", got)
	}
	if app.Exists("id:rule-form-submit") {
		t.Fatal("an unknown rule can be saved")
	}
	app.Press("id:open-dashboard")
	if len(app.OpenedURLs) != 1 || !strings.HasSuffix(app.OpenedURLs[0], "/example.com/email/routing") {
		t.Fatalf("opened %v", app.OpenedURLs)
	}
	app.Press("id:rule-info-close")
	app.WaitForGone("id:rule-info", wait)
	if app.Enabled("id:rule-r3 >> id:rule-enabled") {
		t.Fatal("a rule of a Worker's configuration can be turned off")
	}
	app.Press("text:own@example.com")
	app.WaitFor("text:/Wrangler configuration/", wait)
}

func TestDestinations(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-destinations")
	app.WaitFor("text:finance@acme.example", wait)
	app.WaitFor("text:Pending", wait)
	app.Press("id:add")
	app.Type("id:address-email", "ops")
	if app.Enabled("id:address-form-submit") {
		t.Fatal("a name alone can be added")
	}
	app.Type("id:address-email", "@example.net")
	app.Press("id:address-form-submit")
	app.WaitFor("text:Confirmation sent to ops@example.net", wait)
	app.WaitFor("id:destination >> text:ops@example.net", wait)
	app.WaitForGone("id:address-form", wait)
	app.Press("text:maya@acme.example")
	app.WaitFor("id:address-delete", wait)
	app.Press("id:address-delete")
	app.WaitFor("text:/are disabled, on every website/", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:destination >> text:maya@acme.example", wait)
	if rule(t, c, "hello@example.com").Enabled {
		t.Fatal("a rule to the deleted address is on")
	}
}

// TestNoDestination leads from a rule to the address it needs.
func TestNoDestination(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/email/routing/addresses", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:add")
	app.WaitFor("id:rule-add-destination", wait)
	app.Press("id:rule-add-destination")
	app.WaitFor("id:address-form", wait)
	app.WaitForGone("id:rule-form", wait)
	app.WaitFor("id:no-destinations", wait)
}

// TestAddressesDenied lets the address be typed when the account's cannot be read.
func TestAddressesDenied(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/email/routing/addresses", denied)
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:add")
	app.Type("id:rule-address", "jobs")
	app.WaitFor("role:textbox Destination", wait)
	app.Type("id:rule-destination", "maya@acme.example")
	app.Press("id:rule-form-submit")
	app.WaitFor("text:jobs@example.com", wait)
}

// TestTurnOff says what it does to mail, then turns routing off and on again.
func TestTurnOff(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-settings")
	app.WaitFor("text:Locked", wait)
	app.WaitFor("id:records", wait)
	app.Press("id:routing")
	app.WaitFor("text:/Mail to example.com stops arriving/", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:lock", wait)
	if now, err := c.Settings(t.Context(), cftest.ZoneID); err != nil || now.Enabled {
		t.Fatalf("Settings = %+v, %v", now, err)
	}
	app.WaitUntil(wait, func() bool { return len(app.Query("text:Missing")) == 4 })
	app.Press("id:tab-rules")
	app.WaitFor("id:turn-on", wait)
	app.Press("id:turn-on")
	app.WaitForGone("id:notice", wait)
	if now, err := c.Settings(t.Context(), cftest.ZoneID); err != nil || !now.Enabled {
		t.Fatalf("Settings = %+v, %v", now, err)
	}
}

// TestTurnOnLoadsRules asks for the rules again when routing is turned on, for they may have been refused while it was off.
func TestTurnOnLoadsRules(t *testing.T) {
	s := cftest.Demo()
	c := email.NewClient(s.Session())
	if _, err := c.Disable(t.Context(), cftest.ZoneID); err != nil {
		t.Fatal(err)
	}
	refuse := true
	const at = "/zones/{zone}/email/routing/dns"
	s.Handle("GET /zones/{zone}/email/routing/rules", func(r *cftest.Request) cftest.Response {
		if refuse {
			return denied(r)
		}
		return cftest.Page(r, []any{})
	})
	s.Handle("POST "+at, func(r *cftest.Request) cftest.Response {
		refuse = false
		return cftest.Result(map[string]any{"id": "s", "name": "example.com", "enabled": true, "status": "ready"})
	})
	app := start(t, s, 900)
	app.WaitFor("id:failure", wait)
	app.WaitFor("id:turn-on", wait)
	app.Press("id:turn-on")
	app.WaitFor("text:All other addresses", wait)
}

// TestRecords unlocks the records, and adds what has gone since.
func TestRecords(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-settings")
	app.WaitFor("id:records", wait)
	app.Press("id:lock")
	app.WaitFor("text:/does not arrive without them/", wait)
	app.Press("id:confirm-action")
	app.WaitFor("text:Unlocked", wait)
	app.WaitForGone("id:confirm", wait)
	records(t, s, "MX", remove(t))
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	app.Press("id:refresh")
	app.WaitFor("id:add-missing", wait)
	app.WaitFor("text:Misconfigured", wait)
	app.Press("id:tab-rules")
	app.WaitFor("id:show-settings", wait)
	app.Press("id:show-settings")
	app.WaitFor("id:add-missing", wait)
	app.Press("id:add-missing")
	app.WaitForGone("id:add-missing", wait)
	app.WaitFor("text:Locked", wait)
}

// TestOtherProvider names the server in the way, and says why Cloudflare refuses.
func TestOtherProvider(t *testing.T) {
	s := cftest.Demo()
	if _, err := email.NewClient(s.Session()).Disable(t.Context(), cftest.ZoneID); err != nil {
		t.Fatal(err)
	}
	if _, err := dns.NewClient(s.Session()).Create(t.Context(), cftest.ZoneID, dns.Record{Type: "MX", Name: "example.com", Content: "mail.example.net", Priority: 5}); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	app.WaitFor("id:turn-on", wait)
	app.Press("id:tab-settings")
	app.WaitFor("id:others >> text:mail.example.net", wait)
	app.Press("id:routing")
	app.WaitFor("text:/Non-Cloudflare MX records exist/", wait)
}

// TestFailure says why the rules do not load, and loads them on Retry; the settings, which take another permission, fail by themselves.
func TestFailure(t *testing.T) {
	s := cftest.Demo()
	const at = "GET /zones/{zone}/email/routing/rules"
	s.Handle(at, denied)
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", wait)
	s.Handle(at, func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("text:All other addresses", wait)

	s = cftest.Demo()
	s.Handle("GET /zones/{zone}/email/routing", denied)
	app = start(t, s, 900)
	app.WaitFor("text:hello@example.com", wait)
	app.Press("id:tab-settings")
	app.WaitFor("id:failure", wait)
}

// TestPhone fits a phone: rows stack, and the forms work.
func TestPhone(t *testing.T) {
	for _, width := range []core.Points{390, 360} {
		app := start(t, cftest.Demo(), width)
		app.WaitFor("text:hello@example.com", wait)
		if app.Exists("text:Front desk") {
			t.Fatal("the rules have a third column on a phone")
		}
		for _, id := range []string{"add", "refresh", "tab-destinations"} {
			if b := app.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
				t.Errorf("%s is at %v in a window of %v", id, b, width)
			}
		}
		app.Press("id:add")
		app.Type("id:rule-address", "jobs")
		app.Press("id:action-drop")
		app.Press("id:rule-form-submit")
		app.WaitFor("text:jobs@example.com", wait)
	}
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	shot := func(app *nsgotest.App, name string) {
		app.Advance(time.Second)
		app.Screenshot(name)
	}
	tour := func(t *testing.T, app *nsgotest.App, prefix string) {
		app.WaitFor("text:hello@example.com", wait)
		shot(app, prefix+"rules")
		app.Press("id:add")
		app.WaitUntil(wait, func() bool { return app.Exists("id:rule-destination") && app.Enabled("id:rule-destination") })
		app.Type("id:rule-address", "support")
		shot(app, prefix+"add-rule")
		app.Press("id:rule-form-cancel")
		app.WaitForGone("id:rule-form", wait)
		app.Press("id:tab-destinations")
		app.WaitFor("text:finance@acme.example", wait)
		shot(app, prefix+"destinations")
		app.Press("id:tab-activity")
		app.WaitFor("id:messages", wait)
		app.WaitFor("id:chart", wait)
		shot(app, prefix+"activity")
		app.ScrollIntoView("id:message >> nth=5")
		shot(app, prefix+"messages")
		app.Press("id:message >> nth=5")
		app.WaitFor("id:message-info", wait)
		shot(app, prefix+"message")
		app.Press("id:message-info-close")
		app.WaitForGone("id:message-info", wait)
		app.Press("id:tab-sending")
		app.WaitFor("id:suppressions", wait)
		app.WaitFor("id:sending-domains", wait)
		shot(app, prefix+"sending")
		app.Press("id:sending-domains >> text:news.example.com")
		app.WaitFor("id:sending-info >> id:records", wait)
		shot(app, prefix+"sending-domain")
		app.Press("id:write-test")
		app.WaitFor("id:test-form", wait)
		shot(app, prefix+"test-message")
		app.Press("id:test-form-submit")
		app.WaitFor("id:confirm-action", wait)
		shot(app, prefix+"test-question")
		app.Press("id:confirm-action")
		app.WaitFor("id:test-info", wait)
		shot(app, prefix+"test-sent")
		app.Press("id:test-info-close")
		app.WaitForGone("id:test-info", wait)
		app.Press("text:amira@studio-north.example")
		app.WaitFor("id:suppression-info", wait)
		shot(app, prefix+"suppression")
		app.Press("id:suppression-info-close")
		app.WaitForGone("id:suppression-info", wait)
		app.Press("id:add")
		app.WaitFor("id:sending-form", wait)
		app.Type("id:sending-name", "shop.example.com")
		shot(app, prefix+"add-domain")
		app.Press("id:sending-form-cancel")
		app.WaitForGone("id:sending-form", wait)
		app.Press("id:tab-authentication")
		app.WaitFor("id:dmarc-record", wait)
		app.WaitFor("id:reports", wait)
		shot(app, prefix+"authentication")
		app.Press("id:spf-record-edit")
		app.WaitFor("id:spf-form", wait)
		shot(app, prefix+"edit-spf")
		app.Press("id:spf-form-cancel")
		app.WaitForGone("id:spf-form", wait)
		app.Press("id:dmarc-record-edit")
		app.WaitFor("id:dmarc-form", wait)
		app.Type("id:dmarc-reports", "reports@example.net")
		shot(app, prefix+"edit-dmarc")
		app.Press("id:dmarc-form-cancel")
		app.WaitFor("id:confirm-action", wait)
		app.Press("id:confirm-action")
		app.WaitForGone("id:dmarc-form", wait)
		app.Press("id:reports")
		app.WaitFor("id:confirm-action", wait)
		shot(app, prefix+"dmarc-reports")
		app.Press("id:confirm-cancel")
		app.WaitForGone("id:confirm", wait)
		app.Press("id:tab-settings")
		app.WaitFor("id:records", wait)
		shot(app, prefix+"settings")
		app.Press("id:routing")
		app.WaitFor("id:confirm-action", wait)
		shot(app, prefix+"turn-off")
	}
	t.Run("desktop", func(t *testing.T) {
		app := start(t, cftest.Demo(), 900)
		tour(t, app, "")
	})
	t.Run("more", func(t *testing.T) {
		s := cftest.Demo()
		records(t, s, "MX", func(c *dns.Client, r dns.Record) error {
			_, err := c.Update(t.Context(), cftest.ZoneID, r.ID, func(r *dns.Record) error { r.Content = "mail" + r.Content[5:6] + ".example.net"; return nil })
			return err
		})
		records(t, s, "TXT", func(c *dns.Client, r dns.Record) error {
			_, err := c.Update(t.Context(), cftest.ZoneID, r.ID, func(r *dns.Record) error { r.Content = "v=spf1 include:_spf.example.net ~all"; return nil })
			return err
		})
		app := start(t, s, 900)
		app.WaitFor("text:hello@example.com", wait)
		app.WaitFor("id:notice", wait)
		shot(app, "misconfigured")
		app.Press("text:deploys@example.com")
		app.WaitFor("id:rule-info", wait)
		shot(app, "managed")
		app.Press("id:rule-info-close")
		app.WaitForGone("id:rule-info", wait)
		app.Press("id:show-settings")
		app.WaitFor("id:others", wait)
		shot(app, "misconfigured-settings")
		app.Press("id:tab-destinations")
		app.WaitFor("text:finance@acme.example", wait)
		app.Press("text:finance@acme.example")
		app.WaitFor("id:address-info", wait)
		shot(app, "address")
	})
	t.Run("phone", func(t *testing.T) { tour(t, start(t, cftest.Demo(), 390), "phone-") })
	t.Run("chinese", func(t *testing.T) {
		app := nsgotest.Start(t, view(cftest.Demo()), nsgotest.Size(900, 700), env("zh-Hans-CN", false))
		app.WaitFor("text:其他所有地址", wait)
		tour(t, app, "zh-")
	})
	t.Run("dark", func(t *testing.T) {
		tour(t, nsgotest.Start(t, view(cftest.Demo()), nsgotest.Size(900, 700), env("en-US", true)), "dark-")
	})
}
