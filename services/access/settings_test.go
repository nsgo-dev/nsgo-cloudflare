package access_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
)

// TestOrganization changes a colour and keeps the rest as Cloudflare has it.
func TestOrganization(t *testing.T) {
	s := cftest.Demo()
	c, ctx := client(s), t.Context()
	before := kept(t, s, "organizations")
	was, err := c.Organization(ctx, cftest.AccountID)
	if err != nil || was.Name != "Acme Labs" || was.Session != "24h" || was.LoginPage.Background != "#1f2937" || was.LoginPage.Header != "Sign in to Acme Labs" {
		t.Fatalf("Organization = %+v, %v", was, err)
	}
	now, err := c.UpdateOrganization(ctx, cftest.AccountID, func(o *access.Organization) error { o.LoginPage.Text = "#fff"; o.LoginPage.Footer = ""; return nil })
	if err != nil || now.LoginPage.Text != "#fff" || now.LoginPage.Footer != "" || now.LoginPage.Logo != was.LoginPage.Logo {
		t.Fatalf("UpdateOrganization = %+v, %v", now, err)
	}
	after := kept(t, s, "organizations")
	if design, _ := json.Marshal(after["login_design"]); !strings.Contains(string(design), `"footer_text":""`) {
		t.Errorf("the login page is %s", design)
	}
	for k, v := range before {
		if k != "login_design" && k != "updated_at" && v != nil && !reflect.DeepEqual(v, after[k]) {
			t.Errorf("%s was %v and is %v", k, v, after[k])
		}
	}
	if _, err := c.UpdateOrganization(ctx, cftest.AccountID, func(o *access.Organization) error { o.Session = "0s"; return nil }); err == nil {
		t.Fatal("a session of no time is taken")
	}

	// What was never set is not sent, nor what the API does not take.
	var sent string
	var name any = "New"
	s.Handle("GET /accounts/{account}/access/organizations", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"name": name, "trusted_accounts": []any{"b"}, "auth_domain": "new.cloudflareaccess.com", "login_design": nil, "session_duration": nil})
	})
	s.Handle("PUT /accounts/{account}/access/organizations", func(r *cftest.Request) cftest.Response {
		sent = string(r.Body)
		return cftest.Result(map[string]any{})
	})
	if _, err := c.UpdateOrganization(ctx, cftest.AccountID, func(o *access.Organization) error { o.Name = "Newer"; return nil }); err != nil || sent != `{"auth_domain":"new.cloudflareaccess.com","name":"Newer"}` {
		t.Fatalf("sent %s, %v", sent, err)
	}
	name = nil
	if _, err := c.UpdateOrganization(ctx, cftest.AccountID, func(o *access.Organization) error { o.Session = "12h"; return nil }); err != nil || sent != `{"auth_domain":"new.cloudflareaccess.com","session_duration":"12h"}` {
		t.Fatalf("sent %s, %v", sent, err)
	}
}

// TestPreviewReads keeps the preview's words apart from the page's color where Cloudflare has only one of the two, whatever the app's theme.
func TestPreviewReads(t *testing.T) {
	for page, want := range map[string]core.Color{"#ffffff": core.RGB(0x000000), "#1f2937": core.RGB(0xffffff)} {
		for _, dark := range []bool{false, true} {
			s := cftest.Demo()
			s.Handle("GET /accounts/{account}/access/organizations", func(*cftest.Request) cftest.Response {
				return cftest.Result(map[string]any{"name": "Acme Labs", "login_design": map[string]any{"header_text": "Welcome", "background_color": page}})
			})
			ui := start(t, s, 940, core.Environment{Dark: dark})
			ui.WaitFor("text:Grafana", wait)
			ui.Press("id:tab-settings")
			ui.WaitFor("id:login-preview >> text:Welcome", wait)
			if got := ui.Find("id:login-preview >> text:Welcome").TextStyle.Color; got != want {
				t.Errorf("on %s the words are %v, dark %v", page, got, dark)
			}
		}
	}
}

