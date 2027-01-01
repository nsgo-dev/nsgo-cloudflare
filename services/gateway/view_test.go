package gateway_test

import (
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
	"github.com/nsgo-dev/nsgo-cloudflare/services/gateway"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func show(t *testing.T, s *session.Session, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	env.OS, env.Idiom = core.OSMacOS, core.IdiomDesktop
	if env.Locale == "" {
		env.Locale = "en-US"
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return gateway.View{Session: s, AccountID: cftest.AccountID} }, nsgotest.Size(width, 760), nsgotest.Environment(env))
	app.WaitFor("text:Security threats", wait)
	return app
}

func desktop(t *testing.T, s *cftest.Server) *nsgotest.App {
	t.Helper()
	return show(t, s.Session(), 1000, core.Environment{})
}

// choose picks an option of a menu or a Select.
func choose(app *nsgotest.App, trigger, option string) {
	app.WaitFor(trigger, wait)
	app.Press(trigger)
	app.WaitFor(option, wait)
	app.Press(option)
	app.WaitUntil(wait, func() bool { return !app.Exists("role:option") && !app.Exists("role:menuitem") })
}

func open(app *nsgotest.App, tab, row, page string) {
	app.Press("id:tab-" + tab)
	app.WaitFor("text:"+row, wait)
	app.Press("text:" + row)
	app.WaitFor("id:"+page, wait)
}

// row is the selector of a policy's row.
func row(t *testing.T, s *cftest.Server, name string) string {
	return "id:policy-" + policy(t, s, name).ID
}

func TestAddPolicy(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	app.Press("id:add")
	app.WaitFor("id:policy-form", wait)
	app.Type("id:policy-name", "No games")
	if app.Enabled("id:form-save") {
		t.Fatal("a policy that matches nothing can be saved")
	}
	app.Press("id:condition-add")
	app.WaitFor("id:condition-values", wait)
	app.Type("id:condition-values", "https://Games。example.com/x,bad_host!,")
	app.WaitFor("id:bad-value", wait)
	if app.Enabled("id:form-save") {
		t.Fatal("a policy for what is no domain can be saved")
	}
	app.Press("label:Remove bad_host!")
	app.WaitForGone("id:bad-value", wait)
	app.Press("id:condition-add")
	choose(app, "id:condition-kind >> nth=1", "id:kind-content")
	choose(app, "id:condition-pick", "text:Gaming")
	app.WaitFor("id:picked", wait)
	choose(app, "id:condition-not >> nth=1", "id:is-not")
	app.Press("id:match-any")
	app.Press("id:policy-block-page")
	app.Type("id:policy-reason", "Not at work.")
	app.Press("id:form-save")
	app.WaitForGone("id:policy-form", wait)
	app.WaitFor("text:No games", wait)
	made := policy(t, s, "No games")
	if want := `any(domains[*] == "games.example.com") or not(any(content_categories[*] in {100}))`; made.Traffic != want || made.Action != gateway.Block || !made.BlockPage || made.BlockReason != "Not at work." || !made.Enabled {
		t.Fatalf("saved %+v", made)
	}
}

// TestOverride answers with addresses or with one host.
func TestOverride(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	app.Press("text:Wiki inside")
	app.WaitFor("id:policy-form", wait)
	if got := app.Find("id:policy-reply").Text; got != "10.20.0.15, 10.20.0.16" {
		t.Fatalf("the answer is %q", got)
	}
	app.Clear("id:policy-reply")
	app.Type("id:policy-reply", "10.20.0.15 wiki.example.net")
	app.WaitUntil(wait, func() bool { return !app.Enabled("id:form-save") })
	app.Clear("id:policy-reply")
	app.Type("id:policy-reply", "Wiki.example.net")
	app.Press("id:form-save")
	app.WaitForGone("id:policy-form", wait)
	if got := policy(t, s, "Wiki inside"); got.OverrideHost != "wiki.example.net" || got.OverrideIPs != nil {
		t.Fatalf("saved %+v", got)
	}
}

