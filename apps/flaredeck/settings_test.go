package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// stores is value, in JSON, as the app's storage has it.
func stores(value string) string { return `{"version":0,"value":` + value + `}` }

// demo is the app on the sample account, with what an earlier run stored.
func demo(t *testing.T, stored map[string]string, width core.Points) *nsgotest.App {
	t.Helper()
	app := launch(t, twoPeople(), &memory{kept: map[string]string{}}, stored, width)
	app.WaitFor("id:connect", 5*time.Second)
	app.Press("id:demo")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:services") || app.Exists("id:leave") })
	return app
}

// pick chooses option in the settings' list id.
func pick(app *nsgotest.App, id, option string) {
	app.WaitFor("id:"+id, 5*time.Second)
	app.Press("id:" + id)
	app.WaitFor("role:option "+option, 5*time.Second)
	app.Press("role:option " + option)
	app.Advance(time.Second)
}

// visits are the services of the menu, which are the sidebar's.
func visits(t *testing.T, app *nsgotest.App) []string {
	t.Helper()
	var all []string
	for _, m := range item(t, app, "Go").Items {
		if m.Radio {
			all = append(all, m.Label)
		}
	}
	return all
}

// fits reports the controls that have no name or stand outside a window of width.
func fits(t *testing.T, app *nsgotest.App, width core.Points) {
	t.Helper()
	for _, role := range []string{"button", "switch"} {
		for _, v := range app.Query("role:" + role) {
			b, name := v.Bounds(), v.Props.Label
			if name == "" {
				t.Errorf("a %s at %v has no name", role, b)
			}
			// The settings' categories are in a strip that scrolls.
			if strings.HasPrefix(v.Props.TestID, "settings-nav-") {
				continue
			}
			if b.Origin.X < 0 || b.Origin.X+b.Size.Width > width {
				t.Errorf("%q is at %v in a window of %v", name, b, width)
			}
		}
	}
}

