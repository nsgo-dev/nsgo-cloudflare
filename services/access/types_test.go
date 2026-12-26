package access_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
)

// saved is the part of the application id that name holds, as Cloudflare keeps it.
func saved(t *testing.T, s *cftest.Server, id, name string) string {
	t.Helper()
	raw, err := json.Marshal(kept(t, s, "apps/"+id)[name])
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSaaS(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	made, err := c.CreateApp(ctx, cftest.AccountID, access.App{Type: access.SaaS, Name: "Tickets", Launcher: true, Policies: []access.Policy{policy(t, s, "Engineering")},
		SignOn: access.SignOn{Protocol: access.OIDC, Redirects: []string{"https://tickets.example.net/callback"}, Scopes: []string{"openid", "email"}, Launch: "https://tickets.example.net"}})
	if err != nil || made.SignOn.Secret == "" || made.SignOn.ClientID == "" || len(made.Policies) != 1 {
		t.Fatalf("CreateApp = %+v, %v", made, err)
	}
	if got := saved(t, s, made.ID, "saas_app"); !strings.Contains(got, `"grant_types":["authorization_code"]`) || !strings.Contains(got, `"scopes":["openid","email"]`) || strings.Contains(got, "client_secret") {
		t.Fatalf("saved %s", got)
	}
	for _, set := range made.Settings() {
		if strings.Contains(set.Value, made.SignOn.Secret) {
			t.Errorf("%s shows the secret", set.Name)
		}
	}
	changed, err := c.UpdateApp(ctx, cftest.AccountID, made.ID, func(a *access.App) error {
		a.SignOn.PKCE, a.SignOn.Refresh = true, true
		return nil
	})
	if err != nil || changed.SignOn.ClientID != made.SignOn.ClientID || changed.SignOn.Secret != "" || !strings.Contains(saved(t, s, made.ID, "saas_app"), `"grant_types":["authorization_code_with_pkce","refresh_tokens"]`) {
		t.Fatalf("UpdateApp = %+v, %v", changed, err)
	}
	if changed, err = c.UpdateApp(ctx, cftest.AccountID, made.ID, func(a *access.App) error {
		a.SignOn.PKCE, a.SignOn.Refresh = false, false
		return nil
	}); err != nil || changed.SignOn.PKCE || !strings.Contains(saved(t, s, made.ID, "saas_app"), `"grant_types":["authorization_code"]`) {
		t.Fatalf("UpdateApp = %+v, %v", changed, err)
	}

	saml, err := c.CreateApp(ctx, cftest.AccountID, access.App{Type: access.SaaS, Name: "Books", SignOn: access.SignOn{Protocol: access.SAML, EntityID: "books", Consumer: "https://books.example.net/acs", NameID: "email"}})
	if err != nil || saml.SignOn.Endpoint == "" || saml.SignOn.Issuer == "" || saml.SignOn.PublicKey == "" || saml.SignOn.Secret != "" {
		t.Fatalf("CreateApp = %+v, %v", saml, err)
	}
	if _, err := c.CreateApp(ctx, cftest.AccountID, access.App{Type: "infrastructure", Name: "SSH"}); err == nil {
		t.Fatal("an application of a type that is edited elsewhere was made")
	}
}

// TestOtherFlows keeps the flows that no field is about.
func TestOtherFlows(t *testing.T) {
	s := cftest.New()
	var sent map[string]any
	s.Handle("GET /accounts/{account}/access/apps/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "x", "name": "Old", "type": "saas", "saas_app": map[string]any{"auth_type": "oidc", "redirect_uris": []any{"https://a.example.com"}, "grant_types": []any{"hybrid", "authorization_code"}, "hybrid_and_implicit_options": map[string]any{"return_id_token_from_authorization_endpoint": true}, "custom_claims": nil}})
	})
	s.Handle("PUT /accounts/{account}/access/apps/{id}", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(sent)
	})
	if _, err := client(s).UpdateApp(t.Context(), "a", "x", func(a *access.App) error { a.Name = "New"; return nil }); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(sent["saas_app"])
	if string(raw) != `{"auth_type":"oidc","grant_types":["hybrid","authorization_code"],"hybrid_and_implicit_options":{"return_id_token_from_authorization_endpoint":true},"redirect_uris":["https://a.example.com"],"scopes":[]}` {
		t.Fatalf("sent %s", raw)
	}
}

