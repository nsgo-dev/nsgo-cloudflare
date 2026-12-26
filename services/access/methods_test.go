package access_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func method(t *testing.T, s *cftest.Server, name string) access.LoginMethod {
	t.Helper()
	list, err := client(s).LoginMethods(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(m access.LoginMethod) bool { return m.Name == name })
	if i < 0 {
		t.Fatalf("no login method %q", name)
	}
	return list[i]
}

// inside reports what of ids stands past the edges of a window as wide as width.
func inside(t *testing.T, ui *nsgotest.App, width core.Points, ids ...string) {
	t.Helper()
	for _, id := range ids {
		if b := ui.Find("id:" + id).Bounds(); b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
			t.Errorf("%s is at %v", id, b)
		}
	}
}

func TestLoginMethods(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	made, err := c.CreateLoginMethod(ctx, cftest.AccountID, access.LoginMethod{Name: "Staff", Type: access.OpenID, ClientID: "staff", AuthURL: "https://id.example.com/authorize", TokenURL: "https://id.example.com/token", KeysURL: "https://id.example.com/keys", Scopes: []string{"openid"}}, "hush")
	if err != nil || made.ID == "" || made.ClientID != "staff" || made.TokenURL != "https://id.example.com/token" || !made.Editable() {
		t.Fatalf("CreateLoginMethod = %+v, %v", made, err)
	}
	if _, err := c.CreateLoginMethod(ctx, cftest.AccountID, access.LoginMethod{Name: "Code", Type: access.GitHub, ClientID: "code"}, ""); err == nil {
		t.Fatal("a provider without a secret is taken")
	}
	pin, err := c.CreateLoginMethod(ctx, cftest.AccountID, access.LoginMethod{Name: "By email", Type: access.OneTimePIN}, "")
	if err != nil || pin.ClientID != "" {
		t.Fatalf("CreateLoginMethod = %+v, %v", pin, err)
	}
	move := func(m *access.LoginMethod) error { m.TokenURL = "https://login.example.com/token"; return nil }
	if _, err := c.UpdateLoginMethod(ctx, cftest.AccountID, made.ID, "", move); err == nil {
		t.Fatal("the kept secret goes to another server")
	}
	if moved, err := c.UpdateLoginMethod(ctx, cftest.AccountID, made.ID, "hush again", move); err != nil || moved.TokenURL != "https://login.example.com/token" {
		t.Fatalf("UpdateLoginMethod = %+v, %v", moved, err)
	}
	for range 2 {
		if err := c.DeleteLoginMethod(ctx, cftest.AccountID, made.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.LoginMethod(ctx, cftest.AccountID, made.ID); session.KindOf(err) != session.KindNotFound {
		t.Fatalf("a deleted login method answers %v", err)
	}
	if _, err := c.UpdateLoginMethod(ctx, cftest.AccountID, method(t, s, "Acme Google").ID, "", move); err == nil {
		t.Fatal("a Google Workspace is edited")
	}
	if o, err := c.Organization(ctx, cftest.AccountID); err != nil || o.Callback() != "https://acme.cloudflareaccess.com/cdn-cgi/access/callback" {
		t.Fatalf("Organization = %+v, %v", o, err)
	}
}

// TestLoginMethodKeepsSettings changes a name and sends everything else back as it was, but for the secrets, whose masks would replace them.
func TestLoginMethodKeepsSettings(t *testing.T) {
	s := cftest.Demo()
	id := method(t, s, "Partner SSO").ID
	before := kept(t, s, "identity_providers/"+id)
	rename := func(m *access.LoginMethod) error { m.Name = "Partners"; return nil }
	if _, err := client(s).UpdateLoginMethod(t.Context(), cftest.AccountID, id, "", rename); err != nil {
		t.Fatal(err)
	}
	after := kept(t, s, "identity_providers/"+id)
	was, is := before["config"].(map[string]any), after["config"].(map[string]any)
	delete(was, "email_claim_name") // It was null.
	if after["name"] != "Partners" || !reflect.DeepEqual(was, is) {
		t.Fatalf("%v was %v", after, before)
	}

	var sent map[string]any
	s.Handle("PUT /accounts/{account}/access/identity_providers/{id}", func(r *cftest.Request) cftest.Response {
		r.Decode(&sent)
		return cftest.Result(sent)
	})
	// The fake took the settings above; give it back what it had, with its secrets.
	s2 := cftest.Demo()
	s.Handle("GET /accounts/{account}/access/identity_providers/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Result(kept(t, s2, "identity_providers/"+method(t, s2, "Partner SSO").ID))
	})
	if _, err := client(s).UpdateLoginMethod(t.Context(), cftest.AccountID, id, "", rename); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(sent)
	for _, no := range []string{"client_secret", "demo-scim", "scim_base_url", "read_only", "null"} {
		if strings.Contains(string(raw), no) {
			t.Errorf("%s is in %s", no, raw)
		}
	}
	for _, want := range []string{`"prompt":"login"`, `"user_deprovision":true`, `"department"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("no %s in %s", want, raw)
		}
	}
}

// TestReadOnlySettings sends back nothing the API answers but does not take.
func TestReadOnlySettings(t *testing.T) {
	s := cftest.New()
	s.Handle("GET /accounts/{account}/access/identity_providers/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "p", "name": "", "type": "onetimepin", "config": map[string]any{"redirect_url": "https://acme.cloudflareaccess.com/cdn-cgi/access/callback"}, "saml_certificate_set": map[string]any{"id": "c"}, "saml_certificate_set_id": "c"})
	})
	sent := ""
	s.Handle("PUT /accounts/{account}/access/identity_providers/{id}", func(r *cftest.Request) cftest.Response {
		sent = string(r.Body)
		return cftest.Result(map[string]any{})
	})
	if _, err := client(s).UpdateLoginMethod(t.Context(), "a", "p", "", func(m *access.LoginMethod) error { m.Name = "Code"; return nil }); err != nil || sent != `{"config":{},"name":"Code","saml_certificate_set_id":"c","type":"onetimepin"}` {
		t.Fatalf("sent %s, %v", sent, err)
	}
}

// TestPublicClient moves a provider that knows Access by its ID alone, which has no secret to ask for.
func TestPublicClient(t *testing.T) {
	s := cftest.Demo()
	if err := s.Session().JSON(t.Context(), http.MethodPost, "accounts/"+cftest.AccountID+"/access/identity_providers", nil, map[string]any{"name": "Public", "type": "oidc", "config": map[string]any{"client_id": "spa", "public_client": true, "pkce_enabled": true, "auth_url": "https://id.example.com/authorize", "token_url": "https://id.example.com/token", "certs_url": "https://id.example.com/keys"}}, nil); err != nil {
		t.Fatal(err)
	}
	ui := desktop(t, s)
	open(ui, "methods", "Public", "method-form")
	if ui.Exists("id:method-secret") {
		t.Fatal("a client without a secret is asked for one")
	}
	ui.Clear("id:method-token-url")
	ui.Type("id:method-token-url", "https://login.example.com/token")
	ui.Press("id:form-save")
	ui.WaitForGone("id:method-form", wait)
	if now := method(t, s, "Public"); now.TokenURL != "https://login.example.com/token" || !now.PKCE {
		t.Fatalf("saved %+v", now)
	}
}

func TestSecretNeeded(t *testing.T) {
	of := func(address string) access.LoginMethod {
		return access.LoginMethod{Type: access.OpenID, TokenURL: address}
	}
	for next, want := range map[string]bool{"https://id.example.com/v2/token": false, "https://ID.example.com:443/token": false, "https://id.example.com:8443/token": true, "http://id.example.com/token": true, "https://example.com/token": true} {
		if access.SecretNeeded(of("https://id.example.com/token"), of(next)) != want {
			t.Errorf("moving to %s needs the secret: %v", next, !want)
		}
	}
}

func TestAddLoginMethod(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:tab-methods")
	ui.WaitFor("text:Partner SSO", wait)
	ui.Press("id:add")
	ui.WaitFor("id:method-form", wait)
	text(ui, "id:callback", "https://acme.cloudflareaccess.com/cdn-cgi/access/callback")
	ui.Press("id:method-type")
	ui.WaitFor("id:type-github", wait)
	if ui.Exists("id:type-onetimepin") {
		t.Fatal("a second one-time PIN is offered")
	}
	ui.Press("id:type-github")
	ui.WaitFor("id:finish-github", wait)
	ui.Type("id:method-client-id", " acme-access ")
	if ui.Enabled("id:form-save") {
		t.Fatal("a login method without a secret can be saved")
	}
	ui.Type("label:Client secret", "hush-hush")
	if slices.ContainsFunc(ui.Texts(), func(text string) bool { return strings.Contains(text, "hush-hush") }) {
		t.Fatal("the secret shows")
	}

	// Another provider asks for more.
	choose(ui, "id:method-type", "id:type-oidc")
	ui.WaitFor("id:method-token-url", wait)
	if ui.Enabled("id:form-save") {
		t.Fatal("a provider without addresses can be saved")
	}
	ui.Type("id:method-auth-url", "https://id.example.com/authorize")
	ui.Type("id:method-token-url", "id.example.com/token")
	ui.Type("id:method-keys-url", "https://id.example.com/keys")
	ui.WaitFor("text:Enter a whole address, with https://.", wait)
	if ui.Enabled("id:form-save") {
		t.Fatal("half an address can be saved")
	}
	ui.Clear("id:method-token-url")
	ui.Type("id:method-token-url", "https://id.example.com/token")
	ui.Press("id:method-pkce")
	ui.Type("id:method-claims", "groups")
	ui.Press("id:form-save")
	ui.WaitForGone("id:method-form", wait)
	// Nobody named it, so it is called what it is.
	ui.WaitFor("text:acme-access", wait)
	made := method(t, s, "OpenID Connect")
	if made.Type != access.OpenID || made.ClientID != "acme-access" || !made.PKCE || !slices.Equal(made.Claims, []string{"groups"}) || !slices.Contains(made.Scopes, "openid") {
		t.Fatalf("saved %+v", made)
	}
}

// TestEditLoginMethod keeps the secret until the server it goes to is another, and refuses to save over a change made elsewhere.
func TestEditLoginMethod(t *testing.T) {
	s := cftest.Demo()
	id := method(t, s, "Partner SSO").ID
	ui := desktop(t, s)
	open(ui, "methods", "Partner SSO", "method-form")
	text(ui, "id:kept", "prompt: login")
	if text := ui.Find("id:kept").Text; strings.Contains(text, "secret") || strings.Contains(text, "token_url") {
		t.Fatalf("the other settings are %s", text)
	}
	if got := ui.Find("id:method-secret").Text; got != "" {
		t.Fatalf("the secret field has %q", got)
	}
	ui.Type("id:method-name", " 2")
	ui.Press("id:form-save")
	ui.WaitForGone("id:method-form", wait)
	ui.WaitFor("text:Partner SSO 2", wait)

	ui.Press("text:Partner SSO 2")
	ui.WaitFor("id:method-form", wait)
	ui.Clear("id:method-token-url")
	ui.Type("id:method-token-url", "https://sso.example.net/token")
	if ui.Enabled("id:form-save") {
		t.Fatal("the kept secret can go to another server")
	}
	ui.Type("id:method-secret", "hush")
	if _, err := client(s).UpdateLoginMethod(t.Context(), cftest.AccountID, id, "", func(m *access.LoginMethod) error { m.ClientID = "other"; return nil }); err != nil {
		t.Fatal(err)
	}
	ui.Press("id:form-save")
	text(ui, "id:form-error", "changed elsewhere")
	if now := method(t, s, "Partner SSO 2"); now.ClientID != "other" || now.TokenURL != "https://id.example.net/oauth2/token" {
		t.Fatalf("saved %+v", now)
	}
}

func TestRefusedLoginMethod(t *testing.T) {
	s := cftest.Demo()
	s.Handle("PUT /accounts/{account}/access/identity_providers/{id}", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	ui := desktop(t, s)
	open(ui, "methods", "demo-github", "method-form")
	ui.Type("id:method-name", " 2")
	ui.Press("id:form-save")
	ui.WaitFor("id:form-error", wait)
	if !strings.HasSuffix(ui.Find("id:method-name").Text, " 2") {
		t.Fatal("what was typed is gone")
	}
}

// TestDeleteLoginMethod deletes a type the form does not know, after saying what names it.
func TestDeleteLoginMethod(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	open(ui, "methods", "Acme Google", "method-page")
	ui.WaitFor("id:read-only", wait)
	ui.Find("id:open-dashboard")
	text(ui, "id:kept", "apps_domain: example.com")
	ui.WaitFor("text:/Grafana.*Engineering/", wait)
	ui.Press("id:form-delete")
	ui.WaitFor("id:confirm-action", wait)
	ui.WaitFor("text:/still name it: .*Grafana/", wait)
	ui.Press("id:confirm-action")
	ui.WaitForGone("id:method-page", wait)
	ui.WaitForGone("text:Acme Google", wait)
	ui.WaitFor("text:Partner SSO", wait)
}

// TestOddLoginMethods opens a method of another account, and one Cloudflare says little of.
func TestOddLoginMethods(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/access/identity_providers", func(r *cftest.Request) cftest.Response {
		return cftest.Page(r, []any{map[string]any{"id": "a", "name": "Shared", "type": "oidc", "read_only": true, "config": map[string]any{"client_id": nil}}, map[string]any{"id": "b", "name": "Bare", "type": "oidc", "config": nil}, map[string]any{"id": "c", "name": nil, "type": nil}})
	})
	ui := desktop(t, s)
	open(ui, "methods", "Shared", "method-page")
	text(ui, "id:read-only", "another account")
	if ui.Exists("id:form-delete") || ui.Exists("id:open-dashboard") {
		t.Fatal("a method of another account can be deleted or edited elsewhere")
	}
	ui.Key("Escape")
	ui.WaitForGone("id:method-page", wait)
	ui.Press("text:Bare")
	ui.WaitFor("id:method-form", wait)
	if ui.Enabled("id:form-save") {
		t.Fatal("a provider without a client can be saved")
	}
}

func TestNarrowLoginMethod(t *testing.T) {
	ui := start(t, cftest.Demo(), 360, core.Environment{})
	ui.WaitFor("text:Grafana", wait)
	open(ui, "methods", "Partner SSO", "method-form")
	text(ui, "id:callback", "/cdn-cgi/access/callback")
	inside(t, ui, 360, "callback", "method-secret", "method-token-url", "method-claims", "form-save", "kept")
	for _, label := range []string{"Client secret", "Token URL", "Scopes", "Proof Key for Code Exchange (PKCE)", "Copy Redirect URL"} {
		if len(ui.Query("label:"+label)) == 0 {
			t.Errorf("nothing is called %s", label)
		}
	}
}