// TestLanguage changes the app's language at once and for the next launch, and asks first when a page would lose something by it.
func TestLanguage(t *testing.T) {
	app := demo(t, nil, 1120)
	app.Press("id:service-tokens")
	app.WaitUntil(5*time.Second, func() bool { return app.Exists("id:add") && app.Enabled("id:add") })
	app.Press("id:add")
	app.WaitFor("id:form-name", 5*time.Second)
	app.Type("id:form-name", "Deploys")
	app.Press("id:settings")
	pick(app, "language", "简体中文")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("id:confirm", 5*time.Second)
	if !app.Exists("id:form-name") || !app.Exists("text:Language") {
		t.Fatal("the language changed although the user stayed")
	}
	pick(app, "language", "简体中文")
	app.WaitFor("id:confirm", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("text:语言", 5*time.Second)
	app.WaitFor("id:settings-nav-sidebar >> text:侧边栏", 5*time.Second)
	// The form goes, rather than stay in another language.
	app.WaitForGone("id:form-name", 5*time.Second)
	item(t, app, "前往")

	next := demo(t, storedBy(app), 1120)
	next.WaitFor("id:settings", 5*time.Second)
	next.Press("id:settings")
	pick(next, "language", "跟随系统")
	next.WaitFor("text:Language", 5*time.Second)
}

func TestAppearance(t *testing.T) {
	app := demo(t, nil, 1120)
	app.Press("id:settings")
	pick(app, "appearance", "Dark")
	if !item(t, app, "View", "Appearance", "Dark").Checked {
		t.Error("the menu does not know the appearance")
	}
	app = demo(t, storedBy(app), 1120)
	if !item(t, app, "View", "Appearance", "Dark").Checked {
		t.Error("the next launch does not know the appearance")
	}
}

// TestSidebar leaves services out of the sidebar and orders them, for the menu and the next launch too, while the page in front stays.
func TestSidebar(t *testing.T) {
	for _, width := range []core.Points{1120, 360} {
		app := demo(t, nil, width)
		before := visits(t, app)
		front := core.Points(0)
		if width > 720 {
			app.Press("id:service-queues")
			app.WaitFor("id:create", 5*time.Second)
			front = app.Find("id:create").Bounds().Origin.X
		}
		app.Press("id:settings")
		app.WaitFor("id:settings-nav-sidebar", 5*time.Second)
		app.Press("id:settings-nav-sidebar")
		app.WaitFor("id:show-queues", 5*time.Second)
		app.Advance(time.Second)
		fits(t, app, width)
		if app.Enabled("role:button Move Domains up") {
			t.Error("a section moves above Home, which would seem to be part of it")
		}
		app.ScrollIntoView("id:show-queues")
		app.Press("id:show-queues")
		app.ScrollIntoView("id:show-zones")
		app.Press("role:button Move Websites down")
		app.Advance(time.Second)
		if front > 0 && (!app.Exists("id:create") || app.Find("id:create").Bounds().Origin.X != front) {
			t.Error("the page in front went")
		}
		got := visits(t, app)
		if i := slices.Index(got, "Websites"); i != 2 || slices.Contains(got, "Queues") != (front > 0) {
			t.Errorf("the menu has %v after %v", got, before)
		}
		app = demo(t, storedBy(app), width)
		app.WaitFor("id:service-zones", 5*time.Second)
		if got := visits(t, app); app.Exists("id:service-queues") || slices.Index(got, "Websites") != 2 || len(got) != len(before)-1 {
			t.Errorf("the next launch has %v after %v", got, before)
		}
	}
}

// TestSidebarSections moves a heading with its services, and has a service the order does not know beside its neighbour.
func TestSidebarSections(t *testing.T) {
	nsgotest.Start(t, func(cx *core.Scope) core.Node {
		named := func(section string, ids ...string) (all []console.Service) {
			for _, id := range ids {
				all = append(all, console.Service{ID: id, Section: func(*core.Scope) string { return section }})
			}
			return all
		}
		all := slices.Concat(named("One", "a", "b", "c"), named("Two", "d", "e"), named("Three", "f"))
		for _, test := range []struct{ order, want []string }{
			{nil, []string{"a", "b", "c", "d", "e", "f"}},
			{[]string{"d", "e", "c", "b", "a", "f"}, []string{"d", "e", "c", "b", "a", "f"}},
			{[]string{"e", "c", "a"}, []string{"d", "e", "f", "c", "a", "b"}},
			{[]string{"f", "gone", "b"}, []string{"f", "a", "b", "c", "d", "e"}},
		} {
			if got := orderOf(arrangement{Order: test.order}.sections(cx, all)); !slices.Equal(got, test.want) {
				t.Errorf("%v gives %v, want %v", test.order, got, test.want)
			}
		}
		return nil
	})
}

// TestLastShown keeps one service in the sidebar, and has them all back when what is stored leaves none.
func TestLastShown(t *testing.T) {
	hidden := `{"hidden":[`
	for _, v := range console.Services() {
		if v.ID != "zones" && v.ID != "queues" {
			hidden += `"` + v.ID + `",`
		}
	}
	app := demo(t, map[string]string{"sidebar": stores(hidden + `"queues"]}`), "start": stores(`"queues"`)}, 1120)
	app.WaitFor("id:service-zones", 5*time.Second)
	app.Press("id:settings")
	app.WaitFor("id:settings-nav-sidebar", 5*time.Second)
	app.Press("id:settings-nav-sidebar")
	app.WaitFor("id:show-zones", 5*time.Second)
	if app.Enabled("id:show-zones") {
		t.Error("the last service can be hidden")
	}
	app = demo(t, map[string]string{"sidebar": stores(hidden + `"queues","zones"]}`)}, 1120)
	app.WaitFor("id:service-zones", 5*time.Second)
}

// TestStart opens with the page that the user chose, and with the last one otherwise.
func TestStart(t *testing.T) {
	app := demo(t, nil, 360)
	app.WaitFor("id:settings", 5*time.Second)
	app.Press("id:settings")
	app.WaitFor("id:settings-page", 5*time.Second)
	app.Advance(time.Second)
	fits(t, app, 360)
	pick(app, "start", "Queues")
	app.Press("role:button Back")
	app.WaitForGone("id:settings-page", 5*time.Second)
	app.Press("id:service-kv")
	app.WaitFor("id:leave", 5*time.Second)

	stored := storedBy(app)
	for _, width := range []core.Points{360, 1120} {
		next := demo(t, stored, width)
		next.WaitUntil(5*time.Second, func() bool { return item(t, next, "Go", "Queues").Checked && next.Exists("id:create") })
		if width == 360 && !next.Exists("id:leave") {
			t.Error("a phone opens with the sidebar")
		}
	}
	stored["start"] = stores(`""`)
	last := demo(t, stored, 1120)
	if !item(t, last, "Go", "Workers KV").Checked {
		t.Error("the app does not open where the user left")
	}
}

// TestLookSettings saves how the settings look, as TestLook does.
func TestLookSettings(t *testing.T) {
	for _, look := range []struct {
		name  string
		width core.Points
		lang  string
	}{{"settings", 1120, `""`}, {"settings-phone", 390, `""`}, {"settings-chinese", 1120, `"zh-Hans"`}} {
		k := &memory{kept: map[string]string{secretAccount: `{"token":"acme-secret"}`}}
		app := launch(t, twoPeople(), k, map[string]string{"language": stores(look.lang)}, look.width)
		inUse(app, "Acme Labs")
		app.Press("id:settings")
		app.WaitFor("role:button Acme Labs · Laptop", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(look.name)
		app.Press("id:settings-nav-sidebar")
		app.Advance(time.Second)
		app.Screenshot(look.name + "-sidebar")
	}
}