func TestEditSettings(t *testing.T) {
	s := cftest.Demo()
	ui := desktop(t, s)
	ui.Press("id:tab-settings")
	ui.WaitFor("id:organization", wait)
	ui.WaitFor("text:acme.cloudflareaccess.com", wait)
	text(ui, "id:kept", "user_seat_expiration_inactive_time: 730h")
	ui.WaitUntil(wait, func() bool { return ui.Enabled("id:edit") })
	ui.Press("id:edit")
	ui.WaitFor("id:settings-form", wait)
	ui.Press("id:settings-session")
	ui.WaitFor("text:15 minutes", wait)
	if ui.Exists("text:No session, check every request") {
		t.Fatal("the global session can last no time")
	}
	ui.Press("text:12 hours")
	ui.Clear("id:settings-background")
	ui.Type("id:settings-background", "navy")
	ui.WaitFor("text:Enter a color such as #1f2937.", wait)
	if ui.Enabled("id:form-save") {
		t.Fatal("a colour that is none can be saved")
	}
	ui.Clear("id:settings-background")
	ui.Type("id:settings-background", "#003366")
	ui.Clear("id:settings-header")
	ui.Type("id:settings-header", "Welcome")
	ui.WaitFor("id:login-preview >> text:Welcome", wait)
	ui.Press("id:form-save")
	ui.WaitForGone("id:settings-form", wait)
	ui.WaitFor("id:login-preview >> text:Welcome", wait)
	ui.WaitFor("text:12 hours", wait)
	now, err := client(s).Organization(t.Context(), cftest.AccountID)
	if err != nil || now.Session != "12h" || now.LoginPage.Background != "#003366" || now.LoginPage.Footer == "" {
		t.Fatalf("saved %+v, %v", now, err)
	}

	// A change made elsewhere is not saved over.
	ui.WaitUntil(wait, func() bool { return ui.Enabled("id:edit") })
	ui.Press("id:edit")
	ui.WaitFor("id:settings-form", wait)
	ui.Type("id:settings-footer", "!")
	if _, err := client(s).UpdateOrganization(t.Context(), cftest.AccountID, func(o *access.Organization) error { o.LoginPage.Footer = "Other"; return nil }); err != nil {
		t.Fatal(err)
	}
	ui.Press("id:form-save")
	text(ui, "id:form-error", "changed elsewhere")
}

func TestRefusedSettings(t *testing.T) {
	s := cftest.Demo()
	refuse := true
	s.Handle("GET /accounts/{account}/access/organizations", func(*cftest.Request) cftest.Response {
		if refuse {
			return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
		}
		return cftest.Result(map[string]any{"name": nil})
	})
	ui := desktop(t, s)
	ui.Press("id:tab-settings")
	ui.WaitFor("id:retry", wait)
	if ui.Enabled("id:edit") {
		t.Fatal("what did not load can be edited")
	}
	refuse = false
	ui.Press("id:retry")
	ui.WaitFor("id:organization", wait)
	ui.WaitFor("text:Default", wait)
}

func TestNarrowSettings(t *testing.T) {
	ui := start(t, cftest.Demo(), 360, core.Environment{})
	ui.WaitFor("text:Grafana", wait)
	ui.Press("id:tab-settings")
	ui.WaitFor("id:organization", wait)
	inside(t, ui, 360, "organization", "login-preview", "edit")
	ui.WaitUntil(wait, func() bool { return ui.Enabled("id:edit") })
	ui.Press("id:edit")
	ui.WaitFor("id:settings-form", wait)
	inside(t, ui, 360, "settings-session", "settings-logo", "login-preview", "form-save")
	for _, label := range []string{"Global session duration", "Header text", "Background color", "Text color", "Logo URL"} {
		if len(ui.Query("label:"+label)) == 0 {
			t.Errorf("nothing is called %s", label)
		}
	}
}
