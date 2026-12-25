package access_test

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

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
	app.Key("Escape")
	app.WaitForGone("id:policy-form", wait)
	app.Press("id:tab-groups")
	app.WaitFor("text:Office network", wait)
	shot("groups")
	app.Press("text:Contractors")
	app.WaitFor("id:group-form", wait)
	shot("group-form")
	app.Key("Escape")
	app.WaitForGone("id:group-form", wait)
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
	app.Press("id:tab-logins")
	appear(app, "text:maya@example.com")
	shot("logins")
	app.Press("text:stranger@example.org >> nth=0")
	app.WaitFor("id:login-info", wait)
	shot("login")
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