// TestExpression edits a policy the conditions cannot say as text, and turns one into the other and back.
func TestExpression(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	app.Press("text:Archives and odd records")
	app.WaitFor("id:expression", wait)
	if app.Exists("id:use-builder") || app.Exists("id:condition") {
		t.Fatal("the conditions show for an expression they cannot say")
	}
	app.Clear("id:expression")
	app.Type("id:expression", `host == "a.example.com`)
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
	app.Type("id:expression", `"`)
	app.WaitFor("id:use-builder", wait)
	app.Press("id:use-builder")
	app.WaitFor("id:condition >> text:a.example.com", wait)
	app.Press("id:use-expression")
	app.WaitUntil(wait, func() bool {
		return app.Exists("id:expression") && app.Find("id:expression").Text == `host == "a.example.com"`
	})
	app.Press("id:form-save")
	app.WaitForGone("id:policy-form", wait)
	if got := policy(t, s, "Archives and odd records").Traffic; got != `host == "a.example.com"` {
		t.Fatalf("saved %s", got)
	}
}

// TestUntouched leaves a form nobody changed without a question, whatever words its expression has, and saves a name without rewriting it.
func TestUntouched(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	for _, name := range []string{"Vendors", "Blocked domains", "Wiki inside", "Safe search for guests", "No file sharing for contractors", "Archives and odd records"} {
		app.Press("text:" + name)
		app.WaitFor("id:policy-form", wait)
		app.Key("Escape")
		app.WaitForGone("id:policy-form", wait)
	}
	was := policy(t, s, "Blocked domains")
	app.Press("text:Blocked domains")
	app.WaitFor("id:policy-form", wait)
	app.WaitFor("id:condition-list >> text:Blocked domains", wait)
	app.Type("id:policy-name", " 2")
	app.Press("id:form-save")
	app.WaitForGone("id:policy-form", wait)
	if now := policy(t, s, "Blocked domains 2"); now.Traffic != was.Traffic || now.Precedence != was.Precedence {
		t.Fatalf("saved %+v", now)
	}
}

