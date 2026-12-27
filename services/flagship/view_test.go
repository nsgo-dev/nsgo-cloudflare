package flagship_test

import (
	"net/http"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/flagship"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) {
	i18n.SetApp(i18n.NewCatalog("en", "zh-Hans"))
	nsgotest.Main(m)
}

const (
	wait       = 5 * time.Second
	storefront = "id:app-" + cftest.FlagshipAppID
	checkout   = "id:flag-new-checkout"
)

func start(t *testing.T, s *session.Session, width core.Points, locale string, dark bool) *nsgotest.App {
	t.Helper()
	return nsgotest.Start(t, func(*core.Scope) core.Node { return flagship.View{Session: s, AccountID: cftest.AccountID} },
		nsgotest.Size(width, 860), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: locale, Dark: dark}))
}

func press(app *nsgotest.App, selectors ...string) {
	for _, s := range selectors {
		app.WaitUntil(wait, func() bool { return app.Exists(s) && app.Enabled(s) })
		app.Press(s)
	}
}

// open shows a flag of storefront.
func open(t *testing.T, s *session.Session, flag string) *nsgotest.App {
	t.Helper()
	app := start(t, s, 900, "en-US", false)
	press(app, storefront, flag)
	app.WaitFor("id:flag-page", wait)
	return app
}

// choose picks an option of a select once it is there.
func choose(app *nsgotest.App, field, option string) {
	press(app, field, option)
	app.WaitUntil(wait, func() bool { return !app.Exists("role:option") })
}

func retype(app *nsgotest.App, field, text string) {
	app.WaitFor(field, wait)
	app.Clear(field)
	app.Type(field, text)
}

func TestAppPages(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	app.WaitFor(storefront, wait)
	press(app, "id:add")
	app.WaitFor("id:app-form", wait)
	app.Type("id:app-name", "internal tools")
	app.WaitFor("text:/hyphens and underscores/", wait)
	retype(app, "id:app-name", "internal-tools")
	press(app, "id:app-form-submit")
	app.WaitFor("id:no-flags", wait)
	press(app, "id:more", "id:rename")
	retype(app, "id:app-name", "tools")
	press(app, "id:app-form-submit")
	app.WaitFor("id:flags-page >> text:/^tools$/", wait)
	press(app, "id:more", "id:delete-app")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "tools")
	press(app, "id:confirm-action")
	app.WaitForGone("id:flags-page", wait)
	app.WaitForGone("text:tools", wait)
	// Cloudflare keeps an app that a Worker is bound to.
	press(app, storefront, "id:more", "id:delete-app")
	app.WaitFor("id:confirm-name", wait)
	app.Type("id:confirm-name", "storefront")
	press(app, "id:confirm-action")
	app.WaitFor("text:/still referenced by a Worker/", wait)
}

