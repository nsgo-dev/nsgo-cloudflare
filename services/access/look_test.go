package access_test

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
)

func start(t *testing.T, s *cftest.Server, width core.Points, env core.Environment) *nsgotest.App {
	t.Helper()
	env.OS, env.Idiom = core.OSMacOS, core.IdiomDesktop
	if env.Locale == "" {
		env.Locale = "en-US"
	}
	return nsgotest.Start(t, func(*core.Scope) core.Node { return access.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(width, 760), nsgotest.Environment(env))
}

func desktop(t *testing.T, s *cftest.Server) *nsgotest.App {
	t.Helper()
	app := start(t, s, 940, core.Environment{})
	app.WaitFor("text:Grafana", wait)
	return app
}

// appear waits for what shows more than once.
func appear(app *nsgotest.App, selector string) {
	app.WaitUntil(wait, func() bool { return len(app.Query(selector)) > 0 })
}

// look walks through the pages, saving each.
func look(t *testing.T, app *nsgotest.App, prefix string) {
	shot := func(name string) {
		app.Advance(time.Second)
		app.Screenshot(prefix + name)
	}
	app.WaitFor("text:Grafana", wait)
	shot("apps")
	app.Press("text:Grafana")
	app.WaitFor("id:policies >> text:Health checks", wait)
	app.WaitUntil(wait, func() bool {
		return app.Exists("text:Access group Engineering") || app.Exists("text:Access 组 Engineering")
	})
	shot("app")
	app.Press("id:edit")
	app.WaitFor("id:attached >> nth=0", wait)
	shot("app-form")
	app.Key("Escape")
	app.WaitForGone("id:app-form", wait)
	app.Key("Escape")
	app.WaitForGone("id:app-page", wait)
	app.Press("id:tab-policies")
	app.WaitFor("text:Deploy pipeline", wait)
	app.WaitFor("text:Contractors, approved", wait)
	shot("policies")
	app.Press("text:Contractors, approved")
	app.WaitFor("id:other-rule", wait)
	shot("policy-form")
	app.Press("id:policy-test")
	app.WaitFor("id:test-counts", wait)
	shot("policy-test")
	app.Key("Escape")
	app.WaitForGone("id:test-page", wait)
	app.Key("Escape")
	app.WaitForGone("id:policy-form", wait)
	app.Press("id:tab-groups")
	app.WaitFor("text:Office network", wait)
	shot("groups")
	app.Press("text:Contractors")
	app.WaitFor("id:group-form", wait)
	appear(app, "text:Former contractors")
	shot("group-form")
	app.Key("Escape")
	app.WaitForGone("id:group-form", wait)
	app.Press("text:Engineering")
	app.WaitFor("id:group-form", wait)
	appear(app, "text:acme-labs/platform")
	shot("group-github")
	app.Key("Escape")
	app.WaitForGone("id:group-form", wait)
	app.Press("id:tab-methods")
	app.WaitFor("text:Partner SSO", wait)
	shot("methods")
	app.Press("text:Partner SSO")
	text(app, "id:callback", "acme")
	shot("method-form")
	app.Key("Escape")
	app.WaitForGone("id:method-form", wait)
	app.Press("text:Acme Google")
	app.WaitFor("id:method-users", wait)
	shot("method")
	app.Press("id:form-delete")
	app.WaitFor("id:confirm-action", wait)
	shot("method-delete")
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	app.Key("Escape")
	app.WaitForGone("id:method-page", wait)
	app.Press("id:add")
	app.WaitFor("id:method-form", wait)
	choose(app, "id:method-type", "id:type-github")
	app.WaitFor("id:finish-github", wait)
	shot("method-new")
	app.Key("Escape")
	app.WaitFor("id:confirm-action", wait)
	app.Press("id:confirm-action")
	app.WaitForGone("id:method-form", wait)
	app.Press("id:tab-tokens")
	app.WaitFor("text:ci-deploy", wait)
	shot("tokens")
	app.Press("text:notebook")
	app.WaitFor("id:token-page", wait)
	shot("token")
	app.Press("id:rotate-now")
	app.WaitFor("id:rotate-form", wait)
	app.Press("id:rotate-form-submit")
	app.WaitFor("id:client-secret", wait)
	shot("secret")
	app.Press("id:secret-done")
	app.WaitForGone("id:secret-dialog", wait)
	app.Key("Escape")
	app.WaitForGone("id:token-page", wait)
	app.Press("id:tab-users")
	app.WaitFor("text:maya@example.com", wait)
	shot("users")
	app.Press("text:maya@example.com")
	app.WaitFor("id:user-session >> nth=0", wait)
	shot("user")
	choose(app, "id:more", "id:revoke")
	app.WaitFor("id:confirm-action", wait)
	shot("user-revoke")
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	choose(app, "id:more", "id:free-seat")
	app.WaitFor("id:confirm-action", wait)
	shot("user-seat")
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm-action", wait)
	app.Key("Escape")
	app.WaitForGone("id:user-page", wait)
	app.Press("id:tab-logins")
	appear(app, "text:maya@example.com")
	shot("logins")
	app.Press("text:stranger@example.org >> nth=0")
	app.WaitFor("id:login-info", wait)
	shot("login")
	app.Press("id:login-info-close")
	app.WaitForGone("id:login-info", wait)
	app.Press("id:tab-settings")
	app.WaitFor("id:organization", wait)
	shot("settings")
	app.Press("id:edit")
	app.WaitFor("id:settings-form", wait)
	shot("settings-form")
}

func TestLook(t *testing.T) {
	look(t, start(t, cftest.Demo(), 940, core.Environment{}), "")
}

func TestLookPhone(t *testing.T) {
	look(t, start(t, cftest.Demo(), 390, core.Environment{}), "phone-")
}

func TestLookDark(t *testing.T) {
	look(t, start(t, cftest.Demo(), 940, core.Environment{Dark: true}), "dark-")
}

func TestLookChinese(t *testing.T) {
	look(t, start(t, cftest.Demo(), 940, core.Environment{Locale: "zh-Hans"}), "zh-")
}

// TestSecretSheet shows a new secret as an app that takes a phone's forms does: a sheet, whose copy buttons a phone reaches.
func TestSecretSheet(t *testing.T) {
	s := cftest.Demo()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto})
		return access.View{Session: s.Session(), AccountID: cftest.AccountID}
	}, nsgotest.Size(390, 780), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US"}))
	app.WaitFor("text:Grafana", wait)
	open(app, "tokens", "notebook", "token-page")
	app.WaitFor("id:rotate-now", wait)
	app.Press("id:rotate-now")
	app.WaitFor("id:rotate-form", wait)
	app.Press("id:rotate-form-submit")
	app.WaitFor("id:client-secret", wait)
	app.Advance(time.Second)
	for _, id := range []string{"copy-client-id", "copy-client-secret", "secret-done"} {
		if f := app.Find("id:" + id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 390 {
			t.Errorf("%s stands at %v, past a window 390 points wide", id, f)
		}
	}
	app.Screenshot("phone-secret-sheet")
}