// TestNoSaaSApp reads answers that leave out how the service signs in, which nobody can edit then.
func TestNoSaaSApp(t *testing.T) {
	for _, on := range []any{nil, "x", []any{}} {
		s := cftest.New()
		s.Handle("GET /accounts/{account}/access/apps/{id}", func(*cftest.Request) cftest.Response {
			return cftest.Result(map[string]any{"id": "x", "name": "Old", "type": "saas", "saas_app": on, "policies": nil})
		})
		a, err := client(s).App(t.Context(), "a", "x")
		if err != nil || a.Editable() {
			t.Errorf("%v reads as %+v, %v", on, a, err)
		}
	}
}

func TestPrivateDestinations(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	made, err := c.CreateApp(ctx, cftest.AccountID, access.App{Name: "Internal", Destinations: []access.Destination{
		{Type: access.Private, Address: "wiki.internal", Ports: "443"}, {Type: access.Private, Address: "10.0.0.1", Ports: "8000-8099", Protocol: "tcp"}}})
	if err != nil || made.Domain != "" || made.Address() != "wiki.internal:443" {
		t.Fatalf("CreateApp = %+v, %v", made, err)
	}
	if got := saved(t, s, made.ID, "destinations"); got != `[{"hostname":"wiki.internal","port_range":"443","type":"private"},{"cidr":"10.0.0.1","l4_protocol":"tcp","port_range":"8000-8099","type":"private"}]` {
		t.Fatalf("saved %s", got)
	}
	if _, err := c.UpdateApp(ctx, cftest.AccountID, made.ID, func(a *access.App) error {
		a.Destinations[0].Address, a.Destinations[0].Ports = "2001:db8::/48", ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := saved(t, s, made.ID, "destinations"); !strings.HasPrefix(got, `[{"cidr":"2001:db8::/48","type":"private"},`) {
		t.Fatalf("saved %s", got)
	}
}

func TestOwnPolicies(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	admin := app(t, s, "Admin")
	first, second := admin.Policies[0], admin.Policies[1]
	got, err := c.UpdateAppPolicy(ctx, cftest.AccountID, admin.ID, second.ID, func(p *access.Policy) error { p.Name = "Audit"; return nil })
	if err != nil || got.Name != "Audit" || got.Precedence != 2 {
		t.Fatalf("UpdateAppPolicy = %+v, %v", got, err)
	}
	if !slices.Contains(got.Settings(), access.Setting{Name: "purpose_justification_required", Value: "true"}) {
		t.Errorf("the policy lost %v", got.Settings())
	}
	// Their order goes with the application, and nothing of them is lost.
	changed, err := c.UpdateApp(ctx, cftest.AccountID, admin.ID, func(a *access.App) error { slices.Reverse(a.Policies); return nil })
	if err != nil || len(changed.Policies) != 2 || changed.Policies[0].ID != second.ID || changed.Policies[1].Name != "Admins" || len(changed.Policies[1].Include) != 2 || len(changed.Policies[0].Settings()) == 0 {
		t.Fatalf("UpdateApp = %+v, %v", changed.Policies, err)
	}
	if err := c.MakeReusable(ctx, cftest.AccountID, admin.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	if p, err := c.Policy(ctx, cftest.AccountID, first.ID); err != nil || p.Name != "Admins" || p.Apps != 1 {
		t.Fatalf("Policy = %+v, %v", p, err)
	}
	for range 2 {
		if err := c.DeleteAppPolicy(ctx, cftest.AccountID, admin.ID, second.ID); err != nil {
			t.Fatal(err)
		}
	}
	if now := app(t, s, "Admin").Policies; len(now) != 1 || now[0].ID != first.ID {
		t.Fatalf("the application has %+v", now)
	}
	ssh := app(t, s, "Production SSH")
	if err := c.MakeReusable(ctx, cftest.AccountID, ssh.ID, ssh.Policies[0].ID); err == nil || !strings.Contains(err.Error(), "infrastructure") {
		t.Fatalf("a policy of an infrastructure application: %v", err)
	}
}

func within(t *testing.T, app *nsgotest.App, width core.Points, ids ...string) {
	t.Helper()
	for _, id := range ids {
		app.ScrollIntoView("id:" + id)
		if b := app.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
			t.Errorf("%s is at %v in a window of %v", id, b, width)
		}
	}
}

func newApp(t *testing.T, s *cftest.Server, width core.Points, kind string) *nsgotest.App {
	t.Helper()
	app := start(t, s, width, core.Environment{})
	app.WaitFor("text:Grafana", wait)
	app.Press("id:add")
	app.WaitFor("id:app-form", wait)
	choose(app, "id:app-type", "id:type-"+kind)
	return app
}

func scrollPress(app *nsgotest.App, selector string) {
	app.WaitFor(selector, wait)
	app.ScrollIntoView(selector)
	app.Press(selector)
}

func TestAddBookmark(t *testing.T) {
	for _, width := range []core.Points{940, 360} {
		s := cftest.Demo()
		ui := newApp(t, s, width, access.Bookmark)
		ui.Type("id:app-name", "Status")
		ui.WaitFor("id:app-address", wait)
		text(ui, "id:nobody", "everyone in the organization sees it")
		ui.Type("id:app-address", "status page")
		if ui.Enabled("id:form-save") {
			t.Fatal("a bookmark that nobody can open can be saved")
		}
		ui.WaitFor("role:alert", wait)
		ui.Clear("id:app-address")
		ui.Type("id:app-address", "https://status.example.com/")
		ui.Type("id:app-logo", "http://example.com/status.png")
		ui.WaitFor("role:alert", wait)
		if ui.Enabled("id:form-save") {
			t.Fatal("a logo that Cloudflare does not show can be saved")
		}
		ui.Clear("id:app-logo")
		ui.Type("id:app-logo", "https://example.com/status.png")
		within(t, ui, width, "app-type", "app-address", "app-logo")
		if ui.Exists("id:app-hosts") || ui.Exists("id:method-all") {
			t.Fatal("a bookmark asks who may sign in")
		}
		ui.Press("id:form-save")
		ui.WaitFor("id:app-page", wait)
		made := app(t, s, "Status")
		if made.Type != access.Bookmark || made.Domain != "https://status.example.com/" || made.Logo != "https://example.com/status.png" || !made.Launcher {
			t.Fatalf("saved %+v", made)
		}
		if got := kept(t, s, "apps/"+made.ID); got["destinations"] != nil || got["session_duration"] != nil || got["allowed_idps"] != nil {
			t.Fatalf("saved %v", got)
		}
	}
}

// TestEditBookmark gives a bookmark a policy, one it does not take first.
func TestEditBookmark(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("text:Runbooks")
	ui.WaitFor("id:nobody >> text:/everyone/", wait)
	ui.Press("id:edit")
	ui.WaitFor("id:attach", wait)
	choose(ui, "id:attach", "text:Contractors, approved")
	ui.Press("id:form-save")
	text(ui, "id:form-error", "do not support this policy")
	ui.Press("id:attached-remove")
	ui.WaitForGone("id:attached", wait)
	choose(ui, "id:attach", "text:Engineering")
	ui.Press("id:form-save")
	ui.WaitForGone("id:app-form", wait)
	ui.WaitFor("id:policies >> text:Engineering >> nth=0", wait)
	if now := app(t, s, "Runbooks"); len(now.Policies) != 1 || now.Domain != "https://wiki.example.com/runbooks" || now.Logo == "" {
		t.Fatalf("saved %+v", now)
	}
}

func TestAddOIDC(t *testing.T) {
	for _, width := range []core.Points{940, 360} {
		s := cftest.Demo()
		ui := newApp(t, s, width, access.SaaS)
		ui.Type("id:app-name", "Tickets")
		ui.WaitFor("id:saas-redirects", wait)
		ui.Type("id:saas-redirects", "tickets,")
		text(ui, "id:bad-redirect", "tickets")
		ui.Press("label:Remove tickets")
		ui.WaitForGone("id:bad-redirect", wait)
		// The address is saved though nobody entered it.
		ui.Type("id:saas-redirects", "https://tickets.example.net/callback")
		if ui.Enabled("id:scope-openid") {
			t.Fatal("the scope that says who it is can be left out")
		}
		scrollPress(ui, "id:scope-groups")
		scrollPress(ui, "id:saas-pkce")
		scrollPress(ui, "id:saas-refresh")
		if ui.Enabled("id:form-save") {
			t.Fatal("a tile that leads nowhere can be saved")
		}
		ui.ScrollIntoView("id:saas-launch")
		ui.Type("id:saas-launch", "https://tickets.example.net")
		within(t, ui, width, "saas-protocol", "saas-redirects", "saas-launch")
		ui.Press("id:form-save")
		ui.WaitFor("id:secret-dialog", wait)
		secret := ui.Find("id:client-secret").Text
		ui.Press("id:copy-client-secret")
		if secret == "" || ui.Clipboard != secret {
			t.Fatalf("copied %d characters of a secret of %d", len(ui.Clipboard), len(secret))
		}
		ui.Press("id:secret-done")
		ui.WaitForGone("id:secret-dialog", wait)
		ui.WaitFor("id:app-page", wait)
		made := app(t, s, "Tickets")
		on := made.SignOn
		if made.Type != access.SaaS || !slices.Equal(on.Redirects, []string{"https://tickets.example.net/callback"}) || !slices.Equal(on.Scopes, []string{"openid", "email", "profile"}) || !on.PKCE || !on.Refresh || on.Launch != "https://tickets.example.net" || made.Session != "" {
			t.Fatalf("saved %+v", made)
		}
		ui.WaitFor("id:saas-config >> text:https://acme.cloudflareaccess.com/cdn-cgi/access/sso/oidc/"+on.ClientID+"/.well-known/openid-configuration", wait)
		if len(ui.Query("text:"+secret)) > 0 {
			t.Fatal("the secret still shows")
		}
		within(t, ui, width, "saas-client-id", "saas-config", "saas-userinfo")
	}
}

// TestHiddenLaunch keeps the address of the tile in sight while it is what holds the button, though nothing shows the tile.
func TestHiddenLaunch(t *testing.T) {
	s := cftest.Demo()
	ui := newApp(t, s, 940, access.SaaS)
	ui.Type("id:app-name", "Tickets")
	ui.WaitFor("id:saas-redirects", wait)
	ui.Type("id:saas-redirects", "https://tickets.example.net/callback")
	ui.ScrollIntoView("id:saas-launch")
	ui.Type("id:saas-launch", "tickets")
	scrollPress(ui, "id:app-launcher")
	if ui.Enabled("id:form-save") || !ui.Exists("id:saas-launch") {
		t.Fatal("nothing shows why the application cannot be saved")
	}
	ui.Clear("id:saas-launch")
	ui.WaitForGone("id:saas-launch", wait)
	if !ui.Enabled("id:form-save") {
		t.Fatal("an application that the App Launcher does not show needs an address for it")
	}
}

func TestAddSAML(t *testing.T) {
	s := cftest.Demo()
	ui := newApp(t, s, 940, access.SaaS)
	ui.Type("id:app-name", "Books")
	choose(ui, "id:saas-protocol", "id:protocol-saml")
	ui.WaitFor("id:saas-entity", wait)
	ui.Type("id:saas-entity", "https://books.example.net")
	ui.Type("id:saas-consumer", "books.example.net")
	if ui.Enabled("id:form-save") {
		t.Fatal("an address without a scheme can be saved")
	}
	ui.Clear("id:saas-consumer")
	ui.Type("id:saas-consumer", "https://books.example.net/acs")
	choose(ui, "id:saas-name-id", "id:name-id")
	ui.Press("id:form-save")
	ui.WaitFor("id:app-page", wait)
	ui.WaitFor("id:saas-endpoint >> text:/cdn-cgi.access.sso.saml/", wait)
	if ui.Exists("id:secret-dialog") {
		t.Fatal("SAML has no secret to show")
	}
	if on := app(t, s, "Books").SignOn; on.EntityID != "https://books.example.net" || on.Consumer != "https://books.example.net/acs" || on.NameID != "id" {
		t.Fatalf("saved %+v", on)
	}
}

// TestEditSaaS changes what the form knows of a service, and keeps what it does not.
func TestEditSaaS(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	id := app(t, s, "Notion").ID
	ui.Press("text:Notion")
	ui.WaitFor("id:sign-on", wait)
	text(ui, "id:kept", "saas_app.custom_attributes[0].name: department")
	ui.Press("label:Copy Public key")
	if len(ui.Clipboard) < 100 {
		t.Fatalf("copied %q of the public key", ui.Clipboard)
	}
	ui.Press("id:edit")
	ui.WaitFor("id:saas-consumer", wait)
	ui.Clear("id:saas-consumer")
	ui.Type("id:saas-consumer", "https://www.notion.so/sso/saml/2")
	if _, err := client(s).UpdateApp(t.Context(), cftest.AccountID, id, func(a *access.App) error { a.SignOn.NameID = "id"; return nil }); err != nil {
		t.Fatal(err)
	}
	ui.Press("id:form-save")
	ui.WaitForGone("id:app-form", wait)
	got := saved(t, s, id, "saas_app")
	for _, part := range []string{`"consumer_service_url":"https://www.notion.so/sso/saml/2"`, `"name_id_format":"id"`, `"custom_attributes":[{"name":"department","source":{"name":"department"}}]`, `"sso_endpoint":"https://acme`} {
		if !strings.Contains(got, part) {
			t.Errorf("%s is not in %s", part, got)
		}
	}
	ui.Press("id:edit")
	ui.WaitFor("id:saas-entity", wait)
	ui.Type("id:saas-entity", "/3")
	if _, err := client(s).UpdateApp(t.Context(), cftest.AccountID, id, func(a *access.App) error { a.SignOn.EntityID = "other"; return nil }); err != nil {
		t.Fatal(err)
	}
	ui.Press("id:form-save")
	text(ui, "id:form-error", "changed elsewhere")
}

func TestPrivateForm(t *testing.T) {
	for _, width := range []core.Points{940, 360} {
		s := cftest.Demo()
		ui := newApp(t, s, width, access.SelfHosted)
		ui.Type("id:app-name", "Internal")
		scrollPress(ui, "id:private-add")
		ui.WaitFor("id:private-address", wait)
		if ui.Enabled("id:form-save") {
			t.Fatal("a private destination without an address can be saved")
		}
		ui.Type("id:private-address", "10.0.0")
		ui.WaitFor("role:alert", wait)
		ui.Type("id:private-address", ".0/24")
		ui.WaitForGone("role:alert", wait)
		ui.Type("id:private-ports", "80,443")
		if ui.Enabled("id:form-save") {
			t.Fatal("a list of ports can be saved")
		}
		ui.Clear("id:private-ports")
		ui.Type("id:private-ports", "8000 - 8099")
		choose(ui, "id:private-protocol", "id:protocol-tcp")
		scrollPress(ui, "id:private-add")
		ui.WaitFor("id:private-address >> nth=1", wait)
		ui.Type("id:private-address >> nth=1", "https://Wiki.internal/")
		within(t, ui, width, "private-remove >> nth=0", "private-protocol >> nth=1", "private-ports >> nth=1")
		if got := ui.Find("id:private-address >> nth=1").Props.Label; got != "Address 2" {
			t.Errorf("the second address is called %q", got)
		}
		ui.Press("id:form-save")
		ui.WaitFor("id:app-page", wait)
		id := app(t, s, "Internal").ID
		if got := saved(t, s, id, "destinations"); got != `[{"cidr":"10.0.0.0/24","l4_protocol":"tcp","port_range":"8000-8099","type":"private"},{"hostname":"wiki.internal","type":"private"}]` {
			t.Fatalf("saved %s", got)
		}
		ui.WaitFor("text:Private destination (TCP)", wait)
	}
}

// TestSamePrivate refuses the same place twice, but takes another port of it.
func TestSamePrivate(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("text:Admin")
	ui.WaitFor("id:own-policy >> nth=0", wait)
	ui.Press("id:edit")
	ui.WaitFor("id:private-add", wait)
	scrollPress(ui, "id:private-add")
	ui.WaitFor("id:private-address >> nth=1", wait)
	ui.Type("id:private-address >> nth=1", "10.20.0.0/24")
	ui.Type("id:private-ports >> nth=1", "5432")
	choose(ui, "id:private-protocol >> nth=1", "id:protocol-tcp")
	if ui.Enabled("id:form-save") {
		t.Fatal("the same destination can be saved twice")
	}
	ui.Clear("id:private-ports >> nth=1")
	ui.Type("id:private-ports >> nth=1", "5433")
	ui.WaitUntil(wait, func() bool { return ui.Enabled("id:form-save") })
	ui.Press("id:private-remove >> nth=0")
	ui.WaitUntil(wait, func() bool { return len(ui.Query("id:private")) == 1 })
	ui.Press("id:form-save")
	ui.WaitForGone("id:app-form", wait)
	if got := app(t, s, "Admin").Destinations; len(got) != 2 || got[1].Ports != "5433" || got[0].Type != access.Public {
		t.Fatalf("saved %+v", got)
	}
}

// ownPolicy opens the first policy of Admin, which belongs to it.
func ownPolicy(t *testing.T, s *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	ui := start(t, s, width, core.Environment{})
	ui.WaitFor("text:Admin", wait)
	ui.Press("text:Admin")
	ui.WaitUntil(wait, func() bool { return ui.Exists("id:own-policy") && ui.Exists("role:button >> text:Admins") })
	ui.ScrollIntoView("id:app-policy >> nth=0")
	ui.Press("id:app-policy >> nth=0")
	ui.WaitFor("id:policy-form", wait)
	return ui
}

func TestEditOwnPolicy(t *testing.T) {
	s := cftest.Demo()
	ui := ownPolicy(t, s, 940)
	ui.Type("id:include-values", "ana@example.net,")
	if ui.Enabled("id:policy-reuse") {
		t.Fatal("a policy with changes can be made reusable, which would lose them")
	}
	ui.Press("id:form-save")
	ui.WaitForGone("id:policy-form", wait)
	ui.WaitFor("text:/ana@example.net/", wait)
	if own := app(t, s, "Admin").Policies; len(own) != 2 || len(own[0].Include) != 3 || own[0].Precedence != 1 {
		t.Fatalf("saved %+v", own)
	}

	ui.Press("id:edit")
	ui.WaitFor("id:own-policies", wait)
	if ui.Exists("id:attached-remove") || ui.Exists("id:attach") {
		t.Fatal("the application's own policies can be mixed with others")
	}
	ui.Press("id:attached-down >> nth=0")
	ui.Press("id:form-save")
	ui.WaitForGone("id:app-form", wait)
	if own := app(t, s, "Admin").Policies; len(own) != 2 || own[0].Name != "Auditors" || len(own[1].Include) != 3 {
		t.Fatalf("saved %+v", own)
	}
}

func TestReuseOwnPolicy(t *testing.T) {
	for _, width := range []core.Points{940, 360} {
		s := cftest.Demo()
		ui := ownPolicy(t, s, width)
		within(t, ui, width, "policy-reuse")
		ui.Press("id:policy-reuse")
		ui.WaitFor("id:confirm-action", wait)
		ui.Press("id:confirm-action")
		ui.WaitForGone("id:policy-form", wait)
		ui.WaitUntil(wait, func() bool { return len(ui.Query("id:own-policy")) == 1 })
		if p := policy(t, s, "Admins"); p.Apps != 1 {
			t.Fatalf("the policy is %+v", p)
		}
	}
}

func TestDeleteOwnPolicy(t *testing.T) {
	s := cftest.Demo()
	ui := ownPolicy(t, s, 940)
	ui.Press("id:form-delete")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	ui.WaitForGone("id:policy-form", wait)
	ui.WaitForGone("id:policies >> text:Admins", wait)
	if own := app(t, s, "Admin").Policies; len(own) != 1 || own[0].Name != "Auditors" {
		t.Fatalf("left %+v", own)
	}
}

// TestRefusedOwnPolicy says what Cloudflare said and keeps the page.
func TestRefusedOwnPolicy(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PUT /accounts/{account}/access/apps/{app}/policies/{id}/make_reusable", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	ui := ownPolicy(t, s, 940)
	ui.Press("id:policy-reuse")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	ui.WaitFor("id:confirm-error", wait)
	ui.Press("id:confirm-cancel")
	ui.WaitForGone("id:confirm-action", wait)
	if !ui.Exists("id:policy-form") {
		t.Fatal("the policy's page is gone")
	}
}

// TestLookTypes saves the forms and pages of the types of applications.
func TestLookTypes(t *testing.T) {
	for _, c := range []struct {
		prefix string
		width  core.Points
		env    core.Environment
	}{{"", 940, core.Environment{}}, {"phone-", 360, core.Environment{}}, {"zh-", 940, core.Environment{Locale: "zh-Hans"}}} {
		ui := start(t, cftest.Demo(), c.width, c.env)
		shot := func(name string) {
			ui.Advance(time.Second)
			ui.Screenshot(c.prefix + name)
		}
		leave := func(page string) {
			ui.Key("Escape")
			ui.WaitForGone("id:"+page, wait)
		}
		ui.WaitFor("text:Outline", wait)
		for _, name := range []string{"Outline", "Notion", "Runbooks", "Admin"} {
			ui.Press("text:" + name)
			ui.WaitFor("id:app-page", wait)
			if name == "Outline" {
				ui.WaitFor("id:saas-config", wait)
			}
			if name == "Admin" {
				ui.WaitFor("id:own-policy >> nth=0", wait)
			}
			shot("app-" + strings.ToLower(name))
			ui.Press("id:edit")
			ui.WaitFor("id:app-form", wait)
			if name == "Admin" {
				ui.WaitFor("id:own-policies", wait)
			}
			shot("form-" + strings.ToLower(name))
			leave("app-form")
			if name != "Admin" {
				leave("app-page")
			}
		}
		ui.ScrollIntoView("id:app-policy >> nth=0")
		ui.Press("id:app-policy >> nth=0")
		ui.WaitFor("id:policy-form", wait)
		shot("own-policy")
	}
}