// TestOldForms saves a name for policies made elsewhere that this form would not make: one that matches all, and one with a value it takes for no domain.
func TestOldForms(t *testing.T) {
	for name, traffic := range map[string]string{"matches all": "", "no domain": `any(domains[*] in {"example.com" "-odd-.example.com"})`} {
		t.Run(name, func(t *testing.T) {
			s := cftest.Demo()
			old := kept(t, s, "rules/"+policy(t, s, "Vendors").ID)
			old["traffic"] = traffic
			s.Handle("GET /accounts/{account}/gateway/rules/{id}", func(*cftest.Request) cftest.Response { return cftest.Result(old) })
			s.Handle("GET /accounts/{account}/gateway/rules", func(*cftest.Request) cftest.Response { return cftest.Result([]any{old}) })
			saved := make(chan map[string]any, 1)
			s.Handle("PUT /accounts/{account}/gateway/rules/{id}", func(r *cftest.Request) cftest.Response {
				var in map[string]any
				r.Decode(&in)
				saved <- in
				return cftest.Result(old)
			})
			app := nsgotest.Start(t, func(*core.Scope) core.Node { return gateway.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(1000, 760))
			app.WaitFor("text:Vendors", wait)
			app.Press("text:Vendors")
			app.WaitFor("id:policy-form", wait)
			app.Type("id:policy-name", " and partners")
			if app.Exists("id:bad-value") || !app.Enabled("id:form-save") {
				t.Fatal("the policy cannot be saved")
			}
			if traffic != "" {
				app.Type("id:condition-values", "-new-.example.com,")
				app.WaitFor("id:bad-value", wait)
				app.Press("label:Remove -new-.example.com")
				app.WaitForGone("id:bad-value", wait)
			}
			app.Press("id:form-save")
			app.WaitForGone("id:policy-form", wait)
			if in := <-saved; in["name"] != "Vendors and partners" || in["traffic"] != any(traffic) && (traffic != "" || in["traffic"] != nil) {
				t.Fatalf("saved %v", in)
			}
		})
	}
}

// TestPlainLocation reads a location's ID without its dashes, as another tool may write it: it has its name, and is not offered again.
func TestPlainLocation(t *testing.T) {
	s := cftest.Demo()
	if _, err := client(s).UpdatePolicy(t.Context(), cftest.AccountID, policy(t, s, "Safe search for guests").ID, func(p *gateway.Policy) error {
		p.Traffic = strings.ReplaceAll(p.Traffic, "-", "")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	app := desktop(t, s)
	app.WaitFor("text:/Guest Wi-Fi/", wait)
	app.Press("text:Safe search for guests")
	app.WaitFor("id:condition >> text:Guest Wi-Fi", wait)
	app.Press("id:condition-pick")
	app.WaitFor("role:option >> text:Berlin office", wait)
	if app.Exists("role:option >> text:Guest Wi-Fi") {
		t.Fatal("the location is offered again")
	}
}

// TestChangedElsewhere keeps what someone else changed, and does not save over the same part.
func TestChangedElsewhere(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	was := policy(t, s, "Vendors")
	app.Press("text:Vendors")
	app.WaitFor("id:policy-form", wait)
	app.Type("id:policy-name", " and partners")
	if _, err := client(s).UpdatePolicy(t.Context(), cftest.AccountID, was.ID, func(p *gateway.Policy) error { p.Description = "Checked in June"; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("id:form-save")
	app.WaitForGone("id:policy-form", wait)
	if now := policy(t, s, "Vendors and partners"); now.Description != "Checked in June" {
		t.Fatalf("saved %+v", now)
	}
	app.Press("text:Vendors and partners")
	app.WaitFor("id:policy-form", wait)
	app.Type("id:policy-name", "!")
	if _, err := client(s).UpdatePolicy(t.Context(), cftest.AccountID, was.ID, func(p *gateway.Policy) error { p.Name = "Suppliers"; return nil }); err != nil {
		t.Fatal(err)
	}
	app.Press("id:form-save")
	app.WaitFor("text:/changed elsewhere/", wait)
	if policy(t, s, "Suppliers").ID != was.ID {
		t.Fatal("the other change is gone")
	}
}

func TestOrder(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	line := row(t, s, "Wiki inside")
	app.WaitFor(line+" >> text:/^5$/", wait)
	for _, step := range []struct{ item, place string }{{"policy-up", "4"}, {"policy-top", "2"}, {"policy-down", "3"}, {"policy-bottom", "9"}} {
		choose(app, line+" >> id:policy-menu", "id:"+step.item)
		app.WaitFor(line+" >> text:/^"+step.place+"$/", wait)
		app.WaitUntil(wait, func() bool { return app.Enabled(line + " >> id:policy-enabled") })
	}
	if list := dns(t, s); list[8].Name != "Wiki inside" || !list[0].ReadOnly {
		t.Fatalf("the order is %s", names(list))
	}
}

// TestSwitch turns policies of each kind on and off, and puts a refused change back.
func TestSwitch(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	for tab, name := range map[string]string{"dns": "Work hours", "network": "Production SSH", "http": "Uploads to AI"} {
		app.Press("id:tab-" + tab)
		line, on := row(t, s, name), policy(t, s, name).Enabled
		app.WaitFor(line, wait)
		app.Press(line + " >> id:policy-enabled")
		app.WaitUntil(wait, func() bool { return policy(t, s, name).Enabled != on })
		app.WaitUntil(wait, func() bool { return app.Enabled(line + " >> id:policy-enabled") })
	}
	app.Press("id:tab-dns")
	shared := row(t, s, "Acme Group baseline")
	app.WaitFor(shared, wait)
	if app.Enabled(shared + " >> id:policy-enabled") {
		t.Fatal("another account's policy can be switched")
	}
	s.Handle("PUT /accounts/{account}/gateway/rules/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	line := row(t, s, "Vendors")
	app.Press(line + " >> id:policy-enabled")
	app.WaitFor("text:/lacks the permission/", wait)
	app.WaitUntil(wait, func() bool { return app.Find(line + " >> id:policy-enabled").Props.Checked })
}

// TestRead opens a policy that is not edited here, with what it does and what it matches.
func TestRead(t *testing.T) {
	app := desktop(t, cftest.Demo())
	app.Press("text:Acme Group baseline")
	app.WaitFor("id:policy-info >> text:/^Acme Group$/", wait)
	app.Press("id:policy-info-close")
	app.WaitForGone("id:policy-info", wait)
	app.Press("id:tab-network")
	app.WaitFor("text:Production SSH", wait)
	app.Press("text:Production SSH")
	app.WaitFor("id:info-traffic", wait)
	app.WaitFor("id:info-identity", wait)
	app.WaitFor("id:info-posture", wait)
	if got := app.Find("id:kept").Text; !strings.Contains(got, "check_session.duration: 12h0m0s") {
		t.Fatalf("the settings are %s", got)
	}
}

func TestDeletePolicy(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	choose(app, row(t, s, "Work hours")+" >> id:policy-menu", "id:policy-delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("text:Work hours", wait)
	app.Press("text:Vendors")
	app.WaitFor("id:policy-form", wait)
	app.Press("id:form-delete")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:policy-form", wait)
	app.WaitForGone("text:Vendors", wait)
	if len(dns(t, s)) != 7 {
		t.Fatalf("left are %s", names(dns(t, s)))
	}
}

func TestLocation(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	open(app, "locations", "Berlin office", "location-page")
	berlin := location(t, s, "Berlin office")
	for _, address := range []string{berlin.HTTPS(), berlin.TLS(), "192.0.2.5", "192.0.2.6", berlin.IPv6} {
		app.WaitFor("id:addresses >> text:/^"+regexp.QuoteMeta(address)+"$/", wait)
	}
	app.Press("label:Copy DNS over HTTPS")
	if app.Clipboard != berlin.HTTPS() {
		t.Fatalf("copied %q", app.Clipboard)
	}
	app.Press("id:edit")
	app.WaitFor("id:location-form", wait)
	app.Type("id:location-networks", "192.0.2.77,2001:db8::/32,")
	app.WaitFor("id:bad-network", wait)
	app.Press("label:Remove 2001:db8::/32")
	app.WaitForGone("id:bad-network", wait)
	app.Press("id:endpoint-dot")
	app.Press("id:form-save")
	app.WaitForGone("id:location-form", wait)
	app.WaitFor("id:networks >> text:192.0.2.77/32", wait)
	app.WaitForGone("id:addresses >> text:/^"+regexp.QuoteMeta(berlin.TLS())+"$/", wait)
	now := location(t, s, "Berlin office")
	if now.Answers(gateway.OverTLS) || !slices.Equal(now.Networks, []string{"203.0.113.0/24", "203.0.113.128/25", "192.0.2.77/32"}) || !now.ClientSubnet {
		t.Fatalf("saved %+v", now)
	}
	app.Press("id:more")
	app.Press("id:delete")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "Berlin office")
	app.Press("id:confirm-action")
	app.WaitForGone("id:location-page", wait)
	app.WaitForGone("text:Berlin office", wait)
}

func TestAddLocation(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	app.Press("id:tab-locations")
	app.WaitFor("text:Warehouse", wait)
	app.Press("id:add")
	app.WaitFor("id:location-form", wait)
	app.Type("id:location-name", "Lisbon")
	app.Press("id:endpoint-ipv4")
	app.WaitFor("id:need-network", wait)
	app.Press("id:form-save")
	app.WaitFor("id:form-error", wait)
	app.Type("id:location-networks", "198.51.100.200")
	app.WaitForGone("id:need-network", wait)
	app.Press("id:form-save")
	app.WaitForGone("id:location-form", wait)
	app.WaitFor("id:location-page >> text:Lisbon", wait)
	app.WaitFor("id:addresses >> text:/^192.0.2.5$/", wait)
	app.Press("label:Back")
	app.WaitForGone("id:location-page", wait)
	app.WaitFor("text:Lisbon", wait)
}

func TestList(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	open(app, "lists", "Blocked domains", "list-page")
	app.WaitFor("text:free-gifts.example.org", wait)
	app.Press("id:add-entries")
	app.WaitFor("id:entries-form", wait)
	app.Type("id:list-items", "New.example.org, Reported today\n*.example.org")
	app.WaitFor("id:bad-entry", wait)
	if app.Enabled("id:entries-form-submit") {
		t.Fatal("a wildcard can be added")
	}
	app.Clear("id:list-items")
	app.Type("id:list-items", "New.example.org, Reported today")
	app.Press("id:entries-form-submit")
	app.WaitForGone("id:entries-form", wait)
	app.Type("id:search", "reported today")
	app.WaitFor("text:new.example.org", wait)
	app.Press("id:entry-remove")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitFor("id:no-match", wait)
	if n := list(t, s, "Blocked domains").Count; n != 126 {
		t.Fatalf("the list has %d entries", n)
	}
	app.Press("id:more")
	app.Press("id:delete")
	app.WaitFor("text:/1 Gateway policy uses it/", wait)
	app.Type("id:confirm-name", "Blocked domains")
	app.Press("id:confirm-action")
	app.WaitFor("id:confirm-error", wait)
	app.Press("id:confirm-cancel")
}

// TestListUsers counts the policies that name a list in what they say of who asks, and claims nothing while they are not known.
func TestListUsers(t *testing.T) {
	s := cftest.Demo()
	laptops := list(t, s, "Company laptops").ID
	if _, err := client(s).UpdatePolicy(t.Context(), cftest.AccountID, policy(t, s, "Production SSH").ID, func(p *gateway.Policy) error {
		p.Identity = "identity.devices.serial_number in $" + strings.ReplaceAll(laptops, "-", "")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ask := func(app *nsgotest.App, name string) {
		open(app, "lists", name, "list-page")
		app.Press("id:more")
		app.Press("id:delete")
		app.WaitFor("id:confirm-name", wait)
	}
	app := desktop(t, s)
	ask(app, "Company laptops")
	app.WaitFor("text:/1 Gateway policy uses it/", wait)
	app.Type("id:confirm-name", "Company laptops")
	app.Press("id:confirm-action")
	app.WaitFor("text:/list is used by the rule Production SSH/", wait)
	app.Press("id:confirm-cancel")
	app.Press("label:Back")
	app.WaitForGone("id:list-page", wait)
	ask(app, "Risky downloads")
	app.WaitFor("text:/No Gateway policy uses it/", wait)

	s.Handle("GET /accounts/{account}/gateway/rules", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app = nsgotest.Start(t, func(*core.Scope) core.Node { return gateway.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(1000, 760))
	app.WaitFor("text:/lacks the permission/", wait)
	ask(app, "Company laptops")
	if app.Exists("text:/olicy uses it/") {
		t.Fatal("the question says who uses the list though the policies did not load")
	}
}

func TestAddList(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	app.Press("id:tab-lists")
	app.WaitFor("text:Vendors", wait)
	app.Press("id:add")
	app.WaitFor("id:list-form", wait)
	app.Type("id:list-name", "Printers")
	choose(app, "id:list-type", "id:type-IP")
	app.Type("id:list-items", "192.0.2.10\n192.0.2.11")
	app.Press("id:list-form-submit")
	app.WaitFor("id:list-page >> text:192.0.2.11", wait)
	app.Press("id:more")
	app.Press("id:edit")
	app.WaitFor("id:list-form", wait)
	app.Type("id:list-description", "Third floor")
	app.Press("id:list-form-submit")
	app.WaitForGone("id:list-form", wait)
	if made := list(t, s, "Printers"); made.Count != 2 || made.Type != gateway.IPs || made.Description != "Third floor" {
		t.Fatalf("saved %+v", made)
	}
	app.Press("id:more")
	app.Press("id:delete")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "Printers")
	app.Press("id:confirm-action")
	app.WaitForGone("id:list-page", wait)
	app.WaitForGone("text:Printers", wait)
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	refuse := true
	s.Handle("GET /accounts/{account}/gateway/rules", func(*cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result([]any{})
	})
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return gateway.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(940, 760))
	app.WaitFor("text:/lacks the permission/", wait)
	app.Press("id:tab-lists")
	app.WaitFor("text:Vendors", wait)
	app.Press("id:tab-dns")
	refuse = false
	app.Press("id:retry")
	app.WaitFor("id:no-policies", wait)
}

// TestSavedWhileAsking ends a save while the form asks something, which goes away with it.
func TestSavedWhileAsking(t *testing.T) {
	for name, button := range map[string]string{"discard": "label:Back", "delete": "id:form-delete"} {
		t.Run(name, func(t *testing.T) {
			s := late.New(cftest.Demo())
			app := show(t, s.Session(), 1000, core.Environment{})
			app.Press("text:Vendors")
			app.WaitFor("id:policy-form", wait)
			app.Type("id:policy-name", " today")
			save := s.Hold(http.MethodPut, "")
			app.Press("id:form-save")
			save.Given()
			app.Press(button)
			app.WaitFor("id:confirm-action", wait)
			save.Arrive()
			app.WaitForGone("id:policy-form", wait)
			app.WaitForGone("id:confirm-action", wait)
			app.WaitFor("text:Vendors today", wait)
		})
	}
}

// TestChangeDuringRefresh switches a policy while an answer from before is on its way, which must not bring the old state back.
func TestChangeDuringRefresh(t *testing.T) {
	s := late.New(cftest.Demo())
	app := show(t, s.Session(), 1000, core.Environment{})
	line := row(t, s.Server, "Vendors")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	old := s.Hold(http.MethodGet, "/gateway/rules")
	app.Press("id:refresh")
	old.Given()
	app.Press(line + " >> id:policy-enabled")
	app.WaitUntil(wait, func() bool { return app.Enabled(line + " >> id:policy-enabled") })
	old.Arrive()
	app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
	if app.Find(line + " >> id:policy-enabled").Props.Checked {
		t.Fatal("the older answer brought the old state back")
	}
}

// TestPhone goes through the pages in a window as wide as a small phone, where nothing may stand past its edge.
func TestPhone(t *testing.T) {
	const width = 360
	app := show(t, cftest.Demo().Session(), width, core.Environment{})
	within := func(page string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			for _, v := range app.Query("id:" + id) {
				if f := v.Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
					t.Errorf("%s: %s stands at %v", page, id, f)
				}
			}
		}
	}
	if app.Exists("text:Matches") {
		t.Fatal("the columns' titles show on a phone")
	}
	within("policies", "policy-enabled", "policy-menu", "add")
	switches := app.Query("id:policy-enabled")
	for _, v := range switches {
		// The shared policy has no menu beside its switch.
		if x, want := v.Bounds().Origin.X, switches[0].Bounds().Origin.X; x != want {
			t.Errorf("a policy's switch stands at %v, the first at %v", x, want)
		}
	}
	app.Press("text:No file sharing for contractors")
	app.WaitFor("id:condition >> nth=1", wait)
	within("policy", "condition", "condition-kind", "condition-not", "condition-remove", "condition-pick", "form-save", "policy-action")
	app.Key("Escape")
	app.WaitForGone("id:policy-form", wait)
	open(app, "locations", "Berlin office", "location-page")
	app.WaitFor("id:addresses", wait)
	within("location", "address", "edit", "more")
	app.Press("id:edit")
	app.WaitFor("id:location-form", wait)
	within("location form", "endpoint-doh", "location-networks", "form-save")
	app.Key("Escape")
	app.WaitForGone("id:location-form", wait)
	app.Key("Escape")
	app.WaitForGone("id:location-page", wait)
	open(app, "lists", "Vendors", "list-page")
	app.WaitFor("text:status.example.org", wait)
	within("list", "entry-remove", "add-entries", "more")
	app.Key("Escape")
	app.WaitForGone("id:list-page", wait)
	app.Press("id:tab-activity")
	app.WaitFor("id:rank-1", wait)
	within("activity", "metric-queries", "metric-blocked", "period-month", "by-policy", "outcome", "rank-1", "rank-50")
}

// TestConditionLabels tells the conditions of one kind apart by a number, which follows when one above goes.
func TestConditionLabels(t *testing.T) {
	app := desktop(t, cftest.Demo())
	app.Press("id:add")
	app.WaitFor("id:policy-form", wait)
	for _, c := range []struct{ kind, field, name string }{{"domainlist", "id:condition-list", "Domain in list"}, {"app", "id:condition-pick", "Application"}} {
		for i := range 2 {
			app.Press("id:condition-add")
			choose(app, "id:condition-kind >> nth="+strconv.Itoa(i), "id:kind-"+c.kind)
		}
		app.WaitUntil(wait, func() bool { return len(app.Query(c.field)) == 2 })
		if label := app.Find(c.field + " >> nth=1").Props.Label; !strings.Contains(label, c.name+" 2") {
			t.Errorf("the second is called %q", label)
		}
		app.Press("id:condition-remove >> nth=0")
		app.WaitUntil(wait, func() bool { return len(app.Query(c.field)) == 1 })
		if label := app.Find(c.field).Props.Label; !strings.Contains(label, c.name) || strings.Contains(label, "2") {
			t.Errorf("the one that is left is called %q", label)
		}
		app.Press("id:condition-remove")
		app.WaitForGone("id:condition", wait)
	}
}

// TestLabels finds what stands beside its words by the name a screen reader says.
func TestLabels(t *testing.T) {
	s := cftest.Demo()
	app := desktop(t, s)
	line := row(t, s, "Vendors")
	// The lists' names come with an answer of their own.
	app.WaitUntil(wait, func() bool { return strings.Contains(app.Find(line).Props.Label, "list Vendors") })
	if label := app.Find(line).Props.Label; !strings.HasPrefix(label, "2 Vendors, Action Allow, Matches Domain in list Vendors") || !strings.HasSuffix(label, "Enabled On") {
		t.Errorf("a policy's row is called %q", label)
	}
	for _, want := range []string{"Enable Vendors", "More for Vendors"} {
		app.WaitFor("label:"+want, wait)
	}
	app.Press("text:Security threats")
	app.WaitFor("id:policy-form", wait)
	for _, want := range []string{"Security category: Condition", "Security category: Comparison", "Remove Security category", "Remove Malware", "Action", "Show the block page", "Message on the block page", "Enabled", "Delete"} {
		app.WaitFor("id:policy-form >> label:"+want, wait)
	}
}
