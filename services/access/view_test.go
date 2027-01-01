package access_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// asked reports whether the API got a request that starts with method and path and ends with end.
func asked(s *cftest.Server, method, end string) bool {
	return slices.ContainsFunc(s.Requests(), func(r string) bool {
		return strings.HasPrefix(r, method+" ") && strings.HasSuffix(r, end)
	})
}

// choose picks an option of a menu or a Select.
func choose(app *nsgotest.App, trigger, option string) {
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

func text(app *nsgotest.App, selector, want string) {
	app.WaitUntil(wait, func() bool { return app.Exists(selector) && strings.Contains(app.Find(selector).Text, want) })
}

func TestAddApp(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:add")
	ui.WaitFor("id:app-form", wait)
	ui.WaitFor("id:nobody", wait)
	ui.Type("id:app-name", "Wiki")
	if ui.Enabled("id:form-save") {
		t.Fatal("an application without a hostname can be saved")
	}
	ui.Type("id:app-hosts", "https://Wiki。example.com/Docs/,wiki.example.com:8443,")
	text(ui, "id:bad-host", "wiki.example.com:8443")
	if ui.Enabled("id:form-save") {
		t.Fatal("an application with a port can be saved")
	}
	ui.Press("label:Remove wiki.example.com:8443")
	ui.WaitForGone("id:bad-host", wait)
	choose(ui, "id:app-session", "text:12 hours")
	ui.Press("id:method-all")
	ui.WaitFor("text:GitHub", wait)
	if ui.Enabled("id:form-save") {
		t.Fatal("an application without a login method can be saved")
	}
	ui.Press("text:GitHub")
	ui.WaitFor("id:app-redirect", wait)
	ui.Press("id:app-redirect")
	ui.Press("id:app-launcher")
	choose(ui, "id:attach", "text:Health checks")
	choose(ui, "id:attach", "text:Engineering")
	ui.WaitUntil(wait, func() bool { return len(ui.Query("id:attached")) == 2 })
	ui.Press("id:attached-up >> nth=1")
	ui.Press("id:form-save")
	ui.WaitFor("id:app-page", wait)
	ui.WaitForGone("id:app-form", wait)

	made := app(t, s, "Wiki")
	if made.Address() != "wiki.example.com/Docs" || made.Session != "12h" || len(made.LoginMethods) != 1 || !made.AutoRedirect || made.Launcher || len(made.Policies) != 2 || made.Policies[0].Name != "Engineering" {
		t.Fatalf("saved %+v", made)
	}
	ui.Key("Escape")
	ui.WaitFor("text:Wiki", wait)
}

// TestEditApp saves what the form changed and nothing else, and refuses to save over a change made elsewhere.
func TestEditApp(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	was := app(t, s, "Admin")
	ui.Press("text:Admin")
	ui.WaitFor("id:own-policy >> nth=0", wait)
	ui.Press("id:edit")
	ui.WaitFor("id:own-policies", wait)
	if got := ui.Find("id:private-address").Text; got != "10.20.0.0/24" {
		t.Fatalf("the private destination is %q", got)
	}
	if ui.Exists("id:attach") {
		t.Fatal("a policy can be added beside the application's own")
	}
	ui.Clear("id:app-name")
	ui.Type("id:app-name", "Admin area")
	ui.Press("id:form-save")
	ui.WaitForGone("id:app-form", wait)
	ui.WaitFor("id:app-page >> text:Admin area", wait)
	now := app(t, s, "Admin area")
	if now.ID != was.ID || len(now.Destinations) != 2 || len(now.Policies) != 2 || now.Policies[0].Name != "Admins" || now.Session != "30m" {
		t.Fatalf("saved %+v", now)
	}

	ui.Press("id:edit")
	ui.WaitFor("id:app-form", wait)
	ui.Clear("id:app-name")
	ui.Type("id:app-name", "Admin 2")
	if _, err := client(s).UpdateApp(t.Context(), cftest.AccountID, was.ID, func(a *access.App) error { a.Name = "Admin 3"; return nil }); err != nil {
		t.Fatal(err)
	}
	ui.Press("id:form-save")
	text(ui, "id:form-error", "changed elsewhere")
	if got := app(t, s, "Admin 3"); got.ID != was.ID {
		t.Fatal("the change made elsewhere is gone")
	}

	// Leaving asks before it loses the text.
	ui.Press("label:Back")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-cancel")
	ui.WaitForGone("id:confirm-action", wait)
	ui.WaitFor("id:app-form", wait)
	ui.Press("label:Back")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	ui.WaitForGone("id:app-form", wait)
}

func TestRefusedApp(t *testing.T) {
	ui := desktop(t, cftest.Demo())
	ui.Press("id:add")
	ui.WaitFor("id:app-form", wait)
	ui.Type("id:app-name", "Copy")
	ui.Type("id:app-hosts", "grafana.example.com,")
	ui.Press("id:form-save")
	text(ui, "id:form-error", "application_already_exists")
}

func TestDeleteApp(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("text:Staging")
	ui.WaitFor("id:nobody", wait)
	choose(ui, "id:more", "id:delete")
	ui.WaitFor("id:confirm-name", wait)
	if ui.Enabled("id:confirm-action") {
		t.Fatal("deleting does not wait for the name")
	}
	ui.Type("id:confirm-name", "Staging")
	ui.Press("id:confirm-action")
	ui.WaitForGone("id:app-page", wait)
	ui.WaitForGone("text:Staging", wait)
	if !ui.Exists("text:Grafana") {
		t.Fatal("the list is gone")
	}
}

func TestRevoke(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("text:Grafana")
	ui.WaitFor("id:app-page", wait)
	choose(ui, "id:more", "id:revoke")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	ui.WaitFor("text:Sessions revoked", wait)
	if !asked(s, http.MethodPost, "/revoke_tokens") {
		t.Fatalf("asked %v", s.Requests())
	}
}

// TestOtherApp shows a type the form does not know without offering to edit it.
func TestOtherApp(t *testing.T) {
	ui := desktop(t, cftest.Demo())
	ui.Press("text:Production SSH")
	ui.WaitFor("id:read-only", wait)
	text(ui, "id:kept", "prod-1, prod-2")
	ui.WaitFor("id:own-policy", wait)
	if ui.Exists("id:edit") || ui.Find("id:app-policy").Props.Role == core.RoleButton {
		t.Fatal("an infrastructure application can be edited")
	}
	ui.Press("id:open-dashboard")
	if want := "https://one.dash.cloudflare.com/" + cftest.AccountID + "/access/apps"; len(ui.OpenedURLs) != 1 || ui.OpenedURLs[0] != want {
		t.Fatalf("opened %v, want %s", ui.OpenedURLs, want)
	}
}

// TestDashboard leads to Zero Trust from every tab, to the page of what the tab lists where that is known.
func TestDashboard(t *testing.T) {
	ui := desktop(t, cftest.Demo())
	for _, c := range []struct{ tab, path string }{{"apps", "access/apps"}, {"methods", ""}, {"users", ""}, {"settings", ""}, {"groups", "access/rule-groups"}} {
		ui.Press("id:tab-" + c.tab)
		choose(ui, "id:menu", "id:dashboard")
		if got, want := ui.OpenedURLs[len(ui.OpenedURLs)-1], "https://one.dash.cloudflare.com/"+cftest.AccountID+"/"+c.path; got != want {
			t.Errorf("%s leads to %s, want %s", c.tab, got, want)
		}
	}
}

func TestAddPolicy(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:tab-policies")
	ui.WaitFor("text:Deploy pipeline", wait)
	ui.Press("id:add")
	ui.WaitFor("id:policy-form", wait)
	ui.Type("id:policy-name", "Partners")
	if ui.Enabled("id:form-save") {
		t.Fatal("a policy without a rule can be saved")
	}
	ui.Press("id:include-add")
	ui.WaitFor("id:include-values", wait)
	if ui.Enabled("id:form-save") {
		t.Fatal("a policy with an empty rule can be saved")
	}
	ui.Type("id:include-values", "Lee@Example.net,nobody,")
	text(ui, "id:bad-value", "nobody")
	if ui.Enabled("id:form-save") {
		t.Fatal("a policy with a bad address can be saved")
	}
	ui.Press("label:Remove nobody")
	ui.WaitForGone("id:bad-value", wait)
	ui.Press("id:include-add")
	choose(ui, "id:include-kind >> nth=1", "id:kind-group")
	choose(ui, "id:include-pick", "text:Contractors")
	text(ui, "id:picked", "Contractors")
	ui.Press("id:require-add")
	choose(ui, "id:require-kind", "id:kind-login_method")
	choose(ui, "id:require-pick", "text:One-time PIN")
	ui.Press("id:exclude-add")
	choose(ui, "id:exclude-kind", "id:kind-geo")
	ui.Type("id:exclude-values", "kp,ir,")
	choose(ui, "id:policy-session", "text:30 minutes")
	ui.Press("id:form-save")
	ui.WaitForGone("id:policy-form", wait)
	ui.WaitFor("text:Partners", wait)

	made := policy(t, s, "Partners")
	raw, _ := json.Marshal(made.Rules.Exclude)
	if len(made.Include) != 2 || made.Include[0].Value != "lee@example.net" || made.Include[1].Kind != access.InGroup || len(made.Require) != 1 || string(raw) != `[{"geo":{"country_code":"KP"}},{"geo":{"country_code":"IR"}}]` || made.Session != "30m" || made.Action != access.Allow {
		t.Fatalf("saved %+v, %s", made, raw)
	}
}

// TestEditPolicy keeps the rules and settings the form does not know.
func TestEditPolicy(t *testing.T) {
	s := cftest.Demo()
	id := policy(t, s, "Contractors, approved").ID
	ui := desktop(t, s)
	open(ui, "policies", "Contractors, approved", "policy-form")
	text(ui, "id:other-rule", "mfa")
	text(ui, "id:require-rule >> id:picked", "Disk encryption")
	text(ui, "id:kept", "ops@example.com")
	ui.WaitFor("id:used-by", wait)
	ui.Type("id:include-values", "cleo@example.net,")
	choose(ui, "id:policy-action", "text:Block")
	ui.WaitForGone("id:policy-session", wait)
	ui.Press("id:form-save")
	ui.WaitForGone("id:policy-form", wait)
	raw, _ := json.Marshal(kept(t, s, "policies/"+id))
	for _, want := range []string{`"cleo@example.net"`, `"ana@example.net"`, `"device_posture":{"integration_uid":"8f1c2a4e-6b1d-4b3f-9f0e-2f5f0c6f7a10"}`, `"country_code":"DE"`, `"auth_method":{"auth_method":"mfa"}`, `"approval_required":true`, `"decision":"deny"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("no %s in %s", want, raw)
		}
	}
}

func TestDeletePolicy(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	open(ui, "policies", "Deploy pipeline", "policy-form")
	ui.Press("id:form-delete")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	text(ui, "id:confirm-error", "policy is being used")
	ui.Press("id:confirm-cancel")
	ui.WaitForGone("id:confirm-action", wait)
	ui.Key("Escape")
	ui.WaitForGone("id:policy-form", wait)
	ui.Press("text:Sanctioned countries")
	ui.WaitFor("id:policy-form", wait)
	ui.Press("id:form-delete")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	ui.WaitForGone("id:policy-form", wait)
	ui.WaitForGone("text:Sanctioned countries", wait)
}

// TestPolicyOfApp edits a policy from the page of an application that uses it, which then shows it changed.
func TestPolicyOfApp(t *testing.T) {
	ui := desktop(t, cftest.Demo())
	ui.Press("text:Grafana")
	// It can be pressed once it is known to be one of the account's, and says what it does before anyone opens it.
	ui.WaitUntil(wait, func() bool {
		return strings.HasPrefix(ui.Find("id:app-policy >> nth=0").Props.Label, "1 Health checks, Bypass, Include ")
	})
	ui.Press("id:app-policy >> nth=0")
	ui.WaitFor("id:policy-form", wait)
	ui.Type("id:include-values", "192.0.2.11,")
	ui.Press("id:form-save")
	ui.WaitForGone("id:policy-form", wait)
	ui.WaitFor("text:192.0.2.10/32, 192.0.2.11", wait)
}

func TestEditGroup(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	open(ui, "groups", "Office network", "group-form")
	ui.Type("id:include-values", "198.51.100.0/33,")
	text(ui, "id:bad-value", "198.51.100.0/33")
	ui.Press("label:Remove 198.51.100.0/33")
	ui.Type("id:include-values", "198.51.100.0/24,")
	ui.Press("id:exclude-add")
	choose(ui, "id:exclude-kind", "id:kind-group")
	ui.Press("id:exclude-pick")
	ui.WaitFor("role:option >> text:Contractors", wait)
	if n := len(ui.Query("role:option >> text:Office network")); n != 0 {
		t.Fatalf("the group can hold itself, %d", n)
	}
	ui.Press("role:option >> text:Contractors")
	ui.WaitFor("id:picked", wait)
	ui.Press("id:form-save")
	ui.WaitForGone("id:group-form", wait)
	list, err := client(s).Groups(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	office := list[slices.IndexFunc(list, func(g access.Group) bool { return g.Name == "Office network" })]
	if len(office.Include) != 3 || len(office.Exclude) != 1 {
		t.Fatalf("saved %+v", office)
	}

	ui.Press("id:add")
	ui.WaitFor("id:group-form", wait)
	ui.Type("id:group-name", "Everybody")
	ui.Press("id:include-add")
	choose(ui, "id:include-kind", "id:kind-everyone")
	ui.Press("id:form-save")
	ui.WaitForGone("id:group-form", wait)
	ui.WaitFor("text:Everybody", wait)
	ui.Press("text:Everybody")
	ui.WaitFor("id:group-form", wait)
	ui.Press("id:form-delete")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	ui.WaitForGone("text:Everybody", wait)
}

// TestCreateToken shows the secret once, and keeps it until the user is done with it.
func TestCreateToken(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:tab-tokens")
	ui.WaitFor("text:ci-deploy", wait)
	ui.Press("id:add")
	ui.WaitFor("id:token-form", wait)
	ui.Type("id:token-name", "billing")
	choose(ui, "id:token-lifetime", "id:token-lifetime-5")
	ui.Press("id:token-form-submit")
	ui.WaitFor("id:client-secret", wait)
	secret := ui.Find("id:client-secret").Text
	ui.Key("Escape")
	ui.Press("id:copy-client-secret")
	if ui.Clipboard != secret || len(secret) < 32 || !ui.ClipboardSensitive {
		t.Fatalf("copied %d characters, sensitive %v", len(ui.Clipboard), ui.ClipboardSensitive)
	}
	ui.Press("id:copy-client-id")
	made := token(t, s, "billing")
	if ui.Clipboard != made.ClientID || made.Duration != access.Forever {
		t.Fatalf("copied %q of %+v", ui.Clipboard, made)
	}
	ui.Press("id:secret-done")
	ui.WaitForGone("id:secret-dialog", wait)
	ui.WaitFor("text:billing", wait)
	if slices.ContainsFunc(ui.Texts(), func(text string) bool { return strings.Contains(text, secret) }) {
		t.Fatal("the secret is still there")
	}
}

func TestToken(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	open(ui, "tokens", "legacy-sync", "token-page")
	ui.WaitFor("text:Expired", wait)
	ui.Press("id:renew")
	ui.WaitForGone("text:Expired", wait)

	// Rotating leaves the old secret for a while when asked to.
	choose(ui, "id:more", "id:rotate")
	ui.WaitFor("id:rotate-form", wait)
	choose(ui, "id:rotate-keep", "text:After 1 day")
	ui.Press("id:rotate-form-submit")
	ui.WaitFor("id:client-secret", wait)
	ui.Press("id:secret-done")
	ui.WaitForGone("id:secret-dialog", wait)

	choose(ui, "id:more", "id:disable")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	ui.WaitFor("id:enable", wait)
	if !token(t, s, "legacy-sync").Disabled {
		t.Fatal("the token still works")
	}
	ui.Press("id:enable")
	ui.WaitFor("id:renew", wait)

	choose(ui, "id:more", "id:delete")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	ui.WaitForGone("id:token-page", wait)
	ui.WaitForGone("text:legacy-sync", wait)

	ui.Press("text:ci-deploy")
	ui.WaitFor("id:token-users", wait)
	choose(ui, "id:more", "id:delete")
	ui.WaitFor("id:confirm-action", wait)
	ui.Press("id:confirm-action")
	text(ui, "id:confirm-error", "still uses this token")
}

// TestLeakedToken goes from a leaked secret to a token that works.
func TestLeakedToken(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	open(ui, "tokens", "notebook", "token-page")
	ui.WaitFor("id:leaked", wait)
	ui.Press("id:rotate-now")
	ui.WaitFor("id:rotate-form", wait)
	if ui.Exists("id:rotate-keep") {
		t.Fatal("a leaked secret can be kept")
	}
	ui.Press("id:rotate-form-submit")
	ui.WaitFor("id:client-secret", wait)
	ui.Press("id:secret-done")
	ui.WaitFor("id:enable", wait)
	ui.WaitForGone("id:secret-dialog", wait)
	ui.Press("id:enable")
	ui.WaitFor("id:renew", wait)
	if now := token(t, s, "notebook"); now.Disabled || !now.Leaked.IsZero() {
		t.Fatalf("the token is %+v", now)
	}
}

func TestLoginLog(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:tab-logins")
	appear(ui, "text:maya@example.com")
	loaded := func(n string) bool {
		return slices.ContainsFunc(s.Requests(), func(r string) bool {
			return strings.Contains(r, "access_requests") && strings.Contains(r, "page="+n+"&")
		})
	}
	for _, page := range []string{"2", "3"} {
		ui.Scroll("id:login", 4000)
		ui.WaitUntil(wait, func() bool { return loaded(page) })
		ui.Settle()
	}
	ui.Scroll("id:login", 4000)
	ui.Settle()
	if loaded("4") {
		t.Fatal("130 logins were asked for in four pages")
	}
	// The oldest is there.
	list, err := client(s).Logins(t.Context(), cftest.AccountID, access.LoginQuery{Page: 3})
	if err != nil || len(list) != 30 {
		t.Fatalf("%d logins, %v", len(list), err)
	}
	ui.WaitFor("id:login-"+list[29].Key(), wait)

	ui.Type("id:search", "stranger")
	ui.WaitUntil(wait, func() bool {
		return len(ui.Query("text:stranger@example.org")) > 0 && len(ui.Query("text:maya@example.com")) == 0
	})
	ui.Press("text:stranger@example.org >> nth=0")
	ui.WaitFor("id:login-info", wait)
	ui.Press("id:login-info-close")
	ui.WaitForGone("id:login-info", wait)
	ui.Clear("id:search")
	ui.Type("id:search", "nobody-here")
	ui.WaitFor("id:no-match", wait)
}

// TestDuo names a login method that has no name of its own by what it is.
func TestDuo(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/access/identity_providers", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []any{map[string]any{"id": "6a1c5b0e-0d6f-4c3a-9a53-7f1f2b9f7d11", "name": "", "type": "duo", "config": map[string]any{}}})
	})
	ui := desktop(t, s)
	ui.Press("id:add")
	ui.WaitFor("id:method-all", wait)
	ui.Press("id:method-all")
	ui.WaitFor("id:method >> text:Duo", wait)
}

// TestNotEnabled is an account that never set Zero Trust up.
func TestNotEnabledPage(t *testing.T) {
	s := cftest.Demo()
	notEnabled(s)
	ui := start(t, s, 390, core.Environment{})
	ui.WaitFor("id:not-enabled", wait)
	if ui.Exists("id:add") || ui.Exists("id:tabs") {
		t.Fatal("there is something to add where nothing can be")
	}
	ui.Press("id:open-dashboard")
	if len(ui.OpenedURLs) != 1 || ui.OpenedURLs[0] != "https://one.dash.cloudflare.com/"+cftest.AccountID+"/" {
		t.Fatalf("opened %v", ui.OpenedURLs)
	}
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	refuse := true
	s.Handle("GET /accounts/{account}/access/logs/access_requests", func(*cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result([]any{})
	})
	ui := desktop(t, s)
	ui.Press("id:tab-logins")
	ui.WaitFor("id:retry", wait)
	refuse = false
	ui.Press("id:retry")
	ui.WaitFor("id:no-logins", wait)
}

// TestNarrow keeps every page inside the narrowest phone.
func TestNarrow(t *testing.T) {
	ui := start(t, cftest.Demo(), 360, core.Environment{})
	ui.WaitFor("text:Grafana", wait)
	open(ui, "policies", "Contractors, approved", "policy-form")
	for _, id := range []string{"include-values", "require-kind >> nth=0", "form-save", "policy-session"} {
		if b := ui.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > 360 {
			t.Errorf("%s is at %v", id, b)
		}
	}
}

// TestAddHost adds a hostname and leaves the others as Cloudflare has them, with their public paths.
func TestAddHost(t *testing.T) {
	s := cftest.Demo()
	id := app(t, s, "Staging").ID
	if err := s.Session().JSON(t.Context(), http.MethodPut, "accounts/"+cftest.AccountID+"/access/apps/"+id, nil, map[string]any{"name": "Staging", "type": "self_hosted", "domain": "example.com/Docs/",
		"destinations": []any{map[string]any{"type": "public", "uri": "example.com/Docs/", "overrides": []any{map[string]any{"path_pattern": "/Docs/open", "behavior": "public"}}}}}, nil); err != nil {
		t.Fatal(err)
	}
	ui := desktop(t, s)
	ui.Press("text:Staging")
	ui.WaitFor("id:app-page", wait)
	ui.Press("id:edit")
	ui.WaitFor("id:app-form", wait)
	ui.Type("id:app-hosts", "new.example.com,")
	ui.Press("id:form-save")
	ui.WaitForGone("id:app-form", wait)
	raw, _ := json.Marshal(kept(t, s, "apps/"+id))
	if !strings.Contains(string(raw), `{"overrides":[{"behavior":"public","path_pattern":"/Docs/open"}],"type":"public","uri":"example.com/Docs/"}`) || !strings.Contains(string(raw), `"uri":"new.example.com"`) || !strings.Contains(string(raw), `"domain":"example.com/Docs/"`) {
		t.Fatalf("saved %s", raw)
	}
}

// TestAddValue adds an address to a rule and leaves the others as they were written.
func TestAddValue(t *testing.T) {
	s := cftest.Demo()
	made, err := client(s).CreatePolicy(t.Context(), cftest.AccountID, access.Policy{Name: "Mixed", Action: access.Allow, Rules: access.Rules{Include: []access.Rule{access.NewRule(access.Email, "Ana@Example.net")}}})
	if err != nil {
		t.Fatal(err)
	}
	ui := desktop(t, s)
	open(ui, "policies", "Mixed", "policy-form")
	ui.Type("id:include-values", "ben@example.org,")
	ui.Press("id:form-save")
	ui.WaitForGone("id:policy-form", wait)
	raw, _ := json.Marshal(kept(t, s, "policies/"+made.ID)["include"])
	if string(raw) != `[{"email":{"email":"Ana@Example.net"}},{"email":{"email":"ben@example.org"}}]` {
		t.Fatalf("saved %s", raw)
	}
}

// TestWorkers names a destination that has no address of its own.
func TestWorkers(t *testing.T) {
	ui := start(t, cftest.Demo(), 940, core.Environment{Locale: "zh-Hans"})
	ui.WaitFor("text:Deploy hooks", wait)
	ui.Press("text:Deploy hooks")
	ui.WaitFor("id:destinations >> text:所有 Worker 的预览", wait)
	ui.Press("id:edit")
	text(ui, "id:other-destinations", "所有 Worker 的预览")
}

// TestNewPolicyElsewhere refreshes an application's page after somebody else gave it a new reusable policy.
func TestNewPolicyElsewhere(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("text:Staging")
	ui.WaitFor("id:nobody", wait)
	c, ctx := client(s), t.Context()
	made, err := c.CreatePolicy(ctx, cftest.AccountID, access.Policy{Name: "Fresh", Action: access.Allow, Rules: access.Rules{Include: []access.Rule{access.NewRule(access.Everyone, "")}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.UpdateApp(ctx, cftest.AccountID, app(t, s, "Staging").ID, func(a *access.App) error { a.Policies = []access.Policy{made}; return nil }); err != nil {
		t.Fatal(err)
	}
	ui.WaitUntil(wait, func() bool { return ui.Enabled("id:app-page >> id:refresh") })
	ui.Press("id:app-page >> id:refresh")
	ui.WaitUntil(wait, func() bool {
		return ui.Exists("id:app-policy") && strings.HasPrefix(ui.Find("id:app-policy").Props.Label, "1 Fresh, Allow")
	})
	// The list that tells it from the application's own may answer after the application.
	ui.WaitForGone("id:own-policy", wait)
}

// TestLeaveWhileSaving answers the question about leaving after the save it was asked during has closed the form.
func TestLeaveWhileSaving(t *testing.T) {
	s := cftest.Demo()
	id := app(t, s, "Staging").ID
	reached, answer := make(chan struct{}), make(chan struct{})
	s.Handle("PUT /accounts/{account}/access/apps/{id}", func(r *cftest.Request) cftest.Response {
		close(reached)
		<-answer
		var in map[string]any
		r.Decode(&in)
		in["id"] = id
		return cftest.Result(in)
	})
	ui := desktop(t, s)
	ui.Press("text:Staging")
	ui.WaitFor("id:app-page", wait)
	ui.Press("id:edit")
	ui.WaitFor("id:app-form", wait)
	ui.Type("id:app-name", " 2")
	ui.Press("id:form-save")
	<-reached
	ui.Press("label:Back")
	ui.WaitFor("id:confirm-action", wait)
	close(answer)
	ui.WaitForGone("id:app-form", wait)
	ui.Press("id:confirm-action")
	ui.WaitForGone("id:confirm-action", wait)
	ui.Settle()
	if !ui.Exists("id:app-page") {
		t.Fatal("the application's page went with the form")
	}
}

// lagging holds the answer to the first request for path until release is closed.
type lagging struct {
	http.RoundTripper
	path    string
	release chan struct{}
	held    atomic.Bool
}

func (l *lagging) RoundTrip(r *http.Request) (*http.Response, error) {
	answer, err := l.RoundTripper.RoundTrip(r)
	if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, l.path) && l.held.CompareAndSwap(false, true) {
		<-l.release
	}
	return answer, err
}

// TestLateAnswer saves an application while its page still loads, whose answer from before the save must not show.
func TestLateAnswer(t *testing.T) {
	s := cftest.Demo()
	l := &lagging{RoundTripper: s, path: "/access/apps/" + app(t, s, "Staging").ID, release: make(chan struct{})}
	slow := session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: l}})
	ui := nsgotest.Start(t, func(*core.Scope) core.Node { return access.View{Session: slow, AccountID: cftest.AccountID} }, nsgotest.Size(940, 760))
	ui.WaitFor("text:Staging", wait)
	ui.Press("text:Staging")
	ui.WaitFor("id:app-page", wait)
	ui.WaitUntil(wait, l.held.Load)
	ui.Press("id:edit")
	ui.WaitFor("id:app-form", wait)
	ui.Clear("id:app-name")
	ui.Type("id:app-name", "Preview")
	ui.Press("id:form-save")
	ui.WaitForGone("id:app-form", wait)
	ui.WaitFor("id:app-page >> text:Preview", wait)
	close(l.release)
	ui.WaitUntil(wait, func() bool { return ui.Enabled("id:app-page >> id:refresh") })
	if !ui.Exists("id:app-page >> text:Preview") {
		t.Fatal("the page shows the application as it was before the save")
	}
}

// TestTypedValue saves what was typed in a rule or as an address and never entered: left out, somebody the form shows as excluded would come in.
func TestTypedValue(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:tab-policies")
	ui.WaitFor("text:Deploy pipeline", wait)
	ui.Press("id:add")
	ui.WaitFor("id:policy-form", wait)
	ui.Press("id:include-add")
	choose(ui, "id:include-kind", "id:kind-everyone")
	ui.Press("id:exclude-add")
	ui.Type("id:policy-name", "Partners")
	ui.Type("id:exclude-values", "Lee@Example.net")
	ui.WaitUntil(wait, func() bool { return ui.Enabled("id:form-save") })
	ui.Press("id:form-save")
	ui.WaitForGone("id:policy-form", wait)
	if made := policy(t, s, "Partners"); len(made.Exclude) != 1 || made.Exclude[0].Value != "lee@example.net" {
		t.Fatalf("saved %+v", made.Rules)
	}

	ui.Press("id:tab-apps")
	ui.WaitFor("text:Grafana", wait)
	ui.Press("text:Grafana")
	ui.WaitFor("id:edit", wait)
	ui.Press("id:edit")
	ui.WaitFor("id:app-form", wait)
	ui.Type("id:app-hosts", "not a host")
	if ui.Enabled("id:form-save") {
		t.Fatal("an address that is none can be saved")
	}
	ui.Clear("id:app-hosts")
	ui.Type("id:app-hosts", "stats.example.com")
	ui.Press("id:form-save")
	ui.WaitForGone("id:app-form", wait)
	ui.WaitFor("text:stats.example.com", wait)
}