func TestSwitch(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := start(t, s.Session(), 900, "en-US", false)
	press(app, storefront)
	app.WaitFor(checkout+" >> text:2 rules, else off", wait)
	press(app, checkout+" >> id:flag-enabled")
	app.WaitFor(checkout+" >> text:/^off$/", wait)
	// It shows before Cloudflare answers, and the fault is for the next request.
	app.WaitUntil(wait, func() bool { return app.Enabled(checkout + " >> id:flag-enabled") })
	no := s.Fail(faulty.At(http.MethodPatch, "/new-checkout"), faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	press(app, checkout+" >> id:flag-enabled")
	app.WaitUntil(wait, func() bool { return no.Hits() > 0 })
	app.WaitFor(checkout+" >> text:/^off$/", wait)
	no.Stop()
	// The page of the flag and the list say the same.
	press(app, checkout)
	app.WaitFor("text:/^The flag is off/", wait)
	press(app, "id:enabled")
	app.WaitForGone("text:/^The flag is off/", wait)
	app.WaitUntil(wait, func() bool { return app.Enabled("id:enabled") })
	press(app, "id:flag-page >> label:Back")
	app.WaitFor(checkout+" >> text:2 rules, else off", wait)
}

func TestCreateFlag(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	press(app, storefront, "id:add-flag")
	app.WaitFor("id:flag-form", wait)
	app.Type("id:flag-key", "free-shipping")
	press(app, "id:type-number")
	app.WaitUntil(wait, func() bool { return len(app.Query("id:variation")) == 1 })
	press(app, "id:variation-add")
	app.WaitFor("id:variation >> nth=1", wait)
	app.Type("id:variation-name >> nth=1", "default")
	app.WaitFor("text:Another variant has this name >> nth=0", wait)
	retype(app, "id:variation-name >> nth=1", "from-50")
	app.Type("id:variation-value >> nth=1", "fifty")
	app.WaitFor("text:Not a number", wait)
	if app.Enabled("id:flag-form-submit") {
		t.Error("a number can be text")
	}
	retype(app, "id:variation-value >> nth=1", "50")
	choose(app, "id:flag-default", "id:default-from-50")
	press(app, "id:flag-form-submit")
	app.WaitFor("id:flag-page >> text:from-50 (default)", wait)
	app.WaitFor("id:flag-page >> text:/^Number$/", wait)
	press(app, "id:flag-page >> label:Back")
	app.WaitFor("id:flag-free-shipping", wait)
}

// TestEditFlag renames a variant with the rules that serve it, and keeps one that is in use.
func TestEditFlag(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s.Session(), checkout)
	press(app, "id:edit")
	app.WaitFor("id:flag-form", wait)
	if app.Exists("id:flag-type") || app.Exists("id:variation-remove") || app.Enabled("id:flag-form-submit") {
		t.Error("the type can change, a variant that is served can go, or nothing be saved")
	}
	retype(app, "id:variation-name >> nth=1", "one-page")
	press(app, "id:flag-form-submit")
	app.WaitForGone("id:flag-form", wait)
	app.WaitFor("id:flag-page >> text:Serves one-page to 20% by userId", wait)
	press(app, "id:edit")
	retype(app, "id:variation-name >> nth=0", "old")
	if _, err := flagship.NewClient(s.Session()).UpdateFlag(t.Context(), cftest.AccountID, cftest.FlagshipAppID, "new-checkout", func(f *flagship.Flag) error {
		f.Default = "one-page"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	press(app, "id:flag-form-submit")
	app.WaitFor("text:/changed elsewhere/", wait)
}

// TestEditLost shows what became of a change whose answer never came.
func TestEditLost(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := open(t, s.Session(), checkout)
	press(app, "id:edit")
	retype(app, "id:flag-description", "One page for all of it")
	lost := s.Fail(faulty.Writes, faulty.Lost)
	press(app, "id:flag-form-submit")
	app.WaitFor("text:/It may have been done all the same/", wait)
	lost.Stop()
	press(app, "id:flag-form-cancel", "id:confirm-action")
	app.WaitFor("id:flag-page >> text:One page for all of it", wait)
}

func TestRules(t *testing.T) {
	app := open(t, cftest.Demo().Session(), checkout)
	app.WaitFor("text:1. plan is enterprise", wait)
	app.WaitFor("text:2. Everyone", wait)
	press(app, "id:rule-add")
	app.WaitFor("id:rule-form", wait)
	retype(app, "id:condition-attribute", "age")
	choose(app, "id:condition-operator", "id:op-equals")
	app.Type("id:condition-value", "18")
	app.WaitFor("text:/Read as a number/", wait)
	choose(app, "id:condition-operator", "id:op-greater_than_or_equals")
	app.WaitForGone("id:read-as", wait)
	choose(app, "id:rule-serve", "id:serve-on")
	press(app, "id:rule-part")
	retype(app, "id:rule-share", "120")
	app.WaitFor("text:From 0 to 100", wait)
	retype(app, "id:rule-share", "12.5%")
	press(app, "id:rule-form-submit")
	app.WaitFor("text:3. age is at least 18", wait)
	app.WaitFor("text:Serves on to 12.5% by targetingKey", wait)
	press(app, "id:rule-menu >> nth=2", "id:rule-up")
	app.WaitFor("text:2. age is at least 18", wait)
	press(app, "id:rule-menu >> nth=1", "id:rule-edit")
	app.WaitFor("id:rule-form", wait)
	press(app, "id:rule-part", "id:condition-remove", "id:rule-form-submit")
	app.WaitForGone("id:rule-form", wait)
	app.WaitForGone("text:2. age is at least 18", wait)
	press(app, "id:rule-menu >> nth=0", "id:rule-delete")
	app.WaitFor("text:It is for: plan is enterprise.", wait)
	press(app, "id:confirm-action")
	app.WaitForGone("text:/plan is enterprise/", wait)
	app.WaitFor("text:1. Everyone", wait)
}

// TestUnsaved asks before what was typed into a new flag or a new rule is lost, and not when nothing was.
func TestUnsaved(t *testing.T) {
	app := start(t, cftest.Demo().Session(), 900, "en-US", false)
	press(app, storefront, "id:add-flag")
	app.WaitFor("id:flag-form", wait)
	press(app, "id:flag-form-cancel")
	app.WaitForGone("id:flag-form", wait)
	press(app, "id:add-flag")
	app.WaitFor("id:flag-description", wait)
	app.Type("id:flag-description", "Who pays no shipping")
	press(app, "id:flag-form-cancel", "id:confirm-action")
	app.WaitForGone("id:flag-form", wait)
	press(app, checkout, "id:rule-add")
	app.WaitFor("id:rule-form", wait)
	press(app, "id:rule-form-cancel")
	app.WaitForGone("id:rule-form", wait)
	press(app, "id:rule-add")
	app.WaitFor("id:condition-value", wait)
	app.Type("id:condition-value", "user-1")
	press(app, "id:rule-form-cancel", "id:confirm-action")
	app.WaitForGone("id:rule-form", wait)
}

// TestGroups shows groups of conditions, and keeps them when the rest of the rule changes.
func TestGroups(t *testing.T) {
	s := cftest.Demo()
	app := open(t, s.Session(), "id:flag-layout")
	app.WaitFor("text:1. plan is not free and (country is JP or groups has beta)", wait)
	press(app, "id:rule-menu", "id:rule-edit")
	app.WaitFor("id:grouped", wait)
	if app.Exists("id:condition-add") {
		t.Error("a condition can be added to groups")
	}
	choose(app, "id:rule-serve", "id:serve-classic")
	press(app, "id:rule-form-submit")
	app.WaitFor("id:rule >> text:Serves classic", wait)
	f, err := flagship.NewClient(s.Session()).Flag(t.Context(), cftest.AccountID, cftest.FlagshipAppID, "layout")
	if err != nil || !f.Rules[0].Grouped() || f.Rules[0].Serve != "classic" {
		t.Errorf("got %+v, %v", f, err)
	}
}

// TestSlowFlag keeps a menu open, and the cursor in a field, when the flag that the page loads turns out to be the one it shows.
func TestSlowFlag(t *testing.T) {
	for tab, use := range map[string]struct {
		open  func(app *nsgotest.App)
		still func(app *nsgotest.App) bool
	}{
		"flag": {func(app *nsgotest.App) { press(app, "id:rule-menu") }, func(app *nsgotest.App) bool { return app.Exists("id:rule-edit") }},
		"try":  {func(app *nsgotest.App) { app.Focus("id:try-plan") }, func(app *nsgotest.App) bool { return app.Find("id:try-plan").Focused }},
	} {
		t.Run(tab, func(t *testing.T) {
			s := faulty.New(cftest.Demo())
			answer := make(chan struct{})
			slow := s.Fail(faulty.At(http.MethodGet, "/flags/layout"), func(r *http.Request, ask func() (*http.Response, error)) (*http.Response, error) {
				select {
				case <-answer:
				case <-r.Context().Done():
				}
				return ask()
			})
			app := open(t, s.Session(), "id:flag-layout")
			press(app, "id:tab-"+tab)
			use.open(app)
			app.WaitUntil(wait, func() bool { return use.still(app) && slow.Hits() == 1 })
			close(answer)
			app.WaitUntil(wait, func() bool { return app.Enabled("id:refresh") })
			if !use.still(app) {
				t.Error("the answer closed it")
			}
		})
	}
}

func TestTry(t *testing.T) {
	s := faulty.New(cftest.Demo())
	app := open(t, s.Session(), checkout)
	press(app, "id:tab-try")
	app.WaitFor("id:try-plan", wait)
	app.Type("id:try-plan", "enterprise")
	press(app, "id:evaluate")
	app.WaitFor("id:outcome-reason >> text:A rule matched", wait)
	app.WaitFor("id:outcome-value", wait)
	no := s.Fail(faulty.At(http.MethodPost, "/evaluate"), faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	retype(app, "id:try-plan", "free")
	press(app, "id:evaluate")
	app.WaitFor("id:trouble", wait)
	no.Stop()
	press(app, "id:try-again")
	app.WaitFor("id:outcome-reason >> text:No rule matched", wait)
	press(app, "id:flag-page >> label:Back", "id:flag-layout", "id:tab-try")
	app.WaitFor("id:try-groups", wait)
	app.Type("id:try-groups", "beta")
	app.Type("id:try-plan", "pro")
	press(app, "id:evaluate")
	app.WaitFor("id:outcome-variant >> text:wide", wait)
}

func TestHistory(t *testing.T) {
	app := open(t, cftest.Demo().Session(), checkout)
	press(app, "id:tab-history")
	app.WaitFor("id:change-0 >> text:Rules changed", wait)
	app.WaitFor("id:change-1 >> text:Turned on · Rules changed", wait)
	app.WaitFor("id:change-2 >> text:Created", wait)
	press(app, "id:tab-flag", "id:enabled")
	app.WaitUntil(wait, func() bool { return app.Enabled("id:enabled") })
	press(app, "id:tab-history")
	app.WaitFor("id:change-0 >> text:Turned off", wait)
}

func TestDeleteFlag(t *testing.T) {
	app := open(t, cftest.Demo().Session(), checkout)
	press(app, "id:flag-page >> id:more", "id:delete-flag", "id:confirm-action")
	app.WaitForGone("id:flag-page", wait)
	app.WaitForGone(checkout, wait)
}

// TestReadOnly leaves out what changes a flag, and trying one, which Cloudflare takes as a write.
func TestReadOnly(t *testing.T) {
	s := cftest.Demo().Session()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		kit.ReadOnlyKey.Provide(cx, true)
		return flagship.View{Session: s, AccountID: cftest.AccountID}
	}, nsgotest.Size(900, 860))
	press(app, storefront, checkout)
	app.WaitFor("text:1. plan is enterprise", wait)
	for _, id := range []string{"id:rule-menu", "id:rule-add", "id:tab-try"} {
		if app.Exists(id) {
			t.Errorf("%s is there", id)
		}
	}
}

func TestFailure(t *testing.T) {
	s := faulty.New(cftest.Demo())
	no := s.Fail(faulty.At(http.MethodGet, "/flagship/apps"), faulty.Refused(http.StatusForbidden, 10000, "Authentication error"))
	app := start(t, s.Session(), 900, "en-US", false)
	app.WaitFor("text:/lacks the permission/", wait)
	no.Stop()
	press(app, "id:retry")
	app.WaitFor(storefront, wait)
}

// TestPhone keeps every control of the pages and the dialogs within 360 points, each with a name.
func TestPhone(t *testing.T) {
	const width = 360
	app := start(t, cftest.Demo().Session(), width, "zh-Hans", false)
	within := func(where string, ids ...string) {
		t.Helper()
		for _, id := range ids {
			app.WaitFor(id, wait)
			if f := app.Find(id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > width {
				t.Errorf("%s: %s reaches from %v to %v", where, id, f.Origin.X, f.Origin.X+f.Size.Width)
			}
		}
	}
	within("apps", "id:search", "id:menu", "label:新建应用")
	press(app, storefront)
	within("flags", "id:search", "label:更多", "label:新建开关", checkout+" >> label:new-checkout")
	press(app, checkout)
	within("flag", "label:编辑", "id:tab-try", "id:tab-history", "label:启用", "label:规则 1 的更多操作", "id:rule-add")
	press(app, "id:rule-add")
	within("rule", "label:条件 1: 属性", "label:条件 1: 比较方式", "label:条件 1: 值", "label:移除 条件 1", "id:condition-add", "label:返回变体", "label:仅部分用户", "id:rule-form-submit")
	press(app, "id:rule-part")
	within("rule", "label:百分比", "label:依据属性")
	press(app, "id:rule-form-cancel", "id:confirm-action")
	app.WaitForGone("id:rule-form", wait)
	press(app, "id:edit")
	within("form", "label:说明", "label:变体 1: 名称", "label:off: 值", "id:variation-add", "label:默认变体", "id:flag-form-submit")
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	for name, look := range map[string]struct {
		width  core.Points
		locale string
		dark   bool
	}{"": {900, "en-US", false}, "phone-": {360, "en-US", false}, "dark-": {900, "en-US", true}, "zh-": {900, "zh-Hans", false}, "zh-phone-": {360, "zh-Hans", false}} {
		t.Run(name, func(t *testing.T) {
			app := start(t, cftest.Demo().Session(), look.width, look.locale, look.dark)
			shoot := func(picture string) {
				app.Advance(time.Second)
				app.Screenshot(name + picture)
			}
			app.WaitFor(storefront, wait)
			shoot("apps")
			press(app, storefront)
			app.WaitFor(checkout, wait)
			shoot("flags")
			press(app, "id:add-flag", "id:type-json")
			app.WaitUntil(wait, func() bool { return len(app.Query("id:variation")) == 1 })
			shoot("create-flag")
			press(app, "id:flag-form-cancel", "id:confirm-action")
			app.WaitForGone("id:flag-form", wait)
			press(app, checkout)
			app.WaitFor("id:rule >> nth=0", wait)
			shoot("flag")
			press(app, "id:edit")
			app.WaitFor("id:flag-form", wait)
			shoot("edit-flag")
			press(app, "id:flag-form-cancel")
			app.WaitForGone("id:flag-form", wait)
			press(app, "id:rule-menu >> nth=1", "id:rule-edit")
			app.WaitFor("id:rule-form", wait)
			shoot("edit-rule")
			press(app, "id:rule-form-cancel")
			app.WaitForGone("id:rule-form", wait)
			press(app, "id:tab-try")
			app.WaitFor("id:try-plan", wait)
			app.Type("id:try-plan", "enterprise")
			press(app, "id:evaluate")
			app.WaitFor("id:outcome", wait)
			shoot("try")
			press(app, "id:tab-history")
			app.WaitFor("id:change-0", wait)
			shoot("history")
		})
	}
}
